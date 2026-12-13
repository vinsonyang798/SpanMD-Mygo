package ui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

var forbiddenDrawOverStateMethods = map[string]bool{
	"Rect":                        true,
	"LineTop":                     true,
	"CursorPos":                   true,
	"Selection":                   true,
	"Selections":                  true,
	"Refresh":                     true,
	"Select":                      true,
	"Insert":                      true,
	"ScrollTo":                    true,
	"SetBlocks":                   true,
	"SetReplacements":             true,
	"SetLineStyles":               true,
	"SelectAndRefresh":            true,
	"MoveCaretAndRefresh":         true,
	"InsertAtSelectionAndRefresh": true,
	"ScrollToLine":                true,
}

func isDrawOverStateReceiver(expr ast.Expr) bool {
	chain := exprDotChain(expr)
	if len(chain) == 0 {
		return false
	}
	last := chain[len(chain)-1]
	return last == "State" || last == "Controller" || last == "st" || last == "state" || last == "ctrl"
}

func findDrawOverLayoutMutations(fset *token.FileSet, file *ast.File) []string {
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "DrawOver" || len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.FuncLit)
		if !ok || lit.Body == nil {
			return true
		}
		ast.Inspect(lit.Body, func(bn ast.Node) bool {
			inner, ok := bn.(*ast.CallExpr)
			if !ok {
				return true
			}
			isel, ok := inner.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if isel.Sel.Name == "Post" {
				return false
			}
			if forbiddenDrawOverStateMethods[isel.Sel.Name] && isDrawOverStateReceiver(isel.X) {
				pos := fset.Position(inner.Pos())
				out = append(out, fmt.Sprintf(
					"%s:%d: synchronous %s() inside DrawOver triggers Relayout during paint (Pitfall 20); defer via ctx.Post(func() { ... })",
					pos.Filename, pos.Line, isel.Sel.Name,
				))
			}
			return true
		})
		return false
	})
	return out
}

func TestNoLayoutMutationsInsideDrawOver(t *testing.T) {
	fset := token.NewFileSet()
	var violations []string
	scanned := 0
	for _, dir := range []string{".", "../doc"} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatalf("Glob(%s): %v", dir, err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			scanned++
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Fatalf("ParseFile(%s): %v", path, perr)
			}
			violations = append(violations, findDrawOverLayoutMutations(fset, file)...)
		}
	}
	if scanned == 0 {
		t.Fatalf("expected production Go files in internal/ui and internal/doc")
	}
	if len(violations) > 0 {
		t.Fatalf("DrawOver paint/layout violation(s):\n%s", strings.Join(violations, "\n"))
	}
}

func TestDrawOverGuardrailDetectsPR12Mistake(t *testing.T) {
	src := `package ui
func badPaint(ctx *ui.Context, st *editor.State) {
	editor.View(st).DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		_ = st.LineTop(0)
		_, _ = st.Rect(10)
	})
}
func goodDeferred(ctx *ui.Context, st *editor.State) {
	editor.View(st).DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		_ = st.ScrollY()
		ctx.Post(func() {
			_ = st.LineTop(0)
			_, _ = st.Rect(10)
		})
	})
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "synthetic_drawover_test.go", src, 0)
	if err != nil {
		t.Fatalf("ParseFile(synthetic): %v", err)
	}
	violations := findDrawOverLayoutMutations(fset, file)
	if len(violations) != 2 {
		t.Fatalf("expected 2 DrawOver violations, got %d:\n%s", len(violations), strings.Join(violations, "\n"))
	}
	joined := strings.Join(violations, "\n")
	for _, want := range []string{
		"synchronous LineTop() inside DrawOver triggers Relayout during paint (Pitfall 20); defer via ctx.Post",
		"synchronous Rect() inside DrawOver triggers Relayout during paint (Pitfall 20); defer via ctx.Post",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected error %q in:\n%s", want, joined)
		}
	}
}
