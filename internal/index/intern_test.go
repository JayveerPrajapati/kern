package index

import (
	"testing"
	"unsafe"
)

func TestInternStringsSharesBackingStorage(t *testing.T) {
	f1 := string([]byte("internal/app/server.go"))
	f2 := string([]byte("internal/app/server.go"))
	if unsafe.StringData(f1) == unsafe.StringData(f2) {
		t.Fatal("precondition failed: test strings already alias")
	}

	ix := &Index{
		Symbols: []Symbol{
			{Name: "A", Kind: string([]byte("func")), Lang: string([]byte("go")), File: f1},
			{Name: "B", Kind: string([]byte("func")), Lang: string([]byte("go")), File: f2},
		},
	}
	ix.initMaps()

	if unsafe.StringData(ix.Symbols[0].File) != unsafe.StringData(ix.Symbols[1].File) {
		t.Fatal("expected interned File strings to share backing storage")
	}
	if unsafe.StringData(ix.Symbols[0].Kind) != unsafe.StringData(ix.Symbols[1].Kind) {
		t.Fatal("expected interned Kind strings to share backing storage")
	}
	if unsafe.StringData(ix.Symbols[0].Lang) != unsafe.StringData(ix.Symbols[1].Lang) {
		t.Fatal("expected interned Lang strings to share backing storage")
	}
}
