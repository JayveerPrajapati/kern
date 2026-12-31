use std::collections::{HashMap, HashSet, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::UNIX_EPOCH;

use aho_corasick::AhoCorasick;
use ignore::WalkBuilder;
use rayon::prelude::*;
use serde::{Deserialize, Serialize};

#[derive(Serialize)]
pub struct FileEntry {
    pub path: String,
    pub mtime_ms: u64,
    pub size: u64,
}

#[derive(Serialize)]
pub struct TextMatch {
    pub path: String,
    pub line: usize,
    pub text: String,
}

#[derive(Serialize)]
pub struct SecPrefilterMatch {
    pub path: String,
    pub lines: Vec<usize>,
}

#[derive(Deserialize, Clone)]
pub struct GraphEdge {
    pub from: String,
    pub to: String,
    #[serde(default)]
    pub opaque: bool,
}

#[derive(Serialize)]
pub struct BlastOutput {
    pub impacted: Vec<String>,
    pub depth_by_node: HashMap<String, usize>,
}

#[derive(Serialize)]
pub struct CommunityOutput {
    pub communities: Vec<Vec<String>>,
}

static ADJ_CACHE: OnceLock<Mutex<(u64, Arc<Adjacency>)>> = OnceLock::new();

struct Adjacency {
    out: HashMap<String, Vec<String>>,
    rev: HashMap<String, Vec<String>>,
    nodes: Vec<String>,
}

fn collect_paths(root: &str, files: &[String]) -> Vec<PathBuf> {
    if !files.is_empty() {
        return files
            .iter()
            .map(|f| {
                let p = Path::new(f);
                if p.is_absolute() {
                    p.to_path_buf()
                } else {
                    Path::new(root).join(f)
                }
            })
            .collect();
    }
    let mut out = Vec::new();
    let walker = WalkBuilder::new(root)
        .hidden(true)
        .git_ignore(true)
        .build();
    for entry in walker.flatten() {
        if entry.file_type().map(|t| t.is_file()).unwrap_or(false) {
            out.push(entry.into_path());
        }
    }
    out
}

fn rel_slash(root: &str, p: &Path) -> String {
    p.strip_prefix(root)
        .unwrap_or(p)
        .to_string_lossy()
        .replace('\\', "/")
}

pub fn dirty_files(root: &str, since_ms: u64, files: &[String]) -> Result<Vec<FileEntry>, String> {
    if root.is_empty() {
        return Err("root is required".into());
    }
    let paths = collect_paths(root, files);
    let mut entries: Vec<FileEntry> = paths
        .par_iter()
        .filter_map(|p| {
            let meta = std::fs::metadata(p).ok()?;
            if !meta.is_file() {
                return None;
            }
            let mtime_ms = meta
                .modified()
                .ok()
                .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
                .map(|d| d.as_millis() as u64)
                .unwrap_or(0);
            if since_ms > 0 && mtime_ms <= since_ms {
                return None;
            }
            Some(FileEntry {
                path: rel_slash(root, p),
                mtime_ms,
                size: meta.len(),
            })
        })
        .collect();
    entries.sort_by(|a, b| a.path.cmp(&b.path));
    Ok(entries)
}

pub fn search_text(
    root: &str,
    query: &str,
    files: &[String],
    max_matches: usize,
) -> Result<Vec<TextMatch>, String> {
    if root.is_empty() || query.is_empty() {
        return Err("root and query are required".into());
    }
    let ac = AhoCorasick::builder()
        .ascii_case_insensitive(true)
        .build([query])
        .map_err(|e| e.to_string())?;
    let paths = collect_paths(root, files);
    let mut matches: Vec<TextMatch> = paths
        .par_iter()
        .flat_map_iter(|p| {
            let Ok(bytes) = std::fs::read(p) else {
                return Vec::new();
            };
            if bytes.len() > 2 * 1024 * 1024 || bytes.contains(&0) {
                return Vec::new();
            }
            let text = String::from_utf8_lossy(&bytes);
            let rel = rel_slash(root, p);
            let mut local = Vec::new();
            for (idx, line) in text.lines().enumerate() {
                if ac.is_match(line) {
                    local.push(TextMatch {
                        path: rel.clone(),
                        line: idx + 1,
                        text: line.chars().take(240).collect(),
                    });
                }
            }
            local
        })
        .collect();
    matches.sort_by(|a, b| a.path.cmp(&b.path).then(a.line.cmp(&b.line)));
    if max_matches > 0 && matches.len() > max_matches {
        matches.truncate(max_matches);
    }
    Ok(matches)
}

pub fn sec_scan_prefilter(
    root: &str,
    files: &[String],
    patterns: &[String],
) -> Result<Vec<SecPrefilterMatch>, String> {
    if root.is_empty() || patterns.is_empty() {
        return Err("root and patterns are required".into());
    }
    let ac = AhoCorasick::builder()
        .ascii_case_insensitive(true)
        .build(patterns)
        .map_err(|e| e.to_string())?;
    let paths = collect_paths(root, files);
    let mut out: Vec<SecPrefilterMatch> = paths
        .par_iter()
        .filter_map(|p| {
            let bytes = std::fs::read(p).ok()?;
            if bytes.len() > 2 * 1024 * 1024 || bytes.contains(&0) || !ac.is_match(&bytes) {
                return None;
            }
            let text = String::from_utf8_lossy(&bytes);
            let mut lines = Vec::new();
            for (idx, line) in text.lines().enumerate() {
                if ac.is_match(line) {
                    lines.push(idx + 1);
                }
            }
            if lines.is_empty() {
                return None;
            }
            Some(SecPrefilterMatch {
                path: rel_slash(root, p),
                lines,
            })
        })
        .collect();
    out.sort_by(|a, b| a.path.cmp(&b.path));
    Ok(out)
}

fn edge_fingerprint(edges: &[GraphEdge]) -> u64 {
    let mut h: u64 = 14695981039346656037;
    for e in edges {
        for b in e.from.bytes().chain(e.to.bytes()) {
            h ^= b as u64;
            h = h.wrapping_mul(1099511628211);
        }
        h ^= if e.opaque { 1 } else { 0 };
        h = h.wrapping_mul(1099511628211);
    }
    h
}

fn build_adj(edges: &[GraphEdge]) -> Arc<Adjacency> {
    let fp = edge_fingerprint(edges);
    let cache = ADJ_CACHE.get_or_init(|| {
        Mutex::new((
            0,
            Arc::new(Adjacency {
                out: HashMap::new(),
                rev: HashMap::new(),
                nodes: Vec::new(),
            }),
        ))
    });
    if let Ok(guard) = cache.lock() {
        if guard.0 == fp && !guard.1.nodes.is_empty() {
            return Arc::clone(&guard.1);
        }
    }
    let mut out: HashMap<String, Vec<String>> = HashMap::new();
    let mut rev: HashMap<String, Vec<String>> = HashMap::new();
    let mut node_set: HashSet<String> = HashSet::new();
    for e in edges {
        node_set.insert(e.from.clone());
        node_set.insert(e.to.clone());
        if e.opaque || e.to.starts_with('?') {
            continue;
        }
        out.entry(e.from.clone()).or_default().push(e.to.clone());
        rev.entry(e.to.clone()).or_default().push(e.from.clone());
    }
    let mut nodes: Vec<String> = node_set.into_iter().collect();
    nodes.sort();
    let adj = Arc::new(Adjacency { out, rev, nodes });
    if let Ok(mut guard) = cache.lock() {
        *guard = (fp, Arc::clone(&adj));
    }
    adj
}

pub fn blast_radius(
    edges: &[GraphEdge],
    targets: &[String],
    max_depth: usize,
) -> Result<BlastOutput, String> {
    let adj = build_adj(edges);
    let limit = if max_depth == 0 { usize::MAX } else { max_depth };
    let mut depth_by_node: HashMap<String, usize> = HashMap::new();
    let mut q: VecDeque<(String, usize)> = VecDeque::new();
    for t in targets {
        depth_by_node.insert(t.clone(), 0);
        q.push_back((t.clone(), 0));
    }
    while let Some((cur, d)) = q.pop_front() {
        if d >= limit {
            continue;
        }
        if let Some(callers) = adj.rev.get(&cur) {
            for c in callers {
                if !depth_by_node.contains_key(c) {
                    depth_by_node.insert(c.clone(), d + 1);
                    q.push_back((c.clone(), d + 1));
                }
            }
        }
    }
    let mut impacted: Vec<String> = depth_by_node
        .iter()
        .filter(|&(_, &d)| d > 0)
        .map(|(k, _)| k.clone())
        .collect();
    impacted.sort();
    Ok(BlastOutput {
        impacted,
        depth_by_node,
    })
}

pub fn communities(edges: &[GraphEdge]) -> Result<CommunityOutput, String> {
    let adj = build_adj(edges);
    let mut visited: HashSet<String> = HashSet::new();
    let mut comms: Vec<Vec<String>> = Vec::new();
    for start in &adj.nodes {
        if !visited.insert(start.clone()) {
            continue;
        }
        let mut comp = Vec::new();
        let mut q = VecDeque::new();
        q.push_back(start.clone());
        while let Some(cur) = q.pop_front() {
            comp.push(cur.clone());
            if let Some(neighbors) = adj.out.get(&cur) {
                for n in neighbors {
                    if visited.insert(n.clone()) {
                        q.push_back(n.clone());
                    }
                }
            }
            if let Some(neighbors) = adj.rev.get(&cur) {
                for n in neighbors {
                    if visited.insert(n.clone()) {
                        q.push_back(n.clone());
                    }
                }
            }
        }
        comp.sort();
        comms.push(comp);
    }
    comms.sort_by(|a, b| b.len().cmp(&a.len()).then(a[0].cmp(&b[0])));
    Ok(CommunityOutput { communities: comms })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn blast_radius_and_communities_work_with_opaque_edges() {
        let edges = vec![
            GraphEdge { from: "a".into(), to: "b".into(), opaque: false },
            GraphEdge { from: "b".into(), to: "c".into(), opaque: false },
            GraphEdge { from: "x".into(), to: "?c".into(), opaque: true },
        ];
        let br = blast_radius(&edges, &["c".to_string()], 5).unwrap();
        assert_eq!(br.impacted, vec!["a".to_string(), "b".to_string()]);
        let cm = communities(&edges).unwrap();
        assert!(!cm.communities.is_empty());
    }
}
