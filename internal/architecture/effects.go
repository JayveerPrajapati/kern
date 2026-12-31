package architecture

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
	"github.com/JayveerPrajapati/kern/internal/guard"
	"github.com/JayveerPrajapati/kern/internal/index"
)

// DefaultEffectSinks returns the built-in curated stdlib/popular-library sink
// patterns per effect category across Go, Java, Python, TypeScript/JS, and Rust.
func DefaultEffectSinks() map[string][]string {
	return map[string][]string{
		"effect:fs": {
			"os.Open", "os.OpenFile", "os.Create", "os.ReadFile", "os.WriteFile", "os.Remove", "os.RemoveAll", "os.Mkdir*",
			"ioutil.ReadFile", "ioutil.WriteFile",
			"fs.readFile*", "fs.writeFile*", "fs.promises.*", "fs.unlink*",
			"open", "Path.read_text", "Path.write_text", "shutil.*",
			"Files.read*", "Files.write*", "FileInputStream", "FileOutputStream",
			"std::fs::*", "tokio::fs::*",
		},
		"effect:net": {
			"http.Get", "http.Post", "http.Do", "http.NewRequest*", "net.Dial*", "net.Listen*",
			"fetch", "axios.*", "http.request", "https.request", "net.connect",
			"requests.*", "httpx.*", "urllib.*", "socket.*", "aiohttp.*",
			"HttpClient.*", "RestTemplate.*", "WebClient.*", "URL.openConnection",
			"reqwest::*", "std::net::*", "tokio::net::*",
		},
		"effect:db": {
			"sql.Open", "db.Query*", "db.Exec*", "sqlx.*", "gorm.*", "pgx.*",
			"prisma.*", "knex.*", "typeorm.*", "mongoose.*", "pool.query",
			"sqlite3.*", "psycopg2.*", "sqlalchemy.*", "cursor.execute",
			"JdbcTemplate.*", "EntityManager.*", "DriverManager.*", "Statement.execute*",
			"sqlx::*", "diesel::*", "rusqlite::*",
		},
		"effect:env": {
			"os.Getenv", "os.LookupEnv", "os.Setenv", "os.Environ",
			"process.env*",
			"os.environ*", "os.getenv",
			"System.getenv", "System.getProperty",
			"std::env::*",
		},
		"effect:clock": {
			"time.Now", "time.Since", "time.Until",
			"Date.now", "performance.now",
			"time.time", "datetime.now", "datetime.utcnow",
			"Instant.now", "LocalDateTime.now", "System.currentTimeMillis",
			"std::time::SystemTime::now", "chrono::Utc::now",
		},
		"effect:unsafe": {
			"unsafe.Pointer",
			"eval", "Function",
			"exec", "pickle.loads",
			"Unsafe.getUnsafe",
		},
	}
}

func (e *Engine) mergedEffectSinks() map[string][]string {
	out := DefaultEffectSinks()
	if e != nil && e.config != nil {
		for eff, pats := range e.config.EffectSinks {
			out[eff] = append(out[eff], pats...)
		}
	}
	return out
}

func (e *Engine) hasEffectRules() bool {
	if e == nil || e.config == nil {
		return false
	}
	for _, l := range e.config.Layers {
		if len(l.ForbidsEffects) > 0 {
			return true
		}
	}
	for _, r := range e.config.Rules {
		if len(r.ForbidsEffects) > 0 {
			return true
		}
	}
	return false
}

// checkEffects propagates transitive side effects over DeclarationID-keyed call
// edges (keeping ?-ambiguous polymorphic edges opaque) and checks layer/rule
// forbids_effects constraints.
func (e *Engine) checkEffects(ix *index.Index, files []string) []Violation {
	if ix == nil || !e.hasEffectRules() {
		return nil
	}
	meta := map[string]index.Symbol{}
	byDecl := map[string]index.Symbol{}
	bySimple := map[string][]index.Symbol{}
	for _, s := range ix.Symbols {
		if _, ok := meta[s.FullName()]; !ok {
			meta[s.FullName()] = s
		}
		if did := s.DeclarationID(); did != "" {
			byDecl[did] = s
		}
		bySimple[s.Name] = append(bySimple[s.Name], s)
	}
	dirSet := indexDirs(ix)
	qualDirs := map[string]map[string]string{}
	for file, imps := range ix.ImportsByFile {
		m := map[string]string{}
		for _, imp := range imps {
			dir := importDir(imp.Path, dirSet)
			if dir == "" {
				continue
			}
			qual := imp.Alias
			if qual == "" {
				if p := ix.Pkgs[dir]; p != nil {
					qual = p.Name
				}
			}
			if qual == "" {
				qual = filepath.Base(dir)
			}
			m[qual] = dir
		}
		if len(m) > 0 {
			qualDirs[file] = m
		}
	}

	var edges []accel.EffectEdge
	for _, f := range files {
		if isTestFile(f) {
			continue
		}
		for _, s := range ix.SymbolsByFile[f] {
			fromID := s.DeclarationID()
			if fromID == "" {
				fromID = s.FullName()
			}
			for _, ce := range ix.Calls[s.FullName()] {
				if strings.HasPrefix(ce.Target, "?") {
					edges = append(edges, accel.EffectEdge{From: fromID, To: ce.Target, Opaque: true})
					continue
				}
				if rs, ok := resolveCallee(meta, bySimple, qualDirs[f], ce.Target); ok {
					toID := rs.DeclarationID()
					if toID == "" {
						toID = rs.FullName()
					}
					edges = append(edges, accel.EffectEdge{From: fromID, To: toID})
					continue
				}
				bare := ce.Target
				if i := strings.LastIndexByte(bare, '.'); i >= 0 {
					bare = bare[i+1:]
				}
				opaque := len(bySimple[bare]) > 1
				edges = append(edges, accel.EffectEdge{From: fromID, To: ce.Target, Opaque: opaque})
			}
		}
	}

	sinks := e.mergedEffectSinks()
	var prop *accel.EffectOutput
	if accel.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if out, err := accel.EffectPropagate(ctx, edges, sinks); err == nil {
			prop = out
		}
		cancel()
	}
	if prop == nil {
		prop = propagateEffectsGo(edges, sinks)
	}

	layers := buildLayerSpecs(e.config.Layers)
	var out []Violation
	for _, f := range files {
		if isTestFile(f) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(f))
		for _, s := range ix.SymbolsByFile[f] {
			id := s.DeclarationID()
			if id == "" {
				id = s.FullName()
			}
			effs := prop.Effects[id]
			if len(effs) == 0 {
				continue
			}
			out = append(out, e.evaluateSymbolEffects(s, id, dir, effs, prop.Traces, layers)...)
		}
	}
	return out
}

func (e *Engine) evaluateSymbolEffects(s index.Symbol, id, dir string, effs []string, traces map[string]string, layers []layerSpec) []Violation {
	var out []Violation
	fromLayers := layersContaining(layers, dir)

	for _, l := range e.config.Layers {
		if len(l.ForbidsEffects) == 0 || !containsLayer(fromLayers, l.Name) {
			continue
		}
		allowed := toSet(l.AllowsEffects)
		forbidden := toSet(l.ForbidsEffects)
		for _, eff := range effs {
			if forbidden[eff] && !allowed[eff] {
				trace := traces[id+"\x00"+eff]
				out = append(out, Violation{
					Violation: guard.Violation{
						CallerFile: s.File,
						CalleeFile: eff,
						Symbol:     s.Name + " (" + trace + ")",
						Line:       s.Line,
						RuleFrom:   "layer:" + l.Name,
						RuleTo:     eff,
					},
					RuleID:   "effect." + l.Name + "." + eff,
					Severity: "warning",
				})
			}
		}
	}

	for _, r := range e.config.Rules {
		if r.Action != "forbid" || len(r.ForbidsEffects) == 0 {
			continue
		}
		match := true
		if r.From != "" {
			match = matchDir(dir, normalizeGlob(r.From))
		}
		if match && r.LayerFrom != "" {
			match = containsLayer(fromLayers, r.LayerFrom)
		}
		if !match {
			continue
		}
		sev := r.Severity
		if sev == "" {
			sev = "warning"
		}
		allowed := toSet(r.AllowsEffects)
		forbidden := toSet(r.ForbidsEffects)
		for _, eff := range effs {
			if forbidden[eff] && !allowed[eff] {
				rid := r.ID
				if rid == "" {
					rid = "effect." + eff
				}
				trace := traces[id+"\x00"+eff]
				out = append(out, Violation{
					Violation: guard.Violation{
						CallerFile: s.File,
						CalleeFile: eff,
						Symbol:     s.Name + " (" + trace + ")",
						Line:       s.Line,
						RuleFrom:   dir,
						RuleTo:     eff,
					},
					RuleID:   rid,
					Severity: sev,
				})
			}
		}
	}
	return out
}

func propagateEffectsGo(edges []accel.EffectEdge, sinks map[string][]string) *accel.EffectOutput {
	rev := map[string][]string{}
	type sinkSeed struct{ eff, target string }
	direct := map[string][]sinkSeed{}

	for _, e := range edges {
		if e.Opaque || strings.HasPrefix(e.To, "?") {
			continue
		}
		rev[e.To] = append(rev[e.To], e.From)
		for eff, pats := range sinks {
			for _, pat := range pats {
				if matchesSinkPattern(e.To, pat) {
					direct[e.From] = append(direct[e.From], sinkSeed{eff: eff, target: e.To})
					break
				}
			}
		}
	}

	nodeEffs := map[string]map[string]bool{}
	traces := map[string]string{}
	for seedNode, seeds := range direct {
		for _, sd := range seeds {
			type qitem struct{ node, path string }
			q := []qitem{{seedNode, seedNode + " -> " + sd.target}}
			visited := map[string]bool{seedNode: true}
			if nodeEffs[seedNode] == nil {
				nodeEffs[seedNode] = map[string]bool{}
			}
			nodeEffs[seedNode][sd.eff] = true
			if _, ok := traces[seedNode+"\x00"+sd.eff]; !ok {
				traces[seedNode+"\x00"+sd.eff] = q[0].path
			}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				for _, caller := range rev[cur.node] {
					if visited[caller] {
						continue
					}
					visited[caller] = true
					nextPath := caller + " -> " + cur.path
					if nodeEffs[caller] == nil {
						nodeEffs[caller] = map[string]bool{}
					}
					nodeEffs[caller][sd.eff] = true
					if _, ok := traces[caller+"\x00"+sd.eff]; !ok {
						traces[caller+"\x00"+sd.eff] = nextPath
					}
					q = append(q, qitem{caller, nextPath})
				}
			}
		}
	}

	effects := make(map[string][]string, len(nodeEffs))
	for k, set := range nodeEffs {
		list := make([]string, 0, len(set))
		for eff := range set {
			list = append(list, eff)
		}
		sort.Strings(list)
		effects[k] = list
	}
	return &accel.EffectOutput{Effects: effects, Traces: traces}
}

func matchesSinkPattern(target, pat string) bool {
	if target == pat {
		return true
	}
	if prefix, ok := strings.CutSuffix(pat, "*"); ok {
		return strings.HasPrefix(target, prefix)
	}
	return strings.HasSuffix(target, "."+pat)
}

func toSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, it := range items {
		out[it] = true
	}
	return out
}

func matchDir(dir, pat string) bool {
	if pat == "" || dir == pat {
		return pat != ""
	}
	return strings.HasPrefix(dir, strings.TrimSuffix(pat, "/")+"/")
}
