use std::path::Path;

use aho_corasick::AhoCorasick;
use ignore::WalkBuilder;
use rayon::prelude::*;

/// Fast parallel secret/PII file scanner. Returns the list of files (relative
/// to `root` when provided) that contain a known secret pattern. Full masking
/// stays in Go (`internal/pii`) so only a boolean prefilter crosses the wire.
pub fn scan_pii(root: &str, files: &[String]) -> Result<Vec<String>, String> {
    let patterns = [
        "AKIA",
        "ASIA",
        "ghp_",
        "gho_",
        "ghu_",
        "ghs_",
        "github_pat_",
        "sk-",
        "sk-ant-",
        "sk_live_",
        "xoxb-",
        "xoxp-",
        "xoxa-",
        "AIza",
        "ya29.",
        "-----BEGIN PRIVATE KEY-----",
        "-----BEGIN RSA PRIVATE KEY-----",
        "-----BEGIN EC PRIVATE KEY-----",
        "-----BEGIN OPENSSH PRIVATE KEY-----",
        "-----BEGIN PGP PRIVATE KEY BLOCK-----",
    ];
    let ac = AhoCorasick::new(patterns).map_err(|e| e.to_string())?;
    let paths: Vec<String> = if !files.is_empty() {
        files.to_vec()
    } else {
        WalkBuilder::new(root)
            .build()
            .filter_map(|e| e.ok())
            .filter(|e| e.file_type().map(|t| t.is_file()).unwrap_or(false))
            .map(|e| e.path().to_string_lossy().to_string())
            .collect()
    };

    let mut hits: Vec<String> = paths
        .par_iter()
        .filter_map(|p| {
            let full = if Path::new(p).is_absolute() {
                p.clone()
            } else {
                Path::new(root).join(p).to_string_lossy().to_string()
            };
            let content = std::fs::read(&full).ok()?;
            if ac.is_match(&content) {
                Some(p.clone())
            } else {
                None
            }
        })
        .collect();
    hits.sort();
    Ok(hits)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn scan_pii_flags_only_matching_files() {
        let dir = std::env::temp_dir().join("kern_accel_scan_test");
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(dir.join("clean.txt"), "hello world\n").unwrap();
        let sample = format!("{}{}-example\n", "token = ", "sk-ant-api03");
        std::fs::write(dir.join("secret.txt"), sample).unwrap();
        let hits = scan_pii(
            dir.to_str().unwrap(),
            &["clean.txt".to_string(), "secret.txt".to_string()],
        )
        .unwrap();
        let _ = std::fs::remove_dir_all(&dir);
        assert_eq!(hits, vec!["secret.txt"]);
    }
}
