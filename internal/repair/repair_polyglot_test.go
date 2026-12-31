package repair

import "testing"

func TestParseDiagnostics_PolyglotAndLSP(t *testing.T) {
	raw := `cmd/main.go:12:3: imported and not used: "fmt"
src/App.java:42:7: [jdtls/error] cannot find symbol
app/worker.py:8:1: [pyright/warning] unused variable x
web/index.ts:15:4: [vtsls/error] Property 'foo' does not exist
`
	diags := ParseDiagnostics(raw)
	if len(diags) != 4 {
		t.Fatalf("expected 4 diagnostics, got %+v", diags)
	}
	if diags[0].Kind != "unused_import" || diags[0].File != "cmd/main.go" {
		t.Fatalf("unexpected go diagnostic: %+v", diags[0])
	}
	if diags[1].Kind != "lsp_error" || diags[1].File != "src/App.java" || diags[1].Message != "cannot find symbol" {
		t.Fatalf("unexpected java diagnostic: %+v", diags[1])
	}
	if diags[2].Kind != "lsp_warning" || diags[2].File != "app/worker.py" {
		t.Fatalf("unexpected python diagnostic: %+v", diags[2])
	}
	if diags[3].Kind != "lsp_error" || diags[3].File != "web/index.ts" {
		t.Fatalf("unexpected ts diagnostic: %+v", diags[3])
	}
}
