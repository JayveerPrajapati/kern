package langparse

import "testing"

func TestShellParamExpansionDoesNotNestNextFunctions(t *testing.T) {
	src := `#!/bin/sh
box_top() {
  _t="$1"
  _n=$((57 - ${#_t}))
  printf '%s' "$_n"
}

post_install_verify() {
  echo "ok"
}

install_release() {
  post_install_verify
}
`
	syms, _, _, _, err := ExtractForeign("install.sh", []byte(src), "shell", nil)
	if err != nil {
		t.Fatalf("ExtractForeign: %v", err)
	}
	want := map[string]bool{
		"box_top":             false,
		"post_install_verify": false,
		"install_release":     false,
	}
	for _, s := range syms {
		if s.Name == "box_top.post_install_verify" || s.Name == "box_top.install_release" {
			t.Fatalf("function wrongly nested under box_top: %s", s.Name)
		}
		if _, ok := want[s.Name]; ok {
			want[s.Name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("missing top-level shell function %q in %+v", name, syms)
		}
	}
}
