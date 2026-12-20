package index

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SCIPStats summarizes symbols, call edges, and inheritance edges imported from a SCIP index.
type SCIPStats struct {
	Documents   int `json:"documents"`
	Symbols     int `json:"symbols"`
	Calls       int `json:"calls"`
	Inherits    int `json:"inherits"`
	Occurrences int `json:"occurrences"`
}

type scipIndexDoc struct {
	Documents []scipDocument `json:"documents"`
}

type scipDocument struct {
	RelativePath string           `json:"relative_path"`
	Occurrences  []scipOccurrence `json:"occurrences"`
	Symbols      []scipSymbolInfo `json:"symbols"`
}

type scipOccurrence struct {
	Range       []int  `json:"range"`
	Symbol      string `json:"symbol"`
	SymbolRoles int    `json:"symbol_roles"`
}

type scipSymbolInfo struct {
	Symbol        string             `json:"symbol"`
	Relationships []scipRelationship `json:"relationships"`
}

type scipRelationship struct {
	Symbol           string `json:"symbol"`
	IsImplementation bool   `json:"is_implementation"`
	IsReference      bool   `json:"is_reference"`
}

// ImportSCIP merges a SCIP index file (either binary .scip protobuf or JSON
// from `scip print --json`) into ix and rebuilds lookup maps.
func ImportSCIP(ix *Index, path string) (*SCIPStats, error) {
	if ix == nil {
		return nil, fmt.Errorf("scip: nil index")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("scip: read %s: %w", path, err)
	}
	var doc scipIndexDoc
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &doc); err != nil {
			return nil, fmt.Errorf("scip: decode json: %w", err)
		}
	} else {
		parsed, err := decodeSCIPProto(raw)
		if err != nil {
			return nil, fmt.Errorf("scip: decode protobuf: %w", err)
		}
		doc = parsed
	}

	stats := &SCIPStats{Documents: len(doc.Documents)}
	existingSym := make(map[string]bool, len(ix.Symbols))
	for _, s := range ix.Symbols {
		existingSym[s.File+"\x00"+s.Name] = true
	}
	if ix.Calls == nil {
		ix.Calls = map[string][]CallEdge{}
	}
	if ix.Inherits == nil {
		ix.Inherits = map[string][]string{}
	}
	existingCall := make(map[string]bool)
	for caller, edges := range ix.Calls {
		for _, c := range edges {
			existingCall[caller+"\x00"+c.Target] = true
		}
	}
	existingInh := make(map[string]bool)
	for sub, bases := range ix.Inherits {
		for _, b := range bases {
			existingInh[sub+"\x00"+b] = true
		}
	}

	for _, d := range doc.Documents {
		rel := filepath.ToSlash(d.RelativePath)
		for _, si := range d.Symbols {
			sub := scipShortName(si.Symbol)
			if sub == "" {
				continue
			}
			for _, relShip := range si.Relationships {
				base := scipShortName(relShip.Symbol)
				if base == "" {
					continue
				}
				if relShip.IsImplementation {
					tagged := "implements:" + base
					k := sub + "\x00" + tagged
					if !existingInh[k] {
						existingInh[k] = true
						ix.Inherits[sub] = append(ix.Inherits[sub], tagged)
						stats.Inherits++
					}
				}
			}
		}

		// Collect file symbols sorted by line so reference occurrences map to
		// their enclosing symbol.
		fileSyms := ix.SymbolsByFile[rel]
		if len(fileSyms) == 0 {
			for _, s := range ix.Symbols {
				if filepath.ToSlash(s.File) == rel {
					fileSyms = append(fileSyms, s)
				}
			}
		}
		for _, occ := range d.Occurrences {
			stats.Occurrences++
			name := scipShortName(occ.Symbol)
			if name == "" {
				continue
			}
			line := 1
			if len(occ.Range) > 0 && occ.Range[0] >= 0 {
				line = occ.Range[0] + 1 // SCIP lines are 0-based
			}
			if occ.SymbolRoles&1 != 0 {
				// Definition occurrence.
				k := rel + "\x00" + name
				if !existingSym[k] {
					existingSym[k] = true
					ix.Symbols = append(ix.Symbols, Symbol{
						Kind:       "func",
						Name:       name,
						File:       rel,
						Line:       line,
						Lang:       strings.TrimPrefix(filepath.Ext(rel), "."),
						Confidence: "EXTRACTED",
					})
					stats.Symbols++
				}
				continue
			}
			// Reference occurrence: attribute to enclosing symbol in this file.
			caller := enclosingSymbolAtLine(fileSyms, line)
			if caller != "" && caller != name {
				k := caller + "\x00" + name
				if !existingCall[k] {
					existingCall[k] = true
					ix.Calls[caller] = append(ix.Calls[caller], CallEdge{
						Target:     name,
						Confidence: "EXTRACTED",
						SourceFile: rel,
						Binding:    "scip",
					})
					stats.Calls++
				}
			}
		}
	}

	ix.initMaps()
	return stats, nil
}

func enclosingSymbolAtLine(syms []Symbol, line int) string {
	best := ""
	bestLine := -1
	for _, s := range syms {
		if s.Line <= line && (s.End == 0 || line <= s.End) && s.Line > bestLine {
			bestLine = s.Line
			best = s.FullName()
			if best == "" {
				best = s.Name
			}
		}
	}
	return best
}

// scipShortName extracts a human-readable identifier from a SCIP symbol string
// (e.g. "scip-go gomod ... pkg/`Server`.dispatch()." -> "Server.dispatch").
func scipShortName(sym string) string {
	sym = strings.TrimSpace(sym)
	if sym == "" || strings.HasPrefix(sym, "local ") {
		return ""
	}
	parts := strings.Split(sym, " ")
	desc := parts[len(parts)-1]
	desc = strings.ReplaceAll(desc, "`", "")
	desc = strings.TrimRight(desc, ".()")
	desc = strings.TrimSuffix(desc, "#")
	if idx := strings.LastIndex(desc, "/"); idx >= 0 {
		desc = desc[idx+1:]
	}
	desc = strings.ReplaceAll(desc, "#", ".")
	desc = strings.TrimSuffix(desc, "()")
	return strings.Trim(desc, ".")
}

// --- Zero-dependency SCIP protobuf wire decoder ---

func decodeSCIPProto(data []byte) (scipIndexDoc, error) {
	var out scipIndexDoc
	for len(data) > 0 {
		fieldNum, wireType, n := readTag(data)
		if n <= 0 {
			return out, fmt.Errorf("invalid tag")
		}
		data = data[n:]
		switch wireType {
		case 2: // length-delimited
			val, rest, err := readBytes(data)
			if err != nil {
				return out, err
			}
			data = rest
			if fieldNum == 2 { // Index.documents
				doc, err := decodeSCIPDocument(val)
				if err != nil {
					return out, err
				}
				out.Documents = append(out.Documents, doc)
			}
		default:
			rest, err := skipField(data, wireType)
			if err != nil {
				return out, err
			}
			data = rest
		}
	}
	return out, nil
}

func decodeSCIPDocument(data []byte) (scipDocument, error) {
	var doc scipDocument
	for len(data) > 0 {
		fieldNum, wireType, n := readTag(data)
		if n <= 0 {
			return doc, fmt.Errorf("invalid document tag")
		}
		data = data[n:]
		if wireType == 2 {
			val, rest, err := readBytes(data)
			if err != nil {
				return doc, err
			}
			data = rest
			switch fieldNum {
			case 1: // relative_path
				doc.RelativePath = string(val)
			case 2: // occurrences
				occ, err := decodeSCIPOccurrence(val)
				if err != nil {
					return doc, err
				}
				doc.Occurrences = append(doc.Occurrences, occ)
			case 3: // symbols
				si, err := decodeSCIPSymbolInfo(val)
				if err != nil {
					return doc, err
				}
				doc.Symbols = append(doc.Symbols, si)
			}
		} else {
			rest, err := skipField(data, wireType)
			if err != nil {
				return doc, err
			}
			data = rest
		}
	}
	return doc, nil
}

func decodeSCIPOccurrence(data []byte) (scipOccurrence, error) {
	var occ scipOccurrence
	for len(data) > 0 {
		fieldNum, wireType, n := readTag(data)
		if n <= 0 {
			return occ, fmt.Errorf("invalid occurrence tag")
		}
		data = data[n:]
		switch {
		case fieldNum == 1 && wireType == 2: // packed range
			val, rest, err := readBytes(data)
			if err != nil {
				return occ, err
			}
			data = rest
			for len(val) > 0 {
				v, vn := binary.Varint(val)
				if vn <= 0 {
					v2, vn2 := binary.Uvarint(val)
					if vn2 <= 0 {
						break
					}
					occ.Range = append(occ.Range, int(v2))
					val = val[vn2:]
					continue
				}
				occ.Range = append(occ.Range, int(v))
				val = val[vn:]
			}
		case fieldNum == 1 && wireType == 0:
			v, vn := binary.Uvarint(data)
			if vn <= 0 {
				return occ, fmt.Errorf("invalid range varint")
			}
			occ.Range = append(occ.Range, int(v))
			data = data[vn:]
		case fieldNum == 2 && wireType == 2:
			val, rest, err := readBytes(data)
			if err != nil {
				return occ, err
			}
			occ.Symbol = string(val)
			data = rest
		case fieldNum == 3 && wireType == 0:
			v, vn := binary.Uvarint(data)
			if vn <= 0 {
				return occ, fmt.Errorf("invalid symbol_roles")
			}
			occ.SymbolRoles = int(v)
			data = data[vn:]
		default:
			rest, err := skipField(data, wireType)
			if err != nil {
				return occ, err
			}
			data = rest
		}
	}
	return occ, nil
}

func decodeSCIPSymbolInfo(data []byte) (scipSymbolInfo, error) {
	var si scipSymbolInfo
	for len(data) > 0 {
		fieldNum, wireType, n := readTag(data)
		if n <= 0 {
			return si, fmt.Errorf("invalid symbol info tag")
		}
		data = data[n:]
		if wireType == 2 {
			val, rest, err := readBytes(data)
			if err != nil {
				return si, err
			}
			data = rest
			switch fieldNum {
			case 1:
				si.Symbol = string(val)
			case 4: // relationships (field 3 is documentation; field 4 is relationships)
				rel, err := decodeSCIPRelationship(val)
				if err != nil {
					return si, err
				}
				si.Relationships = append(si.Relationships, rel)
			}
		} else {
			rest, err := skipField(data, wireType)
			if err != nil {
				return si, err
			}
			data = rest
		}
	}
	return si, nil
}

func decodeSCIPRelationship(data []byte) (scipRelationship, error) {
	var rel scipRelationship
	for len(data) > 0 {
		fieldNum, wireType, n := readTag(data)
		if n <= 0 {
			return rel, fmt.Errorf("invalid relationship tag")
		}
		data = data[n:]
		switch {
		case fieldNum == 1 && wireType == 2:
			val, rest, err := readBytes(data)
			if err != nil {
				return rel, err
			}
			rel.Symbol = string(val)
			data = rest
		case fieldNum == 2 && wireType == 0: // is_reference
			v, vn := binary.Uvarint(data)
			if vn <= 0 {
				return rel, fmt.Errorf("invalid bool")
			}
			rel.IsReference = v != 0
			data = data[vn:]
		case fieldNum == 3 && wireType == 0: // is_implementation
			v, vn := binary.Uvarint(data)
			if vn <= 0 {
				return rel, fmt.Errorf("invalid bool")
			}
			rel.IsImplementation = v != 0
			data = data[vn:]
		default:
			rest, err := skipField(data, wireType)
			if err != nil {
				return rel, err
			}
			data = rest
		}
	}
	return rel, nil
}

func readTag(b []byte) (int, int, int) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, n
	}
	return int(v >> 3), int(v & 7), n
}

func readBytes(b []byte) ([]byte, []byte, error) {
	l, n := binary.Uvarint(b)
	if n <= 0 || uint64(len(b)-n) < l {
		return nil, nil, fmt.Errorf("truncated length-delimited field")
	}
	return b[n : n+int(l)], b[n+int(l):], nil
}

func skipField(b []byte, wireType int) ([]byte, error) {
	switch wireType {
	case 0:
		_, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, fmt.Errorf("truncated varint")
		}
		return b[n:], nil
	case 1:
		if len(b) < 8 {
			return nil, fmt.Errorf("truncated 64-bit")
		}
		return b[8:], nil
	case 2:
		_, rest, err := readBytes(b)
		return rest, err
	case 5:
		if len(b) < 4 {
			return nil, fmt.Errorf("truncated 32-bit")
		}
		return b[4:], nil
	default:
		return nil, fmt.Errorf("unsupported wire type %d", wireType)
	}
}
