package index

import "testing"

func TestImportedModuleFilePythonSibling(t *testing.T) {
	if !importedModuleFile("py/main.py", "py/utils.py", "utils") {
		t.Fatal("expected py/main.py importing utils to match py/utils.py")
	}
	if !importedModuleFile("py/main.py", "pkg/utils.py", "pkg.utils") {
		t.Fatal("expected py/main.py importing pkg.utils to match pkg/utils.py")
	}
	if !importedModuleFile("py/main.py", "py/sub/__init__.py", "sub") {
		t.Fatal("expected py/main.py importing sub to match py/sub/__init__.py")
	}
}
