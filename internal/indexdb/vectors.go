package indexdb

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
)

// SymbolVectorEntry represents one symbol's cached embedding in SQLite.
type SymbolVectorEntry struct {
	SymbolRowID int64
	FileHash    string
	Vec         []float32
}

// ScoredVector is a quantized similarity search result from symbol_embeddings.
type ScoredVector struct {
	SymbolRowID int64
	Name        string
	File        string
	Line        int
	Score       float64
}

// QuantizeInt8 symmetrically quantizes a float32 embedding into int8 bytes plus
// its scale factor (maxAbs / 127), cutting storage 4x while preserving cosine order.
func QuantizeInt8(vec []float32) ([]byte, float64) {
	if len(vec) == 0 {
		return nil, 1
	}
	var maxAbs float64
	for _, v := range vec {
		if a := math.Abs(float64(v)); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs == 0 {
		return make([]byte, len(vec)), 1
	}
	scale := maxAbs / 127.0
	inv := 1.0 / scale
	out := make([]byte, len(vec))
	for i, v := range vec {
		q := math.Round(float64(v) * inv)
		if q > 127 {
			q = 127
		} else if q < -127 {
			q = -127
		}
		out[i] = byte(int8(q))
	}
	return out, scale
}

// CosineInt8 computes the cosine similarity between an int8-quantized vector
// and a float32 query vector.
func CosineInt8(q []byte, scale float64, query []float32) float64 {
	if len(q) == 0 || len(q) != len(query) || scale == 0 {
		return 0
	}
	var dot, normQ, normB float64
	for i, b := range q {
		qv := float64(int8(b)) * scale
		bv := float64(query[i])
		dot += qv * bv
		normQ += qv * qv
		normB += bv * bv
	}
	if normQ == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normQ) * math.Sqrt(normB))
}

// SaveSymbolVectors upserts int8-quantized symbol embeddings into symbol_embeddings.
func SaveSymbolVectors(db *sql.DB, model string, entries []SymbolVectorEntry) error {
	if db == nil {
		return fmt.Errorf("indexdb: nil db")
	}
	if len(entries) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
INSERT INTO symbol_embeddings(symbol_rowid, model, scale, vec, file_hash)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(symbol_rowid) DO UPDATE SET
	model = excluded.model,
	scale = excluded.scale,
	vec = excluded.vec,
	file_hash = excluded.file_hash`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, e := range entries {
		q, scale := QuantizeInt8(e.Vec)
		if _, err := stmt.Exec(e.SymbolRowID, model, scale, q, e.FileHash); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SearchSymbolVectors scans quantized embeddings for model and returns the topK
// highest-cosine matches joined with symbols.
func SearchSymbolVectors(db *sql.DB, model string, query []float32, topK int) ([]ScoredVector, error) {
	if db == nil || len(query) == 0 || topK <= 0 {
		return nil, nil
	}
	// Optional Rust sidecar fast path: delegate the int8 cosine scan when the
	// binary is installed. Any error (missing file, schema drift, timeout)
	// falls through to the pure-Go scan below.
	if accel.Enabled() {
		if path := sqliteMainPath(db); path != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			matches, aerr := accel.VecSearch(ctx, path, model, query, topK)
			cancel()
			if aerr == nil {
				out := make([]ScoredVector, 0, len(matches))
				for _, m := range matches {
					out = append(out, ScoredVector{
						SymbolRowID: m.SymbolRowID,
						Name:        m.Name,
						File:        m.File,
						Line:        m.Line,
						Score:       m.Score,
					})
				}
				return out, nil
			}
		}
	}
	rows, err := db.Query(`
SELECT e.symbol_rowid, s.name, s.file, s.line, e.scale, e.vec
FROM symbol_embeddings e
JOIN symbols s ON s.rowid = e.symbol_rowid
WHERE e.model = ?`, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scored []ScoredVector
	for rows.Next() {
		var sv ScoredVector
		var scale float64
		var vec []byte
		if err := rows.Scan(&sv.SymbolRowID, &sv.Name, &sv.File, &sv.Line, &scale, &vec); err != nil {
			return nil, err
		}
		sv.Score = CosineInt8(vec, scale, query)
		if sv.Score > 0 {
			scored = append(scored, sv)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		return scored[i].SymbolRowID < scored[j].SymbolRowID
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	return scored, nil
}

// sqliteMainPath resolves the on-disk path of db's main database, or "" for an
// in-memory / temporary database that a sidecar process cannot open.
func sqliteMainPath(db *sql.DB) string {
	rows, err := db.Query(`PRAGMA database_list`)
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			continue
		}
		if name == "main" && file != "" {
			return file
		}
	}
	return ""
}
