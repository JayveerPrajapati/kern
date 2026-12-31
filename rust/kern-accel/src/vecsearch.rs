use std::collections::HashMap;
use std::sync::{Arc, Mutex, OnceLock};
use std::time::SystemTime;

use rayon::prelude::*;
use rusqlite::Connection;
use serde::Serialize;

#[derive(Debug, Serialize)]
pub struct VecMatch {
    pub symbol_rowid: i64,
    pub name: String,
    pub file: String,
    pub line: i64,
    pub score: f64,
}

struct VectorRow {
    rowid: i64,
    name: String,
    file: String,
    line: i64,
    scale: f64,
    vec: Vec<u8>,
}

struct CachedVectors {
    mtime: Option<SystemTime>,
    len: u64,
    last_used: u64,
    rows: Arc<Vec<VectorRow>>,
}

const MAX_VEC_CACHE_ENTRIES: usize = 4;

static VEC_CACHE: OnceLock<Mutex<HashMap<(String, String), CachedVectors>>> = OnceLock::new();
static VEC_CACHE_SEQ: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(1);

fn load_vectors_cached(db: &str, model: &str) -> Result<Arc<Vec<VectorRow>>, String> {
    let meta = std::fs::metadata(db).ok();
    let mtime = meta.as_ref().and_then(|m| m.modified().ok());
    let len = meta.as_ref().map(|m| m.len()).unwrap_or(0);
    let key = (db.to_string(), model.to_string());

    let cache = VEC_CACHE.get_or_init(|| Mutex::new(HashMap::new()));
    if let Ok(mut guard) = cache.lock() {
        if let Some(entry) = guard.get_mut(&key) {
            if entry.mtime == mtime && entry.len == len {
                entry.last_used = VEC_CACHE_SEQ.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                return Ok(Arc::clone(&entry.rows));
            }
        }
    }

    let conn = Connection::open(db).map_err(|e| e.to_string())?;
    let mut stmt = conn
        .prepare(
            "SELECT e.symbol_rowid, s.name, s.file, s.line, e.scale, e.vec
             FROM symbol_embeddings e
             JOIN symbols s ON s.rowid = e.symbol_rowid
             WHERE e.model = ?1",
        )
        .map_err(|e| e.to_string())?;
    let rows_iter = stmt
        .query_map([model], |r| {
            Ok(VectorRow {
                rowid: r.get(0)?,
                name: r.get(1)?,
                file: r.get(2)?,
                line: r.get(3)?,
                scale: r.get(4)?,
                vec: r.get(5)?,
            })
        })
        .map_err(|e| e.to_string())?;

    let rows: Arc<Vec<VectorRow>> = Arc::new(
        rows_iter
            .collect::<Result<Vec<_>, _>>()
            .map_err(|e| e.to_string())?,
    );
    if let Ok(mut guard) = cache.lock() {
        if !guard.contains_key(&key) && guard.len() >= MAX_VEC_CACHE_ENTRIES {
            if let Some(oldest_key) = guard
                .iter()
                .min_by_key(|(_, v)| v.last_used)
                .map(|(k, _)| k.clone())
            {
                guard.remove(&oldest_key);
            }
        }
        guard.insert(
            key,
            CachedVectors {
                mtime,
                len,
                last_used: VEC_CACHE_SEQ.fetch_add(1, std::sync::atomic::Ordering::Relaxed),
                rows: Arc::clone(&rows),
            },
        );
    }
    Ok(rows)
}

/// Scalar fallback for int8-quantized cosine similarity.
#[inline]
fn cosine_int8_scalar(q: &[u8], scale: f64, query: &[f32], query_norm_sq: f64) -> f64 {
    if q.is_empty() || q.len() != query.len() || scale == 0.0 || query_norm_sq == 0.0 {
        return 0.0;
    }
    let mut dot = 0.0_f64;
    let mut norm_q = 0.0_f64;
    for (b, qf) in q.iter().zip(query.iter()) {
        let qv = *b as i8 as f64;
        dot += qv * (*qf as f64);
        norm_q += qv * qv;
    }
    if norm_q == 0.0 {
        return 0.0;
    }
    // `scale` cancels out of cosine similarity (positive scalar factor), so we
    // only need its non-zero sign check above.
    let sign = if scale < 0.0 { -1.0 } else { 1.0 };
    sign * dot / (norm_q.sqrt() * query_norm_sq.sqrt())
}

/// AVX2-accelerated int8 cosine similarity on x86_64. Processes 8 lanes per
/// iteration using `_mm256_cvtepi8_epi32` -> `_mm256_cvtepi32_ps` -> fused
/// multiply/accumulate, then finishes any tail lanes in scalar `f64`.
#[cfg(target_arch = "x86_64")]
#[target_feature(enable = "avx2")]
unsafe fn cosine_int8_avx2(q: &[u8], scale: f64, query: &[f32], query_norm_sq: f64) -> f64 {
    use std::arch::x86_64::*;

    let len = q.len();
    let mut dot_acc = _mm256_setzero_ps();
    let mut norm_acc = _mm256_setzero_ps();
    let mut i = 0;

    while i + 8 <= len {
        // Load 8 signed bytes from q.
        let bytes = _mm_loadl_epi64(q.as_ptr().add(i) as *const __m128i);
        let ints = _mm256_cvtepi8_epi32(bytes);
        let qv = _mm256_cvtepi32_ps(ints);
        let bv = _mm256_loadu_ps(query.as_ptr().add(i));

        dot_acc = _mm256_add_ps(dot_acc, _mm256_mul_ps(qv, bv));
        norm_acc = _mm256_add_ps(norm_acc, _mm256_mul_ps(qv, qv));
        i += 8;
    }

    let mut dot_buf = [0.0_f32; 8];
    let mut norm_buf = [0.0_f32; 8];
    _mm256_storeu_ps(dot_buf.as_mut_ptr(), dot_acc);
    _mm256_storeu_ps(norm_buf.as_mut_ptr(), norm_acc);

    let mut dot: f64 = dot_buf.iter().map(|&x| x as f64).sum();
    let mut norm_q: f64 = norm_buf.iter().map(|&x| x as f64).sum();

    while i < len {
        let qv = q[i] as i8 as f64;
        dot += qv * (query[i] as f64);
        norm_q += qv * qv;
        i += 1;
    }

    if norm_q == 0.0 || query_norm_sq == 0.0 {
        return 0.0;
    }
    let sign = if scale < 0.0 { -1.0 } else { 1.0 };
    sign * dot / (norm_q.sqrt() * query_norm_sq.sqrt())
}

#[inline]
pub fn cosine_int8(q: &[u8], scale: f64, query: &[f32], query_norm_sq: f64) -> f64 {
    if q.is_empty() || q.len() != query.len() || scale == 0.0 || query_norm_sq == 0.0 {
        return 0.0;
    }
    #[cfg(target_arch = "x86_64")]
    {
        if is_x86_feature_detected!("avx2") {
            return unsafe { cosine_int8_avx2(q, scale, query, query_norm_sq) };
        }
    }
    cosine_int8_scalar(q, scale, query, query_norm_sq)
}

/// Scan int8-quantized symbol embeddings for `model` in `db` using parallel
/// rayon scoring + AVX2 SIMD (with scalar fallback) and return the top-k
/// cosine matches in O(n + k log k).
pub fn vec_search(
    db: &str,
    model: &str,
    query: &[f32],
    top_k: usize,
) -> Result<Vec<VecMatch>, String> {
    if db.is_empty() {
        return Err("db is required".to_string());
    }
    if query.is_empty() {
        return Err("query is required".to_string());
    }
    let query_norm_sq: f64 = query.iter().map(|&x| (x as f64) * (x as f64)).sum();
    if query_norm_sq == 0.0 {
        return Ok(Vec::new());
    }

    let rows = load_vectors_cached(db, model)?;

    let mut matches: Vec<VecMatch> = rows
        .par_iter()
        .filter_map(|row| {
            let score = cosine_int8(&row.vec, row.scale, query, query_norm_sq);
            if score > 0.0 {
                Some(VecMatch {
                    symbol_rowid: row.rowid,
                    name: row.name.clone(),
                    file: row.file.clone(),
                    line: row.line,
                    score,
                })
            } else {
                None
            }
        })
        .collect();

    let k = if top_k == 0 { 20 } else { top_k };
    if matches.len() > k {
        matches.select_nth_unstable_by(k, |a, b| b.score.total_cmp(&a.score));
        matches.truncate(k);
    }
    matches.sort_by(|a, b| b.score.total_cmp(&a.score));
    Ok(matches)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn simd_matches_scalar_within_epsilon() {
        let query: Vec<f32> = (0..256).map(|i| ((i as f32) * 0.13).sin()).collect();
        let vec_u8: Vec<u8> = query
            .iter()
            .map(|&v| (v * 100.0).round().clamp(-127.0, 127.0) as i8 as u8)
            .collect();
        let qn: f64 = query.iter().map(|&x| (x as f64) * (x as f64)).sum();
        let scalar = cosine_int8_scalar(&vec_u8, 0.01, &query, qn);
        let fast = cosine_int8(&vec_u8, 0.01, &query, qn);
        assert!((scalar - fast).abs() < 1e-5, "scalar={scalar} fast={fast}");
        assert!(fast > 0.999, "expected near-1.0 self similarity, got {fast}");
    }

    #[test]
    fn vec_search_ranks_sqlite_rows() {
        let dir = std::env::temp_dir().join("kern_accel_vecsearch_test.sqlite");
        let _ = std::fs::remove_file(&dir);
        let conn = Connection::open(&dir).unwrap();
        conn.execute_batch(
            "CREATE TABLE symbols (rowid INTEGER PRIMARY KEY, name TEXT, file TEXT, line INTEGER);
             CREATE TABLE symbol_embeddings (symbol_rowid INTEGER, model TEXT, scale REAL, vec BLOB);",
        )
        .unwrap();
        conn.execute(
            "INSERT INTO symbols (rowid, name, file, line) VALUES (1, 'Exact', 'a.go', 10), (2, 'Orth', 'b.go', 20)",
            [],
        )
        .unwrap();
        let v1: Vec<u8> = vec![100_i8 as u8, 0, 0, 0, 0, 0, 0, 0, 50_i8 as u8];
        let v2: Vec<u8> = vec![0, 100_i8 as u8, 0, 0, 0, 0, 0, 0, 0];
        conn.execute(
            "INSERT INTO symbol_embeddings VALUES (1, 'm', 0.01, ?1), (2, 'm', 0.01, ?2)",
            rusqlite::params![v1, v2],
        )
        .unwrap();
        drop(conn);

        let hits = vec_search(dir.to_str().unwrap(), "m", &[1.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.5], 5).unwrap();
        let _ = std::fs::remove_file(&dir);
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].name, "Exact");
        assert!(hits[0].score > 0.99);
    }
}
