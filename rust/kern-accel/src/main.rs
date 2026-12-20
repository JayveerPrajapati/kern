mod embedder;
mod indexer;
mod scanner;
mod vecsearch;

use std::io::{self, BufRead, Write};

use serde::{Deserialize, Serialize};

#[derive(Deserialize)]
struct Request {
    id: u64,
    op: String,
    #[serde(default)]
    root: String,
    #[serde(default)]
    db: String,
    #[serde(default)]
    model: String,
    #[serde(default)]
    query: Vec<f32>,
    #[serde(default)]
    top_k: usize,
    #[serde(default)]
    files: Vec<String>,
    #[serde(default)]
    texts: Vec<String>,
}

#[derive(Serialize)]
struct Response {
    id: u64,
    ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    result: Option<serde_json::Value>,
}

fn dispatch(req: Request) -> Response {
    let res = match req.op.as_str() {
        "ping" => Ok(serde_json::json!({"status": "ok", "engine": "rust"})),
        "index_delta" => indexer::index_delta(&req.root, &req.files)
            .and_then(|files| serde_json::to_value(files).map_err(|e| e.to_string())),
        "embed_batch" => embedder::embed_batch(&req.model, &req.texts)
            .and_then(|v| serde_json::to_value(v).map_err(|e| e.to_string())),
        "vec_search" => vecsearch::vec_search(&req.db, &req.model, &req.query, req.top_k)
            .and_then(|v| serde_json::to_value(v).map_err(|e| e.to_string())),
        "scan_pii" => scanner::scan_pii(&req.root, &req.files)
            .and_then(|v| serde_json::to_value(v).map_err(|e| e.to_string())),
        other => Err(format!("unsupported op: {}", other)),
    };
    match res {
        Ok(val) => Response {
            id: req.id,
            ok: true,
            error: None,
            result: Some(val),
        },
        Err(err) => Response {
            id: req.id,
            ok: false,
            error: Some(err),
            result: None,
        },
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args
        .iter()
        .any(|a| a == "--version" || a == "-V" || a == "version")
    {
        println!("kern-accel v{}", env!("CARGO_PKG_VERSION"));
        return;
    }
    let stdin = io::stdin();
    let mut stdout = io::stdout();
    for line in stdin.lock().lines() {
        let Ok(raw) = line else { break };
        if raw.trim().is_empty() {
            continue;
        }
        let resp = match serde_json::from_str::<Request>(&raw) {
            Ok(req) => dispatch(req),
            Err(e) => Response {
                id: 0,
                ok: false,
                error: Some(format!("invalid request: {}", e)),
                result: None,
            },
        };
        if let Ok(out) = serde_json::to_string(&resp) {
            let _ = writeln!(stdout, "{}", out);
            let _ = stdout.flush();
        }
    }
}
