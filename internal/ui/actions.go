package ui

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Canonical action identifiers shared across menus, keyboard shortcuts, and spmdctl IPC.
const (
	ActionCycleMode       = "editor.cycle_mode"
	ActionModeRead        = "editor.mode.read"
	ActionModeSource      = "editor.mode.source"
	ActionModeSplit       = "editor.mode.split"
	ActionModeLivePreview = "editor.mode.live_preview"

	ActionFileOpenPrefix  = "file.open:"
	ActionReloadDocument  = "document.reload"
	ActionForceRepaint    = "window.force_repaint"
	ActionToggleSidebar   = "workspace.toggle_sidebar"
	ActionToggleOutline   = "workspace.toggle_outline"
	ActionSearchFind      = "search.find"
	ActionSearchNext      = "search.next"
	ActionSearchPrev      = "search.prev"
	ActionSearchClose     = "search.close"
	ActionToggleSplitPane = "pane.toggle_split"
	ActionTabsNext        = "tabs.next"
	ActionTabsPrev        = "tabs.prev"
	ActionTabsClose       = "tabs.close"
	ActionOutlineJumpNext = "outline.jump_next"
	ActionOutlineJumpPrev = "outline.jump_prev"

	ActionEditorSave   = "editor.save"
	ActionEditorUndo   = "editor.undo"
	ActionEditorRedo   = "editor.redo"
	ActionEditorBold   = "editor.bold"
	ActionEditorItalic = "editor.italic"
	ActionEditorCode   = "editor.inline_code"
	ActionEditorCut    = "editor.cut"
	ActionEditorPaste  = "editor.paste"
	ActionQuit         = "app.quit"
)

// IsMutationAction reports whether action modifies document buffer text and must be rejected in Read mode.
func IsMutationAction(action string) bool {
	trimmed := strings.TrimSpace(action)
	switch trimmed {
	case ActionEditorUndo,
		ActionEditorRedo,
		ActionEditorBold,
		ActionEditorItalic,
		ActionEditorCode,
		ActionEditorCut,
		ActionEditorPaste:
		return true
	}
	for _, prefix := range []string{
		"editor.insert:",
		"editor.ime_preedit:",
		"editor.ime_commit:",
		"editor.paste_image_b64:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// BuildAppMenu builds the window-level native menu bar binding global shortcuts so mode switches
// and navigation survive ui.Dynamic child destruction (Pitfall 5).
func BuildAppMenu(dispatch func(action string)) *mygo.Menu {
	trigger := func(action string) func(*mygo.MenuItem, *mygo.Window) {
		return func(_ *mygo.MenuItem, _ *mygo.Window) {
			if dispatch != nil {
				dispatch(action)
			}
		}
	}

	viewSubmenu := []*mygo.MenuItem{
		{ID: ActionCycleMode, Label: "Cycle View Mode", Accelerator: "CmdOrCtrl+Shift+E", Click: trigger(ActionCycleMode)},
		mygo.Separator(),
		{ID: ActionModeRead, Label: "Read Mode", Accelerator: "CmdOrCtrl+1", Click: trigger(ActionModeRead)},
		{ID: ActionModeSource, Label: "Source Mode", Accelerator: "CmdOrCtrl+2", Click: trigger(ActionModeSource)},
		{ID: ActionModeSplit, Label: "Split Mode", Accelerator: "CmdOrCtrl+3", Click: trigger(ActionModeSplit)},
		{ID: ActionModeLivePreview, Label: "LivePreview Mode", Accelerator: "CmdOrCtrl+4", Click: trigger(ActionModeLivePreview)},
		mygo.Separator(),
		{ID: ActionForceRepaint, Label: "Force Repaint", Accelerator: "CmdOrCtrl+Shift+R", Click: trigger(ActionForceRepaint)},
	}

	fileSubmenu := []*mygo.MenuItem{
		{ID: ActionReloadDocument, Label: "Reload Document", Accelerator: "CmdOrCtrl+R", Click: trigger(ActionReloadDocument)},
		mygo.Separator(),
		{ID: ActionQuit, Role: mygo.RoleQuit, Label: "Quit SpanMD", Accelerator: "CmdOrCtrl+Q", Click: trigger(ActionQuit)},
	}

	var top []*mygo.MenuItem
	if runtime.GOOS == "darwin" {
		top = append(top, &mygo.MenuItem{Role: mygo.RoleAppMenu})
	}
	top = append(top,
		&mygo.MenuItem{Label: "File", Submenu: fileSubmenu},
		&mygo.MenuItem{Label: "View", Submenu: viewSubmenu},
	)
	return mygo.NewMenu(top)
}

// RegisterRootShortcuts binds global UI shortcuts directly onto the root view tree for both
// native execution and headless ui.Tester runs (Pitfall 5).
func RegisterRootShortcuts(dispatch func(action string)) {
	if dispatch == nil {
		return
	}
	fire := func(action string) func() {
		return func() { dispatch(action) }
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyE, fire(ActionCycleMode))
	ui.Shortcut(ui.Cmd, ui.Key1, fire(ActionModeRead))
	ui.Shortcut(ui.Cmd, ui.Key2, fire(ActionModeSource))
	ui.Shortcut(ui.Cmd, ui.Key3, fire(ActionModeSplit))
	ui.Shortcut(ui.Cmd, ui.Key4, fire(ActionModeLivePreview))
	ui.Shortcut(ui.Cmd, ui.KeyR, fire(ActionReloadDocument))
	ui.Shortcut(0, ui.KeyF5, fire(ActionReloadDocument))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, fire(ActionForceRepaint))
}
