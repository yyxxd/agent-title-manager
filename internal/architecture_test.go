package internal_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const internalImport = "github.com/yyxxd/agent-title-manager/internal/"

func TestInternalDependencyDirection(t *testing.T) {
	allowed := map[string]map[string]bool{
		"canary":    {"engine": true, "ipc": true, "platform": true},
		"desktop":   {"applog": true, "engine": true, "ipc": true, "orcasync": true, "pluginmgr": true, "update": true},
		"engine":    {"applog": true, "platform": true},
		"orcasync":  {"applog": true, "engine": true, "platform": true},
		"pluginmgr": {"applog": true, "platform": true},
		"update":    {"applog": true, "platform": true, "releasekey": true},
		"applog":    {}, "ipc": {}, "platform": {}, "releasekey": {},
	}
	forEachProductionGoFile(t, parser.ImportsOnly, func(path string, file *ast.File) {
		module, _, _ := strings.Cut(filepath.ToSlash(path), "/")
		if _, ok := allowed[module]; !ok {
			t.Errorf("%s: register the module and its allowed dependencies", path)
		}
		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			if relative, ok := strings.CutPrefix(importPath, internalImport); ok {
				dependency, _, _ := strings.Cut(relative, "/")
				if dependency != module && !allowed[module][dependency] {
					t.Errorf("%s: %s must not import %s", path, module, importPath)
				}
			}
			if module == "desktop" && (importPath == "database/sql" || importPath == "modernc.org/sqlite") {
				t.Errorf("%s: desktop must access storage through the engine", path)
			}
		}
	})
}

func forEachProductionGoFile(t *testing.T, mode parser.Mode, check func(string, *ast.File)) {
	t.Helper()
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, mode)
		if err != nil {
			return err
		}
		check(path, file)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
