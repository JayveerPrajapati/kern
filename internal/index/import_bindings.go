package index

import (
	"path/filepath"
	"strings"
)

func importedModuleFile(source, target, module string) bool {
	targetSlash := filepath.ToSlash(target)
	if strings.HasSuffix(source, ".py") {
		if strings.HasPrefix(module, ".") {
			levels := len(module) - len(strings.TrimLeft(module, "."))
			directory := filepath.Dir(source)
			for level := 1; level < levels; level++ {
				directory = filepath.Dir(directory)
			}
			module = filepath.ToSlash(filepath.Join(directory, strings.ReplaceAll(strings.TrimLeft(module, "."), ".", "/")))
			return targetSlash == module+".py" || targetSlash == filepath.ToSlash(filepath.Join(module, "__init__.py"))
		}
		module = strings.ReplaceAll(module, ".", "/")
		if targetSlash == module+".py" || targetSlash == filepath.ToSlash(filepath.Join(module, "__init__.py")) {
			return true
		}
		// Also match sibling/package-relative imports (e.g. `from utils import x`
		// inside `py/main.py` referencing `py/utils.py`).
		if dir := filepath.Dir(source); dir != "." && dir != "" {
			relMod := filepath.ToSlash(filepath.Join(dir, module))
			return targetSlash == relMod+".py" || targetSlash == filepath.ToSlash(filepath.Join(relMod, "__init__.py"))
		}
		return false
	}
	if !strings.HasPrefix(module, ".") {
		return false
	}
	module = filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(source), module)))
	base := strings.TrimSuffix(targetSlash, filepath.Ext(targetSlash))
	return targetSlash == module || base == module || base == filepath.ToSlash(filepath.Join(module, "index"))
}

func sameBindingLanguage(source, target string) bool {
	return source == target || ((source == "typescript" || source == "javascript") && (target == "typescript" || target == "javascript"))
}
