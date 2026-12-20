use std::path::Path;

use ignore::WalkBuilder;
use rayon::prelude::*;
use serde::Serialize;

#[derive(Debug, Serialize)]
pub struct IndexedSymbol {
    pub name: String,
    pub kind: String,
    pub line: usize,
    pub end: usize,
    pub receiver: String,
    pub language: String,
}

#[derive(Debug, Serialize)]
pub struct IndexedFile {
    pub path: String,
    pub symbols: Vec<IndexedSymbol>,
}

const SOURCE_EXTS: &[&str] = &[
    "ts", "tsx", "js", "jsx", "mjs", "cjs", "py", "rs", "java", "kt", "go", "rb", "php", "cs",
    "c", "cc", "cpp", "h", "hpp", "swift", "scala", "dart", "vue", "svelte",
];

fn is_source(p: &str) -> bool {
    Path::new(p)
        .extension()
        .and_then(|e| e.to_str())
        .map(|e| SOURCE_EXTS.contains(&e.to_lowercase().as_str()))
        .unwrap_or(false)
}

/// Parallel source walk + scope-aware declaration extractor. Returns per-file
/// symbol spans (with receiver/owner tracking for classes and Rust `impl`
/// blocks) for the requested files (or every ignore-aware source file under
/// `root` when `files` is empty). Go files stay with the Go `go/ast`
/// extractor; this accelerates the foreign-language delta on the sidecar path.
pub fn index_delta(root: &str, files: &[String]) -> Result<Vec<IndexedFile>, String> {
    let paths: Vec<String> = if !files.is_empty() {
        files.to_vec()
    } else {
        WalkBuilder::new(root)
            .build()
            .filter_map(|e| e.ok())
            .filter(|e| e.file_type().map(|t| t.is_file()).unwrap_or(false))
            .map(|e| e.path().to_string_lossy().to_string())
            .filter(|p| is_source(p))
            .collect()
    };

    let mut out: Vec<IndexedFile> = paths
        .par_iter()
        .filter_map(|p| {
            if !is_source(p) {
                return None;
            }
            let full = if Path::new(p).is_absolute() {
                p.clone()
            } else {
                Path::new(root).join(p).to_string_lossy().to_string()
            };
            let rel = if Path::new(p).is_absolute() {
                Path::new(p)
                    .strip_prefix(root)
                    .map(|x| x.to_string_lossy().replace('\\', "/"))
                    .unwrap_or_else(|_| p.replace('\\', "/"))
            } else {
                p.replace('\\', "/")
            };
            let text = std::fs::read_to_string(&full).ok()?;
            let symbols = extract(&text, &rel);
            Some(IndexedFile { path: rel, symbols })
        })
        .collect();
    out.sort_by(|a, b| a.path.cmp(&b.path));
    Ok(out)
}

fn extract(text: &str, path: &str) -> Vec<IndexedSymbol> {
    let ext = Path::new(path)
        .extension()
        .and_then(|e| e.to_str())
        .unwrap_or("")
        .to_lowercase();
    let mut out = Vec::new();
    let lines: Vec<&str> = text.lines().collect();

    // Track active owner scope (class name or Rust impl target) with its
    // closing line (0-indexed) so methods inherit `receiver`.
    let mut scope: Option<(String, usize)> = None;

    for (i, raw) in lines.iter().enumerate() {
        if let Some((_, end_line)) = scope {
            if i > end_line {
                scope = None;
            }
        }
        let line = raw.trim();
        if line.is_empty()
            || line.starts_with("//")
            || line.starts_with('#')
            || line.starts_with("/*")
            || line.starts_with('*')
        {
            continue;
        }
        let indent = raw.len() - raw.trim_start().len();

        let (kind, name, is_owner) = match ext.as_str() {
            "js" | "jsx" | "ts" | "tsx" | "mjs" | "cjs" => parse_js_ts(line),
            "py" => parse_py(line),
            "rs" => {
                if let Some(target) = parse_rs_impl(line) {
                    let end = find_block_end(&lines, i, &ext, indent);
                    scope = Some((target, end));
                    continue;
                }
                parse_rs(line)
            }
            "java" | "kt" | "cs" | "swift" | "scala" | "dart" => parse_jvm_like(line),
            "rb" => parse_rb(line),
            "php" => parse_php(line),
            _ => continue,
        };

        if name.is_empty() || kind.is_empty() {
            continue;
        }

        let end = find_block_end(&lines, i, &ext, indent);
        let receiver = if !is_owner {
            scope
                .as_ref()
                .map(|(owner, _)| owner.clone())
                .unwrap_or_default()
        } else {
            scope = Some((name.clone(), end));
            String::new()
        };

        let final_kind = if !receiver.is_empty() && kind == "func" {
            "method".to_string()
        } else {
            kind
        };

        out.push(IndexedSymbol {
            name,
            kind: final_kind,
            line: i + 1,
            end: end + 1,
            receiver,
            language: ext.clone(),
        });
    }
    out
}

fn strip_js_modifiers(line: &str) -> &str {
    let mut s = line;
    loop {
        let next = s
            .strip_prefix("export ")
            .or_else(|| s.strip_prefix("default "))
            .or_else(|| s.strip_prefix("declare "))
            .or_else(|| s.strip_prefix("abstract "))
            .or_else(|| s.strip_prefix("async "))
            .or_else(|| s.strip_prefix("static "))
            .or_else(|| s.strip_prefix("public "))
            .or_else(|| s.strip_prefix("private "))
            .or_else(|| s.strip_prefix("protected "));
        match next {
            Some(rest) => s = rest.trim_start(),
            None => return s,
        }
    }
}

fn parse_js_ts(line: &str) -> (String, String, bool) {
    let s = strip_js_modifiers(line);
    if let Some(rest) = s.strip_prefix("function ").or_else(|| s.strip_prefix("function* ")) {
        return ("func".to_string(), ident(rest).to_string(), false);
    }
    if let Some(rest) = s.strip_prefix("class ") {
        return ("class".to_string(), ident(rest).to_string(), true);
    }
    if let Some(rest) = s.strip_prefix("interface ") {
        return ("interface".to_string(), ident(rest).to_string(), true);
    }
    if let Some(rest) = s.strip_prefix("type ") {
        return ("type".to_string(), ident(rest).to_string(), false);
    }
    if let Some(rest) = s.strip_prefix("enum ") {
        return ("type".to_string(), ident(rest).to_string(), false);
    }
    // Arrow / function expressions: `const foo = (...) =>` or `const foo = async (...) =>`
    if let Some(rest) = s.strip_prefix("const ").or_else(|| s.strip_prefix("let ")) {
        let n = ident(rest);
        if !n.is_empty() && (rest.contains("=>") || rest.contains("= function")) {
            return ("func".to_string(), n.to_string(), false);
        }
    }
    (String::new(), String::new(), false)
}

fn parse_py(line: &str) -> (String, String, bool) {
    let s = line.strip_prefix("async ").unwrap_or(line);
    if let Some(rest) = s.strip_prefix("def ") {
        return ("func".to_string(), ident(rest).to_string(), false);
    }
    if let Some(rest) = s.strip_prefix("class ") {
        return ("class".to_string(), ident(rest).to_string(), true);
    }
    (String::new(), String::new(), false)
}

fn parse_rs_impl(line: &str) -> Option<String> {
    let rest = line.strip_prefix("impl")?;
    if !rest.starts_with(' ') && !rest.starts_with('<') {
        return None;
    }
    // Skip optional generic params: `impl<T> Foo<T>` -> `Foo`
    let after_generics = if let Some(lt) = rest.strip_prefix('<') {
        lt.split_once('>').map(|(_, r)| r.trim_start()).unwrap_or(rest)
    } else {
        rest.trim_start()
    };
    // Handle `impl Trait for Type`
    let target = if let Some((_, after_for)) = after_generics.split_once(" for ") {
        after_for.trim_start()
    } else {
        after_generics
    };
    let name = ident(target);
    if name.is_empty() {
        None
    } else {
        Some(name.to_string())
    }
}

fn parse_rs(line: &str) -> (String, String, bool) {
    let mut s = line;
    loop {
        let next = s
            .strip_prefix("pub(crate) ")
            .or_else(|| s.strip_prefix("pub(super) "))
            .or_else(|| s.strip_prefix("pub "))
            .or_else(|| s.strip_prefix("async "))
            .or_else(|| s.strip_prefix("unsafe "))
            .or_else(|| s.strip_prefix("const "));
        match next {
            Some(rest) => s = rest.trim_start(),
            None => break,
        }
    }
    if let Some(rest) = s.strip_prefix("fn ") {
        return ("func".to_string(), ident(rest).to_string(), false);
    }
    if let Some(rest) = s
        .strip_prefix("struct ")
        .or_else(|| s.strip_prefix("enum "))
    {
        return ("struct".to_string(), ident(rest).to_string(), false);
    }
    if let Some(rest) = s.strip_prefix("trait ") {
        return ("interface".to_string(), ident(rest).to_string(), true);
    }
    (String::new(), String::new(), false)
}

fn parse_jvm_like(line: &str) -> (String, String, bool) {
    let s = strip_js_modifiers(line);
    for (kw, kind, owner) in [
        ("class ", "class", true),
        ("interface ", "interface", true),
        ("enum ", "type", false),
        ("struct ", "struct", true),
        ("record ", "struct", false),
        ("fun ", "func", false),
        ("function ", "func", false),
    ] {
        if let Some(rest) = s.strip_prefix(kw) {
            let n = ident(rest);
            if !n.is_empty() {
                return (kind.to_string(), n.to_string(), owner);
            }
        }
    }
    (String::new(), String::new(), false)
}

fn parse_rb(line: &str) -> (String, String, bool) {
    if let Some(rest) = line.strip_prefix("def ") {
        let name = rest
            .strip_prefix("self.")
            .unwrap_or(rest);
        return ("func".to_string(), ident(name).to_string(), false);
    }
    if let Some(rest) = line.strip_prefix("class ").or_else(|| line.strip_prefix("module ")) {
        return ("class".to_string(), ident(rest).to_string(), true);
    }
    (String::new(), String::new(), false)
}

fn parse_php(line: &str) -> (String, String, bool) {
    if let Some(pos) = line.find("function ") {
        return ("func".to_string(), ident(&line[pos + 9..]).to_string(), false);
    }
    if let Some(pos) = line.find("class ") {
        return ("class".to_string(), ident(&line[pos + 6..]).to_string(), true);
    }
    (String::new(), String::new(), false)
}

fn ident(s: &str) -> &str {
    let s = s.trim_start();
    let end = s
        .char_indices()
        .find(|(_, c)| !(c.is_alphanumeric() || *c == '_' || *c == '$'))
        .map(|(i, _)| i)
        .unwrap_or(s.len());
    &s[..end]
}

fn find_block_end(lines: &[&str], start: usize, ext: &str, indent: usize) -> usize {
    if matches!(ext, "py") {
        let mut end = start;
        for (j, l) in lines.iter().enumerate().skip(start + 1) {
            if l.trim().is_empty() {
                continue;
            }
            let ind = l.len() - l.trim_start().len();
            if ind <= indent {
                break;
            }
            end = j;
        }
        return end;
    }
    if matches!(ext, "rb") {
        let mut depth = 0_i32;
        for (j, l) in lines.iter().enumerate().skip(start) {
            let t = l.trim();
            if t.starts_with("def ")
                || t.starts_with("class ")
                || t.starts_with("module ")
                || t.starts_with("if ")
                || t.starts_with("do")
            {
                depth += 1;
            }
            if t == "end" {
                depth -= 1;
                if depth <= 0 {
                    return j;
                }
            }
        }
        return start;
    }
    let mut depth = 0_i32;
    let mut saw_open = false;
    for (j, l) in lines.iter().enumerate().skip(start) {
        for ch in l.chars() {
            if ch == '{' {
                depth += 1;
                saw_open = true;
            } else if ch == '}' {
                depth -= 1;
                if saw_open && depth <= 0 {
                    return j;
                }
            }
        }
        if !saw_open && l.trim_end().ends_with(';') {
            return j;
        }
    }
    start
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn extracts_ts_exports_and_arrows() {
        let src = r#"
export class AuthService {
  constructor() {}
}
export async function handleLogin(req: Request) {
  return req;
}
export const verifyToken = (t: string) => t.length > 0;
"#;
        let syms = extract(src, "src/auth.ts");
        let names: Vec<&str> = syms.iter().map(|s| s.name.as_str()).collect();
        assert!(names.contains(&"AuthService"), "got {names:?}");
        assert!(names.contains(&"handleLogin"), "got {names:?}");
        assert!(names.contains(&"verifyToken"), "got {names:?}");
    }

    #[test]
    fn extracts_rust_impl_method_receivers() {
        let src = r#"
pub struct Engine {}
impl Engine {
    pub fn start(&self) {
    }
}
"#;
        let syms = extract(src, "src/engine.rs");
        let start = syms.iter().find(|s| s.name == "start").expect("start method");
        assert_eq!(start.kind, "method");
        assert_eq!(start.receiver, "Engine");
    }

    #[test]
    fn extracts_python_class_methods() {
        let src = "class Worker:\n    async def run(self):\n        return 1\n";
        let syms = extract(src, "worker.py");
        let run = syms.iter().find(|s| s.name == "run").expect("run method");
        assert_eq!(run.kind, "method");
        assert_eq!(run.receiver, "Worker");
    }
}
