use std::collections::{HashMap, HashSet, VecDeque};

use serde::{Deserialize, Serialize};

#[derive(Deserialize, Clone)]
pub struct EffectEdge {
    pub from: String,
    pub to: String,
    #[serde(default)]
    pub opaque: bool,
}

#[derive(Serialize)]
pub struct EffectOutput {
    pub effects: HashMap<String, Vec<String>>,
    pub traces: HashMap<String, String>,
}

pub fn effect_propagate(
    edges: &[EffectEdge],
    sinks: &HashMap<String, Vec<String>>,
) -> Result<EffectOutput, String> {
    // Build reverse adjacency for non-opaque edges so we propagate backwards
    // from sink callees to all transitive callers.
    let mut rev: HashMap<&str, Vec<&str>> = HashMap::new();
    let mut direct_sinks: HashMap<&str, Vec<(&str, &str)>> = HashMap::new();

    for e in edges {
        if e.opaque || e.to.starts_with('?') {
            continue;
        }
        rev.entry(e.to.as_str()).or_default().push(e.from.as_str());
        for (eff, patterns) in sinks {
            if patterns.iter().any(|pat| matches_sink(&e.to, pat)) {
                direct_sinks
                    .entry(e.from.as_str())
                    .or_default()
                    .push((eff.as_str(), e.to.as_str()));
            }
        }
    }

    let mut node_effects: HashMap<String, HashSet<String>> = HashMap::new();
    let mut traces: HashMap<String, String> = HashMap::new();

    // Seed direct sink callers, then BFS upwards through reverse edges.
    for (seed_node, effs) in direct_sinks {
        for (eff, sink_target) in effs {
            let mut queue: VecDeque<(&str, String)> = VecDeque::new();
            let mut visited: HashSet<&str> = HashSet::new();
            let trace = format!("{} -> {}", seed_node, sink_target);
            if node_effects
                .entry(seed_node.to_string())
                .or_default()
                .insert(eff.to_string())
            {
                traces
                    .entry(format!("{}\x00{}", seed_node, eff))
                    .or_insert_with(|| trace.clone());
            }
            visited.insert(seed_node);
            queue.push_back((seed_node, trace));

            while let Some((cur, path)) = queue.pop_front() {
                if let Some(callers) = rev.get(cur) {
                    for &caller in callers {
                        if !visited.insert(caller) {
                            continue;
                        }
                        let next_path = format!("{} -> {}", caller, path);
                        node_effects
                            .entry(caller.to_string())
                            .or_default()
                            .insert(eff.to_string());
                        traces
                            .entry(format!("{}\x00{}", caller, eff))
                            .or_insert_with(|| next_path.clone());
                        queue.push_back((caller, next_path));
                    }
                }
            }
        }
    }

    let mut effects = HashMap::with_capacity(node_effects.len());
    for (k, set) in node_effects {
        let mut list: Vec<String> = set.into_iter().collect();
        list.sort();
        effects.insert(k, list);
    }

    Ok(EffectOutput { effects, traces })
}

fn matches_sink(target: &str, pat: &str) -> bool {
    if target == pat {
        return true;
    }
    if let Some(prefix) = pat.strip_suffix('*') {
        return target.starts_with(prefix);
    }
    target.ends_with(pat) && (target.len() == pat.len() || target[..target.len() - pat.len()].ends_with('.'))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn propagates_multi_hop_and_blocks_opaque() {
        let edges = vec![
            EffectEdge { from: "a".into(), to: "b".into(), opaque: false },
            EffectEdge { from: "b".into(), to: "c".into(), opaque: false },
            EffectEdge { from: "c".into(), to: "d".into(), opaque: false },
            EffectEdge { from: "d".into(), to: "e".into(), opaque: false },
            EffectEdge { from: "e".into(), to: "os.ReadFile".into(), opaque: false },
            EffectEdge { from: "poly_caller".into(), to: "?Close".into(), opaque: true },
            EffectEdge { from: "?Close".into(), to: "os.Remove".into(), opaque: false },
        ];
        let mut sinks = HashMap::new();
        sinks.insert("effect:fs".into(), vec!["os.ReadFile".into(), "os.Remove".into()]);
        let out = effect_propagate(&edges, &sinks).unwrap();
        assert_eq!(out.effects.get("a").unwrap(), &vec!["effect:fs".to_string()]);
        assert!(!out.effects.contains_key("poly_caller"));
    }
}
