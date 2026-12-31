package lspbridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
)

func readLSPMessage(r *bufio.Reader) ([]byte, error) {
	var length int
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "content-length") {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				length = n
			}
		}
	}
	if length <= 0 {
		return nil, errors.New("missing or invalid Content-Length header")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func parseHover(contents any) *HoverInfo {
	info := &HoverInfo{}
	switch v := contents.(type) {
	case string:
		info.Raw = v
		info.Doc = v
	case map[string]any:
		if val, ok := v["value"].(string); ok {
			info.Raw = val
			info.Doc = val
		}
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			} else if m, ok := item.(map[string]any); ok {
				if val, ok := m["value"].(string); ok {
					parts = append(parts, val)
				}
			}
		}
		info.Raw = strings.Join(parts, "\n\n")
		info.Doc = info.Raw
	}

	// Extract code snippet if present
	if strings.HasPrefix(info.Raw, "```") {
		lines := strings.Split(info.Raw, "\n")
		if len(lines) > 2 {
			end := -1
			for i := 1; i < len(lines); i++ {
				if strings.HasPrefix(lines[i], "```") {
					end = i
					break
				}
			}
			if end > 0 {
				info.Signature = strings.Join(lines[1:end], "\n")
				info.Doc = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
			}
		}
	}
	return info
}

var symbolKindNames = map[int]string{
	1:  "file",
	2:  "module",
	3:  "namespace",
	4:  "package",
	5:  "class",
	6:  "method",
	7:  "property",
	8:  "field",
	9:  "constructor",
	10: "enum",
	11: "interface",
	12: "function",
	13: "variable",
	14: "constant",
	15: "string",
	16: "number",
	17: "boolean",
	18: "array",
	19: "object",
	20: "key",
	21: "null",
	22: "enum-member",
	23: "struct",
	24: "event",
	25: "operator",
	26: "type-parameter",
}

func parseDocumentSymbols(raw json.RawMessage) ([]SymbolInfo, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}

	type rawDocSymbol struct {
		Name           string          `json:"name"`
		Detail         string          `json:"detail,omitempty"`
		Kind           int             `json:"kind"`
		Range          Range           `json:"range"`
		SelectionRange Range           `json:"selectionRange"`
		Children       []*rawDocSymbol `json:"children,omitempty"`
	}

	var rawList []*rawDocSymbol
	if err := json.Unmarshal(raw, &rawList); err == nil {
		var convert func(s *rawDocSymbol) SymbolInfo
		convert = func(s *rawDocSymbol) SymbolInfo {
			kindName := symbolKindNames[s.Kind]
			if kindName == "" {
				kindName = "symbol"
			}
			var children []SymbolInfo
			for _, c := range s.Children {
				if c != nil {
					children = append(children, convert(c))
				}
			}
			return SymbolInfo{
				Name:           s.Name,
				Kind:           kindName,
				KindCode:       s.Kind,
				Detail:         s.Detail,
				Range:          s.Range,
				SelectionRange: s.SelectionRange,
				Children:       children,
			}
		}
		var out []SymbolInfo
		for _, s := range rawList {
			if s != nil {
				out = append(out, convert(s))
			}
		}
		return out, nil
	}
	return nil, nil
}
