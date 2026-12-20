package guardread

import "testing"

func TestReadOnlyCommandsRegression(t *testing.T) {
	allow := []string{
		"git tag",
		"git tag -l",
		"git tag --list",
		"git tag --sort=-v:refname",
		"git tag --contains HEAD",
		"nproc",
		"uname -a",
		"ps -eo pid,comm",
	}
	for _, cmd := range allow {
		if !IsSimpleCommand(cmd) {
			t.Errorf("IsSimpleCommand(%q) = false, want true", cmd)
		}
	}
	deny := []string{
		"git tag v1.0.0",
		"git tag -d v1.0.0",
		"git tag -a v1.0.0 -m release",
		"git tag -f v1.0.0",
	}
	for _, cmd := range deny {
		if IsSimpleCommand(cmd) {
			t.Errorf("IsSimpleCommand(%q) = true, want false", cmd)
		}
	}
}
