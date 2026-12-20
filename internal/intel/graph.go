// The canonical knowledge graph: promotes the persisted v1 index into a
// domain.Graph, adding provenance and version metadata, and exposes the
// unified query APIs (who calls X, what X depends on, what depends on X, and
// the affected APIs/services/events/tests). Graph wraps domain.Graph so the
// query methods hang off the canonical type while keeping full field access.
package intel

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/JayveerPrajapati/kern/internal/domain"
	"github.com/JayveerPrajapati/kern/internal/index"
)

// Graph is the canonical knowledge graph. It embeds domain.Graph so all fields
// are promoted, while the query methods in queries.go extend the domain type.
// entries tracks the symbol node IDs that are framework entry points; this
// status lives here rather than on domain.Symbol, which deliberately has no
// Entry field.
type Graph struct {
	domain.Graph
	entries map[string]bool
	// precisionByLang records the edge-precision tier per language, carried
	// over from the index's PrecisionByLang so strict queries (--precision
	// strict) can skip call edges whose caller language is not fully resolved.
	precisionByLang map[string]string

	// Read-only-after-construction caches. The graph is built once (see
	// FromIndex / NewWithGraph) and treated as immutable afterwards, so these
	// are lazily initialized on first query and reused for the graph's whole
	// lifetime. byID maps node ID -> node; nameIndex maps a simple symbol name
	// -> the node IDs that share it (for O(1) name resolution). indexOnce
	// guards their one-time construction.
	byID       map[string]domain.Node
	nameIndex  map[string][]string
	labelIndex map[string][]string
	indexOnce  sync.Once

	// nodePkg maps symbol node ID -> its package path, and pkgImports maps
	// package path -> the import paths it declares (from the graph's
	// "imports" edges). Together they let resolveImportQualified link a
	// qualified callee reference ("index.Load") — whose simple name alone is
	// ambiguous — to the unique same-named symbol in the imported package,
	// restoring cross-package edges the plain resolver drops. Built lazily
	// alongside byID/nameIndex.
	nodePkg    map[string]string
	pkgImports map[string][]string
	// adjLooseOut/adjLooseIn and adjStrictOut/adjStrictIn cache the two
	// "calls" adjacency variants (loose and strict precision), each built
	// once per graph and guarded by its own sync.Once. Rebuilding them per
	// query was the dominant cost of the hottest read tools (kern_impact,
	// kern_why, blast radius): every call re-walked all edges with map
	// allocations and per-node sorts before traversal even started. The
	// graph is read-only after construction, so the caches never go stale.
	adjLooseOut, adjLooseIn map[string][]string
	// callerAttr caches the target-independent caller attribution of every
	// "calls" edge for DirectDependsOnNames: per edge, the resolved caller
	// node ID when unambiguous, else the callee-anchored attribution, with
	// the raw endpoints kept for the target-dependent fallbacks. One build
	// per graph (guarded by callerOnce); the per-root loop of a hub-type
	// impact report otherwise re-resolves every edge per root — for a
	// heavily-used type that is dozens of roots x ~51k edges of name
	// resolution, measured as the dominant cost of `kern impact` in the
	// 2026-10-27 audit. The graph is read-only after construction, so the
	// cache never goes stale.
	callerAttr []edgeCallerAttr
	callerOnce sync.Once
	// callerEdges / calleeEdges index "calls" edges by the node IDs each
	// endpoint can name, so DirectDependsOnNames / DirectCallersNames touch
	// only incident edges instead of rescanning every edge per root. A hub
	// type expands to dozens–hundreds of roots (Server: 189), so the
	// per-root full scan was the dominant cost of `kern impact` (2026-10-28
	// backlog item 1). callerEdges holds indices into callerAttr and is built
	// in the same callerOnce pass; calleeEdges holds indices into Edges and is
	// built once on first callee query. The graph is read-only after
	// construction, so neither index goes stale.
	callerEdges               map[string][]int
	calleeEdges               map[string][]int
	calleeOnce                sync.Once
	adjLooseOnce              sync.Once
	adjStrictOut, adjStrictIn map[string][]string
	adjStrictOnce             sync.Once

	// testsByPkg maps a package directory (filepath.Dir of a symbol's file)
	// to the node IDs of the test symbols defined there. It backs the scoped
	// WhatTestsCover query so same-package test attribution never re-scans
	// the node set per call. Built lazily once per graph and guarded by
	// testsOnce; the graph is read-only after construction (FromIndex /
	// NewWithGraph), so the cache never goes stale — it is invalidated
	// exactly like the rest of the graph caches, i.e. when the index is
	// rebuilt and a fresh Graph is constructed.
	testsByPkg map[string][]string
	testsOnce  sync.Once
	// testTokens caches each test node's name-token set (camelCase/separator
	// split, lowercased). A hub-type impact re-runs the name-match tier for
	// every expanded root, and tokenizing every covered test per root was
	// ~80 ms of the report (2026-10-28 profile). The cache is lazy per node
	// and per graph, so a leaf query only tokenizes the tests it inspects.
	testTokens sync.Map

	// foreignBases is the set of import path bases ("http", "fmt") that are
	// not project package directory bases. A callee key whose FIRST qualifier
	// is one of these ("http.DefaultClient.Do") is a stdlib/vendor call and
	// must never attribute its callers to a project symbol — even when the
	// bare name is unique, the unique-simple-name resolution would otherwise
	// pool every same-named external method call onto the one project
	// definition. Mirrors the index's foreignImportBases contract
	// (TestForeignCalleeNeverAliasesLocalSymbol). Built lazily alongside the
	// other caches; the graph is read-only after construction.
	foreignBases map[string]bool

	// closureMemo caches full transitive closures keyed by (start node ID,
	// traversal direction, precision mode). kern impact runs the same reverse
	// closure up to three times (WhatAPIsAffected, WhatServicesAffected,
	// ProductionCriticality) and the forward closure twice (the
	// WhatDoesXDependOn variants); without the memo each query re-walked the
	// reachable subgraph. The graph is read-only after construction, so the
	// memo never goes stale. closureMu guards the map (a sync.Once cannot key
	// per symbol). The cached slices are shared — callers must treat them as
	// read-only.
	closureMemo map[closureKey][]string
	closureMu   sync.Mutex
	// closureOrder is FIFO eviction metadata for closureMemo. The memo is
	// useful, but a hub-heavy workload can otherwise retain one large slice
	// per start node forever. closureMemoIDs is the approximate number of
	// cached node IDs and is the memory budget enforced by closure.
	closureOrder   []closureKey
	closureHead    int
	closureMemoIDs int
}

// closureMemoBudget bounds the approximate number of node IDs retained by the
// transitive-closure cache. A full closure on a large repository can contain
// thousands of IDs, so the budget is expressed in cached IDs rather than map
// entries.
var closureMemoBudget = 250_000

// FromIndex builds a canonical domain.Graph from a v1 index.Index: every symbol
// becomes a "symbol" node, call/caller edges "calls", inheritance edges
// "inherits" (with the tag prefix parsed off), imports "imports"; each package
// becomes a "module" node and each distinct source file a "file" node linked by
// "contains"/"defines" edges. The result is deterministic.
func FromIndex(ix *index.Index) Graph {
	g := domain.Graph{
		Project: domain.Project{Root: ix.Root},
	}
	// Preallocate: the node/edge slices are large structs, and append-doubling
	// them costs measurable memmove+GC time on every cold CLI invocation (the
	// 2026-11-18 read-path profile: allocation, not traversal, dominated
	// FromIndex). Capacities are upper bounds; reference nodes and inheritance
	// edges add a small tail on top.
	callEdges := 0
	for _, edges := range ix.Calls {
		callEdges += len(edges)
	}
	g.Nodes = make([]domain.Node, 0, len(ix.Symbols)+len(ix.Pkgs)+64)
	g.Edges = make([]domain.Edge, 0, 2*len(ix.Symbols)+callEdges+64)
	entries := map[string]bool{}
	seenDeclarations := map[string]bool{}

	// Scope symbol node IDs by package so same-named symbols in different
	// packages don't collide (e.g. two "func Save" in different packages used to
	// both become node "Save"). graphPackagePathByFile maps each file to its package
	// path, falling back to the file's directory; the root package (".") keeps
	// bare node IDs.
	pkgByFile := graphPackagePathByFile(ix)
	nodeLabel := func(s index.Symbol) string {
		p := pkgByFile[s.File]
		if p == "" {
			p = filepath.ToSlash(filepath.Dir(s.File))
		}
		if p == "" || p == "." {
			return s.FullName()
		}
		return p + "." + s.FullName()
	}

	// Capture framework entry-point metadata (handler, route, etc.).
	for _, s := range ix.Symbols {
		id := s.DeclarationID()
		if seenDeclarations[id] {
			continue
		}
		seenDeclarations[id] = true
		ds := domain.FromIndexSymbol(s)
		g.Nodes = append(g.Nodes, domain.Node{
			ID:         id,
			Kind:       "symbol",
			Label:      nodeLabel(s),
			Symbol:     &ds,
			Package:    pkgByFile[s.File],
			Resolution: "resolved",
		})
		if s.Entry || s.Route != "" || s.Framework != "" {
			entries[id] = true
		}
	}

	// Emit distinct file nodes (in symbol iteration order) plus their
	// contains/defines edges.
	seenFiles := map[string]bool{}
	seenDefinitions := map[string]bool{}
	for _, s := range ix.Symbols {
		if seenDefinitions[s.DeclarationID()] {
			continue
		}
		seenDefinitions[s.DeclarationID()] = true
		fp := s.File
		if fp == "" {
			continue
		}
		if !seenFiles[fp] {
			seenFiles[fp] = true
			g.Nodes = append(g.Nodes, domain.Node{
				ID:    "file:" + fp,
				Kind:  "file",
				Label: fp,
				File:  &domain.File{Path: fp},
			})
		}
		g.Edges = append(g.Edges, domain.Edge{From: "file:" + fp, To: s.DeclarationID(), Kind: "contains"})
		g.Edges = append(g.Edges, domain.Edge{From: s.DeclarationID(), To: "file:" + fp, Kind: "defines"})
	}

	for path, pkg := range ix.Pkgs {
		lang := pkg.Lang
		g.Nodes = append(g.Nodes, domain.Node{
			ID:    path,
			Kind:  "module",
			Label: path,
			File:  &domain.File{Path: path, Language: lang},
		})
	}

	bindings := ix.CallBindings()
	usedReferences := map[string]bool{}
	for _, edge := range bindings.Edges {
		if edge.SourceFile != "" || edge.Synth != "" {
			usedReferences[edge.From], usedReferences[edge.To] = true, true
		}
	}
	for _, node := range bindings.Nodes {
		if node.Resolution != "resolved" && usedReferences[node.ID] {
			g.Nodes = append(g.Nodes, domain.Node{ID: node.ID, Kind: "reference", Label: node.Name, Resolution: node.Resolution, Candidates: node.Candidates})
		}
	}
	// F-C1 (2026-11-22 dogfood campaign): unsourced name-level edges
	// (Python/JS calls extracted from default-arg expressions such as
	// FastAPI Depends(get_db)) emit with their catalog-bound endpoints
	// when the binding resolved to a declaration — the catalog binds them
	// via per-file imports, and emitting them raw (bare From/To names)
	// made buildAdjacencyOpt pool them under opaque "?name" buckets, so
	// WhatDependsOnPrecise — the kern impact dependents walk — answered
	// "0 dependents, low risk" for a symbol every route depends on while
	// kern graph/explore listed all callers. Endpoints the catalog could
	// NOT bind keep the raw reference NAME (the pre-unification raw-loop
	// behavior): consumers like context.crossesBoundary resolve raw names
	// by label/name and must keep working on indexes that carry no import
	// information (synthetic fixtures), and ambiguous names keep pooling
	// opaquely via markAmbiguous exactly as before.
	bindingNodes := make(map[string]index.GraphNode, len(bindings.Nodes))
	for _, node := range bindings.Nodes {
		bindingNodes[node.ID] = node
	}
	resolveEndpoint := func(id string) string {
		node, ok := bindingNodes[id]
		if !ok {
			return id
		}
		if node.Resolution == "resolved" {
			return id
		}
		return node.Name
	}
	for _, edge := range bindings.Edges {
		from, to := edge.From, edge.To
		reference, resolution := edge.Reference, edge.Resolution
		if edge.SourceFile == "" && edge.Synth == "" {
			resolvedFrom := resolveEndpoint(from)
			// Only BARE-name references take the bound endpoint: a dotted
			// reference ("Server.dispatch", "index.Load") is pooled by the
			// index under a shared key, and downstream consumers
			// (calleeCandidates, resolveImportQualified) deliberately
			// resolve pooled raw names against EVERY same-named definition
			// — the impact↔explore parity contract (F5). Binding such a
			// ref to one definition via same-package-dir heuristics would
			// make impact more precise than explore.
			resolvedTo := edge.Reference
			if !strings.Contains(edge.Reference, ".") {
				resolvedTo = resolveEndpoint(to)
			}
			if resolvedFrom != from || resolvedTo != to {
				// An endpoint fell back to its raw name WITHOUT
				// Resolution/Reference fields: buildAdjacencyOpt's raw-link
				// fast path applies only to edges carrying explicit binding
				// resolution, and a name carrying "unresolved" there would
				// bypass the canonical resolver and land the edge under the
				// raw string key — breaking every name-based consumer
				// (context engine).
				reference, resolution = "", ""
			}
			from, to = resolvedFrom, resolvedTo
		}
		g.Edges = append(g.Edges, domain.Edge{From: from, To: to, Kind: "calls", File: edge.SourceFile,
			Reference: reference, Resolution: resolution, Confidence: edge.ConfidenceLabel, Synth: edge.Synth})
	}

	// Inheritance edges: subtype -> base, tagged kind parsed from the prefix.
	inheritEdges, inheritNodes := ix.InheritBindings()
	inheritUsed := map[string]bool{}
	for _, edge := range inheritEdges {
		inheritUsed[edge.From], inheritUsed[edge.To] = true, true
		g.Edges = append(g.Edges, domain.Edge{From: edge.From, To: edge.To, Kind: edge.Kind,
			Reference: edge.Reference, Resolution: edge.Resolution})
	}
	for _, node := range inheritNodes {
		if node.Resolution != "resolved" && inheritUsed[node.ID] && !seenDeclarations[node.ID] && !usedReferences[node.ID] {
			usedReferences[node.ID] = true
			g.Nodes = append(g.Nodes, domain.Node{ID: node.ID, Kind: "reference", Label: node.Name, Resolution: node.Resolution, Candidates: node.Candidates})
		}
	}

	// Import edges: package -> imported package.
	for path, pkg := range ix.Pkgs {
		for _, imp := range pkg.Imports {
			g.Edges = append(g.Edges, domain.Edge{From: path, To: imp.Path, Kind: "imports"})
		}
	}

	// The v1 index is pure AST extraction, so confidence is 1.0.
	g.Provenance = &domain.Provenance{
		Source:      "ast",
		ExtractedAt: ix.UpdatedAt,
		Extractor:   "index",
		Confidence:  1.0,
	}

	g.Version = &domain.VersionMetadata{
		SchemaVersion: index.GraphSchemaVersion,
		BuiltAt:       ix.UpdatedAt,
		SymbolCount:   len(seenDeclarations),
		EdgeCount:     len(g.Edges),
		GraphHash:     graphHash(g),
	}
	sort.Slice(g.Nodes, func(first, second int) bool { return g.Nodes[first].ID < g.Nodes[second].ID })
	sort.Slice(g.Edges, func(first, second int) bool {
		left, right := g.Edges[first], g.Edges[second]
		// Field-wise comparison, equivalent to the previous
		// From+"\x00"+Kind+"\x00"+To+"\x00"+File concat (no field contains
		// \x00, and a shorter field sorts first exactly as the separator
		// byte did), but without allocating four strings per comparison —
		// the concat comparator was a measured hotspot of cold CLI reads.
		if c := strings.Compare(left.From, right.From); c != 0 {
			return c < 0
		}
		if c := strings.Compare(left.Kind, right.Kind); c != 0 {
			return c < 0
		}
		if c := strings.Compare(left.To, right.To); c != 0 {
			return c < 0
		}
		return left.File < right.File
	})

	return Graph{Graph: g, entries: entries, precisionByLang: ix.PrecisionByLang}
}

// graphPackagePathByFile maps each file in the index's package table to its package
// path. Files not listed in any package (e.g. when the table is sparse) are
// absent and resolved to their directory by the caller.
func graphPackagePathByFile(ix *index.Index) map[string]string {
	m := make(map[string]string, len(ix.Pkgs))
	for path, pkg := range ix.Pkgs {
		if pkg == nil {
			continue
		}
		for _, f := range pkg.Files {
			m[f] = path
		}
	}
	return m
}

// inheritKind returns the edge kind encoded in an inheritance-tagged base name
// like "extends:Animal". Defaults to "inherits" when no tag is present.
func inheritKind(tagged string) string {
	if i := strings.IndexByte(tagged, ':'); i >= 0 {
		return tagged[:i]
	}
	return "inherits"
}

// inheritBase returns the bare base name from a tagged value like
// "extends:Animal".
func inheritBase(tagged string) string {
	if i := strings.IndexByte(tagged, ':'); i >= 0 {
		return tagged[i+1:]
	}
	return tagged
}

// graphHash computes a stable SHA-256 over the sorted node IDs and sorted edge
// keys of the graph. Deterministic: equal graphs always hash equal.
func graphHash(g domain.Graph) string {
	ids := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		ids = append(ids, n.ID)
	}
	sort.Strings(ids)

	keys := make([]string, 0, len(g.Edges))
	for _, e := range g.Edges {
		keys = append(keys, e.From+"\x00"+e.Kind+"\x00"+e.To)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, id := range ids {
		b.WriteString(id)
		b.WriteByte('\n')
	}
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
