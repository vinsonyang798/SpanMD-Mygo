package ui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var forbiddenLockedStateMethods = map[string]bool{
	"Selection":                   true,
	"Selections":                  true,
	"CursorPos":                   true,
	"Cursor":                      true,
	"Insert":                      true,
	"Select":                      true,
	"Refresh":                     true,
	"ScrollTo":                    true,
	"SelectAndRefresh":            true,
	"MoveCaretAndRefresh":         true,
	"InsertAtSelectionAndRefresh": true,
	"ScrollToLine":                true,
	"CaretRect":                   true,
	"SelectionLen":                true,
	"RunCommand":                  true,
	"RunCommandAndRefresh":        true,
	"Run":                         true,
}

var forbiddenLockedHelpers = map[string]bool{
	"insertEditorTextAndRefresh":  true,
	"insertTextIntoState":         true,
	"readActiveCursorOutsideLock": true,
}

var forbiddenLockedCallbacks = map[string]bool{
	"applySignals":  true,
	"titleFn":       true,
	"repaintFn":     true,
	"focusEditorFn": true,
	"focusReadFn":   true,
	"focusRootFn":   true,
	"quitFn":        true,
	"titleCb":       true,
	"repaintCb":     true,
}

func exprDotChain(expr ast.Expr) []string {
	switch e := expr.(type) {
	case *ast.Ident:
		return []string{e.Name}
	case *ast.SelectorExpr:
		return append(exprDotChain(e.X), e.Sel.Name)
	default:
		return nil
	}
}

func isMutexCall(call *ast.CallExpr) string {
	chain := exprDotChain(call.Fun)
	if len(chain) < 2 {
		return ""
	}
	if chain[len(chain)-2] != "mu" {
		return ""
	}
	switch chain[len(chain)-1] {
	case "Lock", "RLock":
		return "lock"
	case "Unlock", "RUnlock":
		return "unlock"
	default:
		return ""
	}
}

func stmtTerminates(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BranchStmt:
		return s.Tok == token.RETURN || s.Tok == token.GOTO || s.Tok == token.BREAK || s.Tok == token.CONTINUE
	case *ast.BlockStmt:
		for _, sub := range s.List {
			if stmtTerminates(sub) {
				return true
			}
		}
		return false
	case *ast.IfStmt:
		return s.Else != nil && stmtTerminates(s.Body) && stmtTerminates(s.Else)
	default:
		return false
	}
}

type lockOrderAnalyzer struct {
	fset       *token.FileSet
	stateVars  map[string]bool
	exceptions map[fileLineKey]map[string]bool
	violations []string
}

func (a *lockOrderAnalyzer) isStateReceiver(expr ast.Expr) bool {
	chain := exprDotChain(expr)
	if len(chain) == 0 {
		if call, ok := expr.(*ast.CallExpr); ok {
			fchain := exprDotChain(call.Fun)
			if len(fchain) > 0 && fchain[len(fchain)-1] == "State" {
				return true
			}
		}
		return false
	}
	last := chain[len(chain)-1]
	if last == "State" || last == "Controller" || last == "ctrl" {
		return true
	}
	if len(chain) == 1 && a.stateVars[last] {
		return true
	}
	return false
}

func (a *lockOrderAnalyzer) inspectExpr(expr ast.Expr, locked bool) {
	if expr == nil {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			sub := &lockOrderAnalyzer{
				fset:       a.fset,
				stateVars:  make(map[string]bool),
				exceptions: a.exceptions,
				violations: a.violations,
			}
			for _, p := range node.Type.Params.List {
				if se, ok := p.Type.(*ast.StarExpr); ok {
					chain := exprDotChain(se.X)
					if len(chain) == 2 && chain[0] == "editor" && chain[1] == "State" {
						for _, name := range p.Names {
							sub.stateVars[name.Name] = true
						}
					}
				}
			}
			sub.analyzeBlock(node.Body, false)
			a.violations = sub.violations
			return false
		case *ast.CallExpr:
			if locked && isMutexCall(node) == "" {
				a.checkCallUnderLock(node)
			}
		}
		return true
	})
}

func (a *lockOrderAnalyzer) checkCallUnderLock(call *ast.CallExpr) {
	pos := a.fset.Position(call.Pos())
	if hasASTLineException(a.exceptions, pos, "pitfall-10") {
		return
	}
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		if fn.Sel.Name == "Set" || fn.Sel.Name == "Update" {
			chain := exprDotChain(fn.X)
			if len(chain) > 0 && strings.HasSuffix(chain[len(chain)-1], "Sig") {
				a.violations = append(a.violations, fmt.Sprintf(
					"%s:%d: %s.%s() called while mu held; collect signalSnapshot under m.mu, call m.mu.Unlock(), then m.applySignals(sigSnap)",
					pos.Filename, pos.Line, chain[len(chain)-1], fn.Sel.Name,
				))
				return
			}
		}
		if forbiddenLockedCallbacks[fn.Sel.Name] {
			a.violations = append(a.violations, fmt.Sprintf(
				"%s:%d: callback %s() called while mu held; capture callback under m.mu and invoke after m.mu.Unlock()",
				pos.Filename, pos.Line, fn.Sel.Name,
			))
			return
		}
		if !forbiddenLockedStateMethods[fn.Sel.Name] {
			return
		}
		if a.isStateReceiver(fn.X) {
			a.violations = append(a.violations, fmt.Sprintf(
				"%s:%d: %s() called while mu held; read via readActiveCursorOutsideLock() and call EditorController after m.mu.Unlock()",
				pos.Filename, pos.Line, fn.Sel.Name,
			))
		}
	case *ast.Ident:
		if forbiddenLockedCallbacks[fn.Name] {
			a.violations = append(a.violations, fmt.Sprintf(
				"%s:%d: callback %s() called while mu held; capture callback under m.mu and invoke after m.mu.Unlock()",
				pos.Filename, pos.Line, fn.Name,
			))
			return
		}
		if forbiddenLockedHelpers[fn.Name] {
			a.violations = append(a.violations, fmt.Sprintf(
				"%s:%d: %s() called while mu held; read via readActiveCursorOutsideLock() and call EditorController after m.mu.Unlock()",
				pos.Filename, pos.Line, fn.Name,
			))
		}
	}
}

func (a *lockOrderAnalyzer) recordAssignAliases(lhs, rhs []ast.Expr) {
	for i := 0; i < len(lhs) && i < len(rhs); i++ {
		id, ok := lhs[i].(*ast.Ident)
		if !ok {
			continue
		}
		if a.isStateReceiver(rhs[i]) {
			a.stateVars[id.Name] = true
		}
	}
}

func (a *lockOrderAnalyzer) analyzeStmt(stmt ast.Stmt, locked bool) bool {
	if stmt == nil {
		return locked
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		return a.analyzeBlock(s, locked)
	case *ast.ExprStmt:
		a.inspectExpr(s.X, locked)
		if call, ok := s.X.(*ast.CallExpr); ok {
			switch isMutexCall(call) {
			case "lock":
				return true
			case "unlock":
				return false
			}
		}
		return locked
	case *ast.DeferStmt:
		if s.Call != nil {
			if _, isLit := s.Call.Fun.(*ast.FuncLit); isLit {
				a.inspectExpr(s.Call.Fun, false)
			}
			for _, arg := range s.Call.Args {
				a.inspectExpr(arg, locked)
			}
		}
		return locked
	case *ast.GoStmt:
		if s.Call != nil {
			a.inspectExpr(s.Call.Fun, false)
			for _, arg := range s.Call.Args {
				a.inspectExpr(arg, locked)
			}
		}
		return locked
	case *ast.AssignStmt:
		for _, rhs := range s.Rhs {
			a.inspectExpr(rhs, locked)
		}
		for _, lhs := range s.Lhs {
			a.inspectExpr(lhs, locked)
		}
		a.recordAssignAliases(s.Lhs, s.Rhs)
		return locked
	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, val := range vs.Values {
					a.inspectExpr(val, locked)
				}
				if vs.Type != nil {
					if se, ok := vs.Type.(*ast.StarExpr); ok {
						chain := exprDotChain(se.X)
						if len(chain) == 2 && chain[0] == "editor" && chain[1] == "State" {
							for _, name := range vs.Names {
								a.stateVars[name.Name] = true
							}
						}
					}
				}
			}
		}
		return locked
	case *ast.ReturnStmt:
		for _, res := range s.Results {
			a.inspectExpr(res, locked)
		}
		return locked
	case *ast.IfStmt:
		if s.Init != nil {
			locked = a.analyzeStmt(s.Init, locked)
		}
		a.inspectExpr(s.Cond, locked)
		thenLocked := a.analyzeBlock(s.Body, locked)
		thenTerm := stmtTerminates(s.Body)
		if s.Else == nil {
			if thenTerm {
				return locked
			}
			return thenLocked || locked
		}
		elseLocked := a.analyzeStmt(s.Else, locked)
		elseTerm := stmtTerminates(s.Else)
		switch {
		case thenTerm && elseTerm:
			return false
		case thenTerm:
			return elseLocked
		case elseTerm:
			return thenLocked
		default:
			return thenLocked || elseLocked
		}
	case *ast.SwitchStmt:
		if s.Init != nil {
			locked = a.analyzeStmt(s.Init, locked)
		}
		a.inspectExpr(s.Tag, locked)
		if s.Body == nil {
			return locked
		}
		out := false
		hasDefault := false
		for _, raw := range s.Body.List {
			cc, ok := raw.(*ast.CaseClause)
			if !ok {
				continue
			}
			if cc.List == nil {
				hasDefault = true
			}
			for _, expr := range cc.List {
				a.inspectExpr(expr, locked)
			}
			cl := locked
			terminated := false
			for _, sub := range cc.Body {
				cl = a.analyzeStmt(sub, cl)
				if stmtTerminates(sub) {
					terminated = true
					break
				}
			}
			if !terminated {
				out = out || cl
			}
		}
		if !hasDefault {
			out = out || locked
		}
		return out
	case *ast.ForStmt:
		if s.Init != nil {
			locked = a.analyzeStmt(s.Init, locked)
		}
		a.inspectExpr(s.Cond, locked)
		if s.Post != nil {
			_ = a.analyzeStmt(s.Post, locked)
		}
		bodyLocked := a.analyzeBlock(s.Body, locked)
		return locked || bodyLocked
	case *ast.RangeStmt:
		a.inspectExpr(s.X, locked)
		bodyLocked := a.analyzeBlock(s.Body, locked)
		return locked || bodyLocked
	default:
		ast.Inspect(stmt, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && locked && isMutexCall(call) == "" {
				a.checkCallUnderLock(call)
			}
			return true
		})
		return locked
	}
}

func (a *lockOrderAnalyzer) analyzeBlock(block *ast.BlockStmt, locked bool) bool {
	if block == nil {
		return locked
	}
	for _, st := range block.List {
		locked = a.analyzeStmt(st, locked)
	}
	return locked
}

func findEditorStateCallsUnderMutex(fset *token.FileSet, file *ast.File, now time.Time) []string {
	excs, excErrs := parseASTLineExceptions(fset, file, now)
	var all []string
	all = append(all, excErrs...)
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		an := &lockOrderAnalyzer{
			fset:       fset,
			stateVars:  make(map[string]bool),
			exceptions: excs,
		}
		if fd.Type != nil && fd.Type.Params != nil {
			for _, p := range fd.Type.Params.List {
				if se, ok := p.Type.(*ast.StarExpr); ok {
					chain := exprDotChain(se.X)
					if len(chain) == 2 && chain[0] == "editor" && chain[1] == "State" {
						for _, name := range p.Names {
							an.stateVars[name.Name] = true
						}
					}
				}
			}
		}
		an.analyzeBlock(fd.Body, false)
		all = append(all, an.violations...)
	}
	return all
}

func TestInternalUINoReentrantCallsUnderMutex(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	fset := token.NewFileSet()
	today := gateReferenceDate()
	var violations []string
	scanned := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		scanned++
		file, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			t.Fatalf("ParseFile(%s): %v", path, perr)
		}
		violations = append(violations, findEditorStateCallsUnderMutex(fset, file, today)...)
	}
	if scanned == 0 {
		t.Fatalf("expected non-test *.go files in internal/ui")
	}
	if len(violations) > 0 {
		t.Fatalf("lock-order violation(s) in internal/ui:\n%s", strings.Join(violations, "\n"))
	}
}

func TestLockOrderCheckerDetectsViolations(t *testing.T) {
	src := `package ui
type dummy struct{}
func (m *WorkspaceModel) badDirect() {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	_ = sess.State.Selection()
	m.mu.Unlock()
}
func (m *WorkspaceModel) badDeferredAlias() {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.activeSessionLocked().State
	s.Refresh()
}
func (m *WorkspaceModel) badController() {
	m.mu.Lock()
	m.Controller.Refresh()
	m.mu.Unlock()
}
func (m *WorkspaceModel) badSignalUnderLock() {
	m.mu.Lock()
	m.ContentSig.Set("x")
	m.mu.Unlock()
}
func (m *WorkspaceModel) badCallbackUnderLock() {
	m.mu.Lock()
	m.titleFn("t")
	m.mu.Unlock()
}
func (m *WorkspaceModel) goodEarlyReturnAndCallback() {
	m.mu.Lock()
	if m.fs == nil {
		m.mu.Unlock()
		return
	}
	m.runOnMain(func() {
		sess := m.ActiveSession()
		sess.State.Refresh()
	})
	m.mu.Unlock()
	m.Controller.Refresh()
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "synthetic_test.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseFile(synthetic): %v", err)
	}
	violations := findEditorStateCallsUnderMutex(fset, file, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	if len(violations) != 5 {
		t.Fatalf("expected 5 detected violations, got %d:\n%s", len(violations), strings.Join(violations, "\n"))
	}
	joined := strings.Join(violations, "\n")
	for _, want := range []string{
		"Selection() called while mu held",
		"Refresh() called while mu held",
		"ContentSig.Set() called while mu held",
		"callback titleFn() called while mu held",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected violation %q in:\n%s", want, joined)
		}
	}
}
