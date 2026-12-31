package index

import (
	"database/sql"
	"os"
	"runtime/debug"
	"sync"

	"github.com/JayveerPrajapati/kern/internal/indexdb"
)

// SlimSymbolThreshold is the default symbol count above which redundant
// reverse-lookup maps are released from RAM when index.sqlite is present.
const SlimSymbolThreshold = 15000

// IsSlimEnabled reports whether slim-memory mode is active for symCount symbols.
func IsSlimEnabled(symCount int) bool {
	switch os.Getenv("KERN_INDEX_SLIM") {
	case "1":
		return true
	case "0":
		return false
	default:
		return symCount >= SlimSymbolThreshold
	}
}

// CompactMemory releases redundant reverse-lookup maps from Go heap RAM when
// slim mode is active and a persisted index.sqlite exists on disk.
func (ix *Index) CompactMemory() bool {
	if ix == nil || ix.Slim || !IsSlimEnabled(len(ix.Symbols)) {
		return false
	}
	dbPath := SQLitePath(ix.Root)
	if _, err := os.Stat(dbPath); err != nil {
		return false
	}
	ix.Callers = nil
	ix.AliasCallers = nil
	ix.InheritedBy = nil
	ix.Slim = true
	debug.FreeOSMemory()
	return true
}

// slimConn caches one read-only SQLite handle per Index. Opening a fresh
// database/sql pool on every reverse lookup (slim mode serves many lookups
// per query) was pure overhead; the cached handle is dropped and reopened if
// the store path changes or the handle was closed.
type slimConn struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
}

var slimConnInit sync.Mutex

func (ix *Index) slimConnRef() *slimConn {
	slimConnInit.Lock()
	defer slimConnInit.Unlock()
	if ix.slimConn == nil {
		ix.slimConn = &slimConn{}
	}
	return ix.slimConn
}

// Close releases the cached read-only SQLite handle used by slim-mode
// lookups. It is safe to call multiple times; a later lookup reopens on
// demand.
func (ix *Index) Close() error {
	if ix == nil || ix.slimConn == nil {
		return nil
	}
	sc := ix.slimConn
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.db == nil {
		return nil
	}
	err := sc.db.Close()
	sc.db = nil
	sc.path = ""
	return err
}

// slimLookup runs a single-column reverse-lookup query using the cached
// read-only connection, reopening once if the cached handle was closed or the
// store file changed.
func (ix *Index) slimLookup(query, key string) []string {
	if ix == nil {
		return nil
	}
	dbPath := SQLitePath(ix.Root)
	sc := ix.slimConnRef()
	sc.mu.Lock()
	defer sc.mu.Unlock()

	out, err := func() ([]string, error) {
		if sc.db == nil || sc.path != dbPath {
			if sc.db != nil {
				_ = sc.db.Close()
				sc.db = nil
				sc.path = ""
			}
			db, err := indexdb.OpenReadOnlyPreferred(dbPath, 4096, false)
			if err != nil {
				return nil, err
			}
			sc.db, sc.path = db, dbPath
		}
		return queryStrings(sc.db, query, key)
	}()
	if err == nil {
		return out
	}
	if sc.db != nil {
		_ = sc.db.Close()
		sc.db = nil
		sc.path = ""
	}
	db, oerr := indexdb.OpenReadOnlyPreferred(dbPath, 4096, false)
	if oerr != nil {
		return nil
	}
	sc.db, sc.path = db, dbPath
	out, err = queryStrings(db, query, key)
	if err != nil {
		return nil
	}
	return out
}

func queryStrings(db *sql.DB, query, key string) ([]string, error) {
	rows, err := db.Query(query, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil && v != "" {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LookupCallers returns callers of target, querying index.sqlite when Slim is active.
func (ix *Index) LookupCallers(target string) []string {
	if ix == nil {
		return nil
	}
	if !ix.Slim && ix.Callers != nil {
		return ix.Callers[target]
	}
	return ix.slimLookup("SELECT DISTINCT caller FROM calls WHERE callee = ?1", target)
}

// LookupInheritedBy returns subtypes of base, querying index.sqlite when Slim is active.
func (ix *Index) LookupInheritedBy(base string) []string {
	if ix == nil {
		return nil
	}
	if !ix.Slim && ix.InheritedBy != nil {
		return ix.InheritedBy[base]
	}
	return ix.slimLookup("SELECT DISTINCT subtype FROM inherits WHERE base = ?1", base)
}
