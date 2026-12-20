use rayon::prelude::*;

const DIM: usize = 256;

/// Offline deterministic code-aware embedder (256-dim, unit-normalized f32).
/// Splits camelCase/PascalCase/snake_case/kebab-case identifiers, preserves
/// full tokens, adjacent bigrams, and character 3-grams so semantically close
/// identifiers (e.g. `HandleAuth` vs `auth_handler`) achieve high cosine
/// similarity with zero external model/runtime requirements.
pub fn embed_batch(_model: &str, texts: &[String]) -> Result<Vec<Vec<f32>>, String> {
    if texts.len() >= 16 {
        Ok(texts.par_iter().map(|t| embed_one(t)).collect())
    } else {
        Ok(texts.iter().map(|t| embed_one(t)).collect())
    }
}

fn split_identifier(raw: &str) -> Vec<String> {
    let mut parts = Vec::new();
    let mut cur = String::new();
    let chars: Vec<char> = raw.chars().collect();
    for (i, &c) in chars.iter().enumerate() {
        if c == '_' {
            if !cur.is_empty() {
                parts.push(cur.to_lowercase());
                cur.clear();
            }
            continue;
        }
        let is_boundary = c.is_uppercase()
            && i > 0
            && (chars[i - 1].is_lowercase()
                || (i + 1 < chars.len() && chars[i + 1].is_lowercase() && chars[i - 1].is_uppercase()));
        if is_boundary && !cur.is_empty() {
            parts.push(cur.to_lowercase());
            cur.clear();
        }
        cur.push(c);
    }
    if !cur.is_empty() {
        parts.push(cur.to_lowercase());
    }
    parts
}

fn embed_one(text: &str) -> Vec<f32> {
    let mut v = vec![0.0_f32; DIM];
    let raw_tokens: Vec<&str> = text
        .split(|c: char| !(c.is_alphanumeric() || c == '_'))
        .filter(|t| !t.is_empty())
        .collect();

    let mut subtokens = Vec::with_capacity(raw_tokens.len() * 2);
    for raw in &raw_tokens {
        let lower = raw.to_lowercase();
        add_feature(&mut v, &lower, 0.8);
        let parts = split_identifier(raw);
        for p in parts {
            if p.len() >= 2 {
                // Sublinear weighting boosts discriminative code terms.
                let w = if p.len() >= 4 { 1.0 } else { 0.6 };
                add_feature(&mut v, &p, w);
                add_char_trigrams(&mut v, &p, 0.25);
                subtokens.push(p);
            }
        }
    }

    for w in subtokens.windows(2) {
        let bigram = format!("{}_{}", w[0], w[1]);
        add_feature(&mut v, &bigram, 0.55);
    }

    let norm: f32 = v.iter().map(|x| x * x).sum::<f32>().sqrt();
    if norm > 0.0 {
        let inv = 1.0 / norm;
        for x in &mut v {
            *x *= inv;
        }
    }
    v
}

fn add_char_trigrams(v: &mut [f32], token: &str, weight: f32) {
    let bytes = token.as_bytes();
    if bytes.len() < 4 {
        return;
    }
    for win in bytes.windows(3) {
        if let Ok(s) = std::str::from_utf8(win) {
            add_feature(v, s, weight);
        }
    }
}

#[inline]
fn add_feature(v: &mut [f32], feature: &str, weight: f32) {
    let mut hash: u64 = 0xcbf29ce484222325;
    for b in feature.as_bytes() {
        hash ^= *b as u64;
        hash = hash.wrapping_mul(0x100000001b3);
    }
    let idx = (hash as usize) % DIM;
    let sign = if (hash >> 32) & 1 == 0 { 1.0 } else { -1.0 };
    v[idx] += sign * weight;
}

#[cfg(test)]
mod tests {
    use super::*;

    fn cosine(a: &[f32], b: &[f32]) -> f32 {
        a.iter().zip(b.iter()).map(|(x, y)| x * y).sum()
    }

    #[test]
    fn code_identifiers_share_semantic_similarity() {
        let texts = vec![
            "func HandleAuth(ctx) error".to_string(),
            "def auth_handler(request):".to_string(),
            "SELECT * FROM invoices".to_string(),
        ];
        let vecs = embed_batch("local", &texts).unwrap();
        assert_eq!(vecs.len(), 3);
        assert_eq!(vecs[0].len(), DIM);
        let sim_auth = cosine(&vecs[0], &vecs[1]);
        let sim_unrelated = cosine(&vecs[0], &vecs[2]);
        assert!(
            sim_auth > sim_unrelated + 0.1,
            "expected auth_handler closer to HandleAuth: auth={sim_auth} unrelated={sim_unrelated}"
        );
    }
}
