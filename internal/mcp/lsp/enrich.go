package lsp

import (
	"context"
	"time"

	"github.com/JayveerPrajapati/kern/internal/lspbridge"
)

// ResolveSymbolReferences lazily queries an available language server for
// compiler-verified references to a symbol at file:line:col. Returns nil when
// no matching language server is installed or the query times out.
func ResolveSymbolReferences(ctx context.Context, root, file string, line, col int) ([]lspbridge.Location, string) {
	if root == "" || file == "" || line <= 0 {
		return nil, ""
	}
	if col <= 0 {
		col = 1
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	res, err := lspbridge.Query(qctx, lspbridge.QueryRequest{
		Root:   root,
		File:   file,
		Line:   line,
		Column: col,
		Action: "references",
	})
	if err != nil || res == nil || res.Error != "" {
		return nil, ""
	}
	return res.Locations, res.LanguageServer
}
