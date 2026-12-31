package lspbridge

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

func pathToURI(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	slash := filepath.ToSlash(abs)
	if runtime.GOOS == "windows" && len(slash) >= 2 && slash[1] == ':' {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

func uriToPath(uriStr string) string {
	u, err := url.Parse(uriStr)
	if err != nil || u.Scheme != "file" {
		return uriStr
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
		p = filepath.FromSlash(p)
	}
	return p
}

func relLocationPath(p, root string) string {
	if rel, err := filepath.Rel(root, p); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(root, "/") {
		trimmed := filepath.FromSlash(strings.TrimPrefix(root, "/"))
		if rel, err := filepath.Rel(trimmed, p); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

func parseLocations(raw json.RawMessage, root string) ([]Location, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}

	// Could be Location, []Location, or LocationLink[]
	var single struct {
		URI   string `json:"uri"`
		Range Range  `json:"range"`
	}
	if err := json.Unmarshal(raw, &single); err == nil && single.URI != "" {
		p := uriToPath(single.URI)
		rel := relLocationPath(p, root)
		return []Location{{
			URI:   single.URI,
			File:  rel,
			Line:  single.Range.Start.Line + 1,
			Col:   single.Range.Start.Character + 1,
			Range: single.Range,
		}}, nil
	}

	var multi []struct {
		URI            string `json:"uri"`
		Range          Range  `json:"range"`
		TargetURI      string `json:"targetUri"`
		TargetRange    Range  `json:"targetRange"`
		TargetSelRange Range  `json:"targetSelectionRange"`
	}
	if err := json.Unmarshal(raw, &multi); err == nil {
		var out []Location
		for _, m := range multi {
			uri := m.URI
			rng := m.Range
			if uri == "" && m.TargetURI != "" {
				uri = m.TargetURI
				rng = m.TargetSelRange
			}
			p := uriToPath(uri)
			rel := relLocationPath(p, root)
			out = append(out, Location{
				URI:   uri,
				File:  rel,
				Line:  rng.Start.Line + 1,
				Col:   rng.Start.Character + 1,
				Range: rng,
			})
		}
		return out, nil
	}

	return nil, nil
}
