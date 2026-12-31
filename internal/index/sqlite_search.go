package index

import (
	"os"
	"sort"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/indexdb"
)

// SearchSymbolsSQLite executes a fast direct symbol query against index.sqlite
// without hydrating the full Index into RAM. Returns ok=false if index.sqlite
// is missing or cannot be queried.
func SearchSymbolsSQLite(root, query string, limit int) (syms []Symbol, scores []int, matchedAll []bool, ok bool) {
	dbPath := SQLitePath(root)
	if _, err := os.Stat(dbPath); err != nil {
		return nil, nil, nil, false
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(terms) == 0 {
		return nil, nil, nil, false
	}
	db, err := indexdb.OpenReadOnlyPreferred(dbPath, 4096, false)
	if err != nil {
		return nil, nil, nil, false
	}
	defer db.Close()

	// Filter in SQL using the first term, then score all terms in Go.
	likePat := "%" + terms[0] + "%"
	rows, err := db.Query(
		`SELECT kind, name, receiver, file, line, "end", lang, confidence FROM symbols WHERE lower(name) LIKE ?1 OR lower(receiver) LIKE ?1 OR lower(file) LIKE ?1 LIMIT 500`,
		likePat,
	)
	if err != nil {
		return nil, nil, nil, false
	}
	defer rows.Close()

	type scored struct {
		sym   Symbol
		score int
		all   bool
	}
	var hits []scored
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.Kind, &s.Name, &s.Receiver, &s.File, &s.Line, &s.End, &s.Lang, &s.Confidence); err != nil {
			continue
		}
		nLow := strings.ToLower(s.Name)
		fLow := strings.ToLower(s.FullName())
		pLow := strings.ToLower(s.File)
		sc := 0
		allHit := true
		for _, t := range terms {
			switch {
			case nLow == t || fLow == t:
				sc += 100
			case strings.HasPrefix(nLow, t):
				sc += 60
			case strings.Contains(nLow, t) || strings.Contains(fLow, t):
				sc += 30
			case strings.Contains(pLow, t):
				sc += 10
			default:
				allHit = false
			}
		}
		if sc > 0 {
			hits = append(hits, scored{sym: s, score: sc, all: allHit})
		}
	}
	if len(hits) == 0 {
		return nil, nil, nil, false
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].all != hits[j].all {
			return hits[i].all
		}
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].sym.File != hits[j].sym.File {
			return hits[i].sym.File < hits[j].sym.File
		}
		return hits[i].sym.Line < hits[j].sym.Line
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	syms = make([]Symbol, len(hits))
	scores = make([]int, len(hits))
	matchedAll = make([]bool, len(hits))
	for i, h := range hits {
		syms[i] = h.sym
		scores[i] = h.score
		matchedAll[i] = h.all
	}
	return syms, scores, matchedAll, true
}
