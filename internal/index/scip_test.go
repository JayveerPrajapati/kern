package index

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func encodeWireBytes(fieldNum int, payload []byte) []byte {
	var buf []byte
	buf = binary.AppendUvarint(buf, uint64((fieldNum<<3)|2))
	buf = binary.AppendUvarint(buf, uint64(len(payload)))
	return append(buf, payload...)
}

func encodeWireVarint(fieldNum int, v uint64) []byte {
	var buf []byte
	buf = binary.AppendUvarint(buf, uint64((fieldNum<<3)|0))
	return binary.AppendUvarint(buf, v)
}

func TestImportSCIPJSONAndProtobuf(t *testing.T) {
	dir := t.TempDir()
	ix := &Index{
		Root: dir,
		Symbols: []Symbol{
			{Kind: "func", Name: "CallerFn", File: "a.go", Line: 5, End: 20},
		},
	}
	ix.initMaps()

	jsonPath := filepath.Join(dir, "index.scip.json")
	jsonData := `{
		"documents": [{
			"relative_path": "a.go",
			"occurrences": [
				{"range": [10, 2, 10, 12], "symbol": "scip-go gomod ex v1 pkg/TargetFn().", "symbol_roles": 0},
				{"range": [24, 0, 24, 8], "symbol": "scip-go gomod ex v1 pkg/NewSym().", "symbol_roles": 1}
			],
			"symbols": [{
				"symbol": "scip-go gomod ex v1 pkg/Impl#",
				"relationships": [{"symbol": "scip-go gomod ex v1 pkg/Base#", "is_implementation": true}]
			}]
		}]
	}`
	if err := os.WriteFile(jsonPath, []byte(jsonData), 0o644); err != nil {
		t.Fatal(err)
	}
	stats, err := ImportSCIP(ix, jsonPath)
	if err != nil {
		t.Fatalf("ImportSCIP json: %v", err)
	}
	if stats.Calls != 1 || stats.Symbols != 1 || stats.Inherits != 1 {
		t.Fatalf("unexpected JSON SCIP stats: %+v", stats)
	}

	// Binary protobuf .scip test.
	var occ []byte
	occ = append(occ, encodeWireVarint(1, 7)...) // range line 7 (1-based line 8 -> inside CallerFn)
	occ = append(occ, encodeWireBytes(2, []byte("scip-go gomod ex v1 pkg/ProtoCallee()."))...)
	var doc []byte
	doc = append(doc, encodeWireBytes(1, []byte("a.go"))...)
	doc = append(doc, encodeWireBytes(2, occ)...)
	pb := encodeWireBytes(2, doc)

	pbPath := filepath.Join(dir, "index.scip")
	if err := os.WriteFile(pbPath, pb, 0o644); err != nil {
		t.Fatal(err)
	}
	pbStats, err := ImportSCIP(ix, pbPath)
	if err != nil {
		t.Fatalf("ImportSCIP protobuf: %v", err)
	}
	if pbStats.Calls != 1 {
		t.Fatalf("expected 1 protobuf call edge, got %+v", pbStats)
	}
}
