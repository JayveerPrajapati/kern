package index

import "unique"

// intern returns a canonical, memory-shared copy of s using Go's unique
// package so repeated file paths, kinds, languages, and receivers across tens
// of thousands of symbols share a single backing allocation.
func intern(s string) string {
	if s == "" {
		return ""
	}
	return unique.Make(s).Value()
}

// internStrings deduplicates repeated string fields across the hydrated index.
func (ix *Index) internStrings() {
	if ix == nil {
		return
	}
	for i := range ix.Symbols {
		s := &ix.Symbols[i]
		s.Kind = intern(s.Kind)
		s.Receiver = intern(s.Receiver)
		s.Outer = intern(s.Outer)
		s.File = intern(s.File)
		s.Lang = intern(s.Lang)
		s.Framework = intern(s.Framework)
		for j, p := range s.Params {
			s.Params[j] = intern(p)
		}
		for j, r := range s.Returns {
			s.Returns[j] = intern(r)
		}
	}
	for k, edges := range ix.Calls {
		for i := range edges {
			edges[i].Target = intern(edges[i].Target)
			edges[i].SourceFile = intern(edges[i].SourceFile)
			edges[i].Binding = intern(edges[i].Binding)
			edges[i].Synth = intern(edges[i].Synth)
		}
		ix.Calls[k] = edges
	}
}
