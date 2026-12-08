package internal_test

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBackgroundLogFieldsAreAllowlisted(t *testing.T) {
	forEachProductionGoFile(t, 0, func(path string, file *ast.File) {
		usesLog := false
		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			usesLog = usesLog || importPath == "log"
			if importPath == "log/slog" || (importPath == "log" && spec.Name != nil) {
				t.Errorf("%s: use the desktop's configured standard logger", path)
			}
		}
		if !usesLog {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !isIdent(fn.X, "log") {
				return true
			}
			if !safeLogCall(path, fn.Sel.Name, call) {
				t.Errorf("%s: log.%s must use a literal message and allowlisted fields", path, fn.Sel.Name)
			}
			return true
		})
	})
}

func safeLogCall(path, method string, call *ast.CallExpr) bool {
	if len(call.Args) == 0 || call.Ellipsis.IsValid() {
		return false
	}
	literal, ok := call.Args[0].(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return false
	}
	if method == "Print" || method == "Println" {
		return len(call.Args) == 1
	}
	if method != "Printf" {
		return false
	}
	format, _ := strconv.Unquote(literal.Value)
	fields := strings.Split(strings.ReplaceAll(format, "%%", ""), "%")[1:]
	if len(fields) != len(call.Args)-1 {
		return false
	}
	for index, field := range fields {
		if strings.HasPrefix(field, "T") {
			continue
		}
		digest, ok := call.Args[index+1].(*ast.CallExpr)
		if filepath.ToSlash(path) != "desktop/ingress_worker_windows.go" ||
			!strings.HasPrefix(field, "x") || !ok || !isIdent(digest.Fun, "sha256Session") {
			return false
		}
	}
	return true
}

func isIdent(expression ast.Expr, name string) bool {
	ident, ok := expression.(*ast.Ident)
	return ok && ident.Name == name
}
