package indexdb

import (
	"testing"
)

func TestQuantizeAndSearchSymbolVectors(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.Exec(`
INSERT INTO symbols(rowid, kind, name, file, line) VALUES
	(1, 'func', 'HandleAuth', 'auth.go', 10),
	(2, 'func', 'RenderHTML', 'ui.go', 20)`); err != nil {
		t.Fatalf("insert symbols: %v", err)
	}

	err := SaveSymbolVectors(db, "nomic-embed-text", []SymbolVectorEntry{
		{SymbolRowID: 1, FileHash: "h1", Vec: []float32{0.9, 0.1, 0.0}},
		{SymbolRowID: 2, FileHash: "h2", Vec: []float32{0.0, 0.1, 0.9}},
	})
	if err != nil {
		t.Fatalf("SaveSymbolVectors: %v", err)
	}

	got, err := SearchSymbolVectors(db, "nomic-embed-text", []float32{1.0, 0.0, 0.0}, 2)
	if err != nil {
		t.Fatalf("SearchSymbolVectors: %v", err)
	}
	if len(got) == 0 || got[0].Name != "HandleAuth" {
		t.Fatalf("expected HandleAuth first, got %+v", got)
	}
	if got[0].Score < 0.95 {
		t.Fatalf("expected high cosine score for HandleAuth, got %f", got[0].Score)
	}
}
