package ui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type fileLineKey struct {
	file string
	line int
}

var (
	astExcRe   = regexp.MustCompile(`\bspanmd:([a-z0-9-]+)-exception\b(.*)`)
	astKVRe    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)=("([^"]*)"|(\S+))`)
	dateOnlyRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func gateReferenceDate() time.Time {
	if raw := strings.TrimSpace(os.Getenv("SPANMD_GATE_TODAY")); raw != "" {
		if parsed, err := time.Parse("2006-01-02", raw); err == nil {
			return parsed
		}
	}
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func parseASTLineExceptions(fset *token.FileSet, file *ast.File, today time.Time) (map[fileLineKey]map[string]bool, []string) {
	valid := make(map[fileLineKey]map[string]bool)
	var errs []string
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			m := astExcRe.FindStringSubmatch(c.Text)
			if m == nil {
				continue
			}
			pos := fset.Position(c.Pos())
			rule := m[1]
			tail := m[2]
			fields := make(map[string]string)
			for _, km := range astKVRe.FindAllStringSubmatch(tail, -1) {
				val := km[4]
				if km[3] != "" || strings.HasPrefix(km[2], `"`) {
					val = km[3]
				}
				fields[km[1]] = strings.TrimSpace(val)
			}
			reason := fields["reason"]
			expires := fields["expires"]
			approved := fields["approved"]
			if reason == "" || approved == "" || !dateOnlyRe.MatchString(expires) {
				errs = append(errs, fmt.Sprintf("%s:%d: malformed spanmd:%s-exception; require reason=<why> expires=YYYY-MM-DD approved=<name>", pos.Filename, pos.Line, rule))
				continue
			}
			expDate, perr := time.Parse("2006-01-02", expires)
			if perr != nil {
				errs = append(errs, fmt.Sprintf("%s:%d: invalid expires date %q on spanmd:%s-exception", pos.Filename, pos.Line, expires, rule))
				continue
			}
			if expDate.Before(today) {
				errs = append(errs, fmt.Sprintf("%s:%d: spanmd:%s-exception expired on %s (approved=%s)", pos.Filename, pos.Line, rule, expires, approved))
				continue
			}
			key := fileLineKey{file: pos.Filename, line: pos.Line}
			if valid[key] == nil {
				valid[key] = make(map[string]bool)
			}
			valid[key][rule] = true
		}
	}
	return valid, errs
}

func hasASTLineException(valid map[fileLineKey]map[string]bool, pos token.Position, rule string) bool {
	if valid == nil {
		return false
	}
	return valid[fileLineKey{file: pos.Filename, line: pos.Line}][rule]
}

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

func findDrawOverLayoutMutations(fset *token.FileSet, file *ast.File, today time.Time) []string {
	excs, excErrs := parseASTLineExceptions(fset, file, today)
	out := append([]string(nil), excErrs...)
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
				if hasASTLineException(excs, pos, "pitfall-20") {
					return true
				}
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
	today := gateReferenceDate()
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
			file, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if perr != nil {
				t.Fatalf("ParseFile(%s): %v", path, perr)
			}
			violations = append(violations, findDrawOverLayoutMutations(fset, file, today)...)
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
	file, err := parser.ParseFile(fset, "synthetic_drawover_test.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseFile(synthetic): %v", err)
	}
	violations := findDrawOverLayoutMutations(fset, file, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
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

func exprTypeString(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + exprTypeString(t.Elt)
		}
		return "[N]" + exprTypeString(t.Elt)
	case *ast.StructType:
		return "struct{...}"
	case *ast.SelectorExpr:
		return exprTypeString(t.X) + "." + t.Sel.Name
	default:
		return fmt.Sprintf("%T", expr)
	}
}

func firstFuncLitReturnType(arg ast.Expr) (string, bool) {
	lit, ok := arg.(*ast.FuncLit)
	if !ok || lit.Type == nil || lit.Type.Results == nil || len(lit.Type.Results.List) == 0 {
		return "", false
	}
	return exprTypeString(lit.Type.Results.List[0].Type), true
}

func findMonomorphizationViolations(fset *token.FileSet, file *ast.File, today time.Time) []string {
	excs, excErrs := parseASTLineExceptions(fset, file, today)
	out := append([]string(nil), excErrs...)
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		chain := exprDotChain(sel.X)
		if len(chain) != 1 || chain[0] != "ui" {
			return true
		}
		pos := fset.Position(call.Pos())
		if hasASTLineException(excs, pos, "pitfall-23") {
			return true
		}
		switch sel.Sel.Name {
		case "WatchFunc":
			out = append(out, fmt.Sprintf(
				"%s:%d: ui.WatchFunc causes per-struct generic monomorphization bloat (Pitfall 23); pack state into uint64 with ui.Watch(func() uint64 { ... })",
				pos.Filename, pos.Line,
			))
		case "List":
			if len(call.Args) > 0 {
				if rt, ok := firstFuncLitReturnType(call.Args[0]); ok && rt != "[]previewBlockItem" {
					out = append(out, fmt.Sprintf(
						"%s:%d: ui.List must return []previewBlockItem (got %s) to avoid Pitfall 23 generic monomorphization bloat",
						pos.Filename, pos.Line, rt,
					))
				}
			}
		case "DynamicOn":
			if len(call.Args) > 0 {
				if rt, ok := firstFuncLitReturnType(call.Args[0]); ok && rt != "string" {
					out = append(out, fmt.Sprintf(
						"%s:%d: ui.DynamicOn must key on string (got %s) to avoid Pitfall 23 generic monomorphization bloat",
						pos.Filename, pos.Line, rt,
					))
				}
			}
		case "Watch":
			if len(call.Args) > 0 {
				if rt, ok := firstFuncLitReturnType(call.Args[0]); ok && rt != "uint64" {
					out = append(out, fmt.Sprintf(
						"%s:%d: ui.Watch must track uint64 (got %s) to avoid Pitfall 23 generic monomorphization bloat",
						pos.Filename, pos.Line, rt,
					))
				}
			}
		}
		return true
	})
	return out
}

func TestUIListAndWatchMonomorphizationBudget(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	fset := token.NewFileSet()
	today := gateReferenceDate()
	var violations []string
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			t.Fatalf("ParseFile(%s): %v", path, perr)
		}
		violations = append(violations, findMonomorphizationViolations(fset, file, today)...)
	}
	if len(violations) > 0 {
		t.Fatalf("Pitfall 23 generic monomorphization violation(s):\n%s", strings.Join(violations, "\n"))
	}
}

func TestMonomorphizationGuardrailDetectsD17717aMistakes(t *testing.T) {
	src := `package ui
func badOutline() {
	_ = ui.List(func() []outlineRowItem { return nil }, nil, nil)
	ui.WatchFunc(func() struct{ a int } { return struct{ a int }{} }, nil, nil)
	ui.DynamicOn(func() struct{ k string } { return struct{ k string }{} }, nil)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "synthetic_mono_test.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseFile(synthetic): %v", err)
	}
	violations := findMonomorphizationViolations(fset, file, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	if len(violations) != 3 {
		t.Fatalf("expected 3 Pitfall 23 violations, got %d:\n%s", len(violations), strings.Join(violations, "\n"))
	}
	joined := strings.Join(violations, "\n")
	for _, want := range []string{"[]previewBlockItem", "ui.WatchFunc", "key on string"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected error substring %q in:\n%s", want, joined)
		}
	}
}

func TestASTGuardrailExceptions(t *testing.T) {
	today := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	t.Run("ValidMatchingExceptionsPass", func(t *testing.T) {
		src := `package ui
func ok(ctx *ui.Context, m *WorkspaceModel, st *editor.State) {
	m.mu.Lock()
	_ = st.Selection() // spanmd:pitfall-10-exception reason="legacy path" expires=2099-12-31 approved=yang
	m.mu.Unlock()
	editor.View(st).DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		_ = st.LineTop(0) // spanmd:pitfall-20-exception reason="one-shot probe" expires=2099-12-31 approved=yang
	})
	_ = ui.List(func() []outlineRowItem { return nil }, nil, nil) // spanmd:pitfall-23-exception reason="bounded legacy" expires=2099-12-31 approved=yang
}
`
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "valid_ast_exc.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if vs := findEditorStateCallsUnderMutex(fset, file, today); len(vs) != 0 {
			t.Fatalf("expected valid pitfall-10 exception to pass, got %v", vs)
		}
		if vs := findDrawOverLayoutMutations(fset, file, today); len(vs) != 0 {
			t.Fatalf("expected valid pitfall-20 exception to pass, got %v", vs)
		}
		if vs := findMonomorphizationViolations(fset, file, today); len(vs) != 0 {
			t.Fatalf("expected valid pitfall-23 exception to pass, got %v", vs)
		}
	})

	t.Run("ExpiredAndWrongRuleAndMalformedFail", func(t *testing.T) {
		src := `package ui
func bad(m *WorkspaceModel, st *editor.State) {
	m.mu.Lock()
	_ = st.Selection() // spanmd:pitfall-10-exception reason="stale" expires=2020-01-01 approved=yang
	m.mu.Unlock()
	editor.View(st).DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		_ = st.LineTop(0) // spanmd:pitfall-10-exception reason="wrong rule" expires=2099-12-31 approved=yang
	})
	ui.WatchFunc(func() uint64 { return 0 }, nil, nil) // spanmd:pitfall-23-exception expires=2099-12-31
}
`
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "bad_ast_exc.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		p10 := strings.Join(findEditorStateCallsUnderMutex(fset, file, today), "\n")
		if !strings.Contains(p10, "expired on 2020-01-01") || !strings.Contains(p10, "Selection() called while mu held") {
			t.Fatalf("expected expired pitfall-10 failure + violation, got:\n%s", p10)
		}
		p20 := strings.Join(findDrawOverLayoutMutations(fset, file, today), "\n")
		if !strings.Contains(p20, "synchronous LineTop() inside DrawOver") {
			t.Fatalf("wrong-rule exception unexpectedly exempted pitfall-20:\n%s", p20)
		}
		p23 := strings.Join(findMonomorphizationViolations(fset, file, today), "\n")
		if !strings.Contains(p23, "malformed spanmd:pitfall-23-exception") || !strings.Contains(p23, "ui.WatchFunc") {
			t.Fatalf("expected malformed pitfall-23 failure + violation, got:\n%s", p23)
		}
	})
}

func extractGate3Python(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "check-gates.sh"))
	if err != nil {
		t.Fatalf("read check-gates.sh: %v", err)
	}
	re := regexp.MustCompile(`(?s)python3 - "\$\{ROOT_DIR\}" <<'PY'\n(.*?)\nPY`)
	m := re.FindSubmatch(raw)
	if m == nil {
		t.Fatalf("failed to extract Gate 3 python block from scripts/check-gates.sh")
	}
	return string(m[1])
}

func runGate3OnTempTree(t *testing.T, pyCode string, files map[string]string) (int, string) {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("python3", "-c", pyCode, root)
	cmd.Env = append(os.Environ(), "SPANMD_GATE_TODAY=2026-12-13")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), string(out)
		}
		t.Fatalf("exec python3 failed: %v\n%s", err, out)
	}
	return 0, string(out)
}

func TestGate3ScriptExceptionsStringsAndExpandedI3(t *testing.T) {
	pyCode := extractGate3Python(t)

	t.Run("ValidExceptionsPass", func(t *testing.T) {
		code, out := runGate3OnTempTree(t, pyCode, map[string]string{
			"internal/ui/ok.go": strings.Join([]string{
				`package ui`,
				`func f(s *sess) {`,
				`	_ = s.Buffer.String() // spanmd:i2-exception reason="compat" expires=2099-12-31 approved=yang`,
				`	_, _ = os.CreateTemp("", "x") // spanmd:i3-exception reason="legacy tmp" expires=2099-12-31 approved=yang`,
				`	_ = ui.Icon("check") // spanmd:i6-exception reason="non-text glyph" expires=2099-12-31 approved=yang`,
				`	s.State.Select(0, 1) // spanmd:pitfall-3-exception reason="dropdown" expires=2099-12-31 approved=yang`,
				`	_, _ = mygo.Dialog.Open(nil) // spanmd:pitfall-19-exception reason="harness" expires=2099-12-31 approved=yang`,
				`	slices.SortFunc(nil, nil) // spanmd:pitfall-23-exception reason="hot test" expires=2099-12-31 approved=yang`,
				`}`,
			}, "\n") + "\n",
		})
		if code != 0 {
			t.Fatalf("expected valid future exceptions to pass Gate 3, got exit=%d:\n%s", code, out)
		}
	})

	t.Run("ExpiredWrongRuleAndMalformedFail", func(t *testing.T) {
		code, out := runGate3OnTempTree(t, pyCode, map[string]string{
			"internal/ui/bad.go": strings.Join([]string{
				`package ui`,
				`func f(s *sess) {`,
				`	_, _ = os.ReadFile("x") // spanmd:i3-exception reason="stale" expires=2020-01-01 approved=yang`,
				`	_, _ = os.ReadFile("y") // spanmd:i2-exception reason="wrong rule" expires=2099-12-31 approved=yang`,
				`	_ = s.Buffer.String() // spanmd:i2-exception expires=2099-12-31`,
				`}`,
			}, "\n") + "\n",
		})
		if code == 0 {
			t.Fatalf("expected expired, wrong-rule, and malformed exceptions to fail Gate 3")
		}
		for _, want := range []string{
			"internal/ui/bad.go:3: spanmd:i3-exception expired on 2020-01-01",
			"FAIL [I3]: internal/ui/bad.go:3:",
			"FAIL [I3]: internal/ui/bad.go:4:",
			"internal/ui/bad.go:5: malformed spanmd:i2-exception",
			"FAIL [I2]: internal/ui/bad.go:5:",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing expected error %q in Gate 3 output:\n%s", want, out)
			}
		}
	})

	t.Run("StringLiteralsIgnoredAndRawStringLineNumbersPreserved", func(t *testing.T) {
		code, out := runGate3OnTempTree(t, pyCode, map[string]string{
			"internal/ui/strings.go": strings.Join([]string{
				`package ui`,
				`var _ = []string{`,
				`	"s.Buffer.String() mygo.Dialog.Open() ui.Icon(x)",`,
				`	"escaped quote \" os.ReadFile(x) \\",`,
				`	"// spanmd:i3-exception reason=instring expires=2020-01-01 approved=fake",`,
				`	` + "`" + `raw line 1`,
				`os.CreateTemp("", "fake") mygo.Dialog.Open()`,
				`st.Select(0, 1)` + "`" + `,`,
				`}`,
				`var _ = '\\'`,
			}, "\n") + "\n",
		})
		if code != 0 {
			t.Fatalf("expected string/rune literals to cause 0 Gate 3 false positives, got exit=%d:\n%s", code, out)
		}

		code2, out2 := runGate3OnTempTree(t, pyCode, map[string]string{
			"internal/ui/after_raw.go": strings.Join([]string{
				`package ui`,
				`var s = ` + "`raw line 2",
				`raw line 3`,
				`raw line 4` + "`",
				`func f() { _, _ = os.OpenRoot("/") }`,
				`func g() { var x = "\\"; _, _ = os.OpenRoot(x) }`,
			}, "\n") + "\n",
		})
		if code2 == 0 || !strings.Contains(out2, "FAIL [I3]: internal/ui/after_raw.go:5:") || !strings.Contains(out2, "FAIL [I3]: internal/ui/after_raw.go:6:") {
			t.Fatalf("expected FAIL [I3] at lines 5 and 6, got exit=%d:\n%s", code2, out2)
		}
	})

	t.Run("ExpandedI3ForbiddenCallsCaught", func(t *testing.T) {
		code, out := runGate3OnTempTree(t, pyCode, map[string]string{
			"internal/doc/fs_leak.go": strings.Join([]string{
				`package doc`,
				`func f() {`,
				`	_, _ = os.CreateTemp("", "a")`,
				`	_, _ = os.MkdirTemp("", "b")`,
				`	_, _ = os.Readlink("c")`,
				`	_ = os.Truncate("d", 0)`,
				`	_ = os.Chtimes("e", zero, zero)`,
				`	_ = os.DirFS(".")`,
				`	_, _ = os.OpenRoot(".")`,
				`	_, _ = filepath.Glob("*.md")`,
				`}`,
			}, "\n") + "\n",
		})
		if code == 0 {
			t.Fatalf("expected expanded i3_re calls to fail Gate 3")
		}
		for _, call := range []string{
			"os.CreateTemp(",
			"os.MkdirTemp(",
			"os.Readlink(",
			"os.Truncate(",
			"os.Chtimes(",
			"os.DirFS(",
			"os.OpenRoot(",
			"filepath.Glob(",
		} {
			if !strings.Contains(out, call) {
				t.Fatalf("expected FAIL [I3] mentioning %s, got:\n%s", call, out)
			}
		}
	})
}
