package ui

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	ActionCycleMode       = "editor.cycle_mode"
	ActionModeRead        = "editor.mode.read"
	ActionModeSource      = "editor.mode.source"
	ActionModeSplit       = "editor.mode.split"
	ActionModeLivePreview = "editor.mode.live_preview"

	ActionFileOpenDialog         = "file.open_dialog"
	ActionFileOpenPathBar        = "file.open_path_bar"
	ActionFileOpenPathClose      = "file.open_path_close"
	ActionFileOpenPathSubmit     = "file.open_path_submit"
	ActionFileOpenPrefix         = "file.open:"
	ActionReloadDocument         = "document.reload"
	ActionForceRepaint           = "window.force_repaint"
	ActionToggleSidebar          = "workspace.toggle_sidebar"
	ActionToggleOutline          = "workspace.toggle_outline"
	ActionSidebarToggleDirPrefix = "sidebar.toggle_dir:"
	ActionSearchFind             = "search.find"
	ActionSearchNext             = "search.next"
	ActionSearchPrev             = "search.prev"
	ActionSearchClose               = "search.close"
	ActionDismissOverlay            = "ui.dismiss_overlay"
	ActionSearchQueryPrefix         = "search.query:"
	ActionSearchReplaceTextPrefix   = "search.replace_text:"
	ActionSearchReplace             = "search.replace"
	ActionSearchReplaceAll          = "search.replace_all"
	ActionToggleSplitPane        = "pane.toggle_split"
	ActionTabsNext               = "tabs.next"
	ActionTabsPrev               = "tabs.prev"
	ActionTabsClose              = "tabs.close"
	ActionTabsSelectPrefix       = "tabs.select:"
	ActionTabsClosePrefix        = "tabs.close:"
	ActionOutlineJumpNext        = "outline.jump_next"
	ActionOutlineJumpPrev        = "outline.jump_prev"
	ActionOutlineJumpPrefix      = "outline.jump:"

	ActionEditorSave                = "editor.save"
	ActionEditorUndo                = "editor.undo"
	ActionEditorRedo                = "editor.redo"
	ActionToggleTableSource         = "editor.toggle_table_source"
	ActionTableInsertRowBelow       = "editor.table.insert_row_below"
	ActionTableDeleteRow            = "editor.table.delete_row"
	ActionTableInsertColRight       = "editor.table.insert_col_right"
	ActionTableDeleteCol            = "editor.table.delete_col"
	ActionTableResetColWidths       = "editor.table.reset_col_widths"
	ActionEditorBold                = "editor.bold"
	ActionEditorItalic              = "editor.italic"
	ActionEditorCode                = "editor.inline_code"
	ActionEditorCut                 = "editor.cut"
	ActionEditorPaste               = "editor.paste"
	ActionEditorMoveLinesUp         = "editor.move_lines_up"
	ActionEditorMoveLinesDown       = "editor.move_lines_down"
	ActionEditorInsertPrefix        = "editor.insert:"
	ActionEditorSetCursorPrefix     = "editor.set_cursor:"
	ActionEditorSelectRangePrefix   = "editor.select_range:"
	ActionEditorActivateBlockPrefix = "editor.activate_block:"
	ActionEditorIMEPreeditPrefix    = "editor.ime_preedit:"
	ActionEditorIMECommitPrefix     = "editor.ime_commit:"
	ActionEditorPasteImageB64Prefix = "editor.paste_image_b64:"
	ActionDocRead                   = "doc.read"
	ActionDocReadPrefix             = "doc.read:"
	ActionDocOutline                = "doc.outline"
	ActionWorkspaceInfo             = "workspace.info"
	ActionDocApplyEditPrefix        = "doc.apply_edit:"
	ActionOpenLinkPrefix            = "wiki.open_link:"
	ActionWikiBacklinks             = "wiki.backlinks"
	ActionWikiRenamePrefix          = "wiki.rename:"
	ActionSpaceAddPrefix            = "space.add:"
	ActionSpaceSwitchPrefix         = "space.switch:"
	ActionSpaceRemovePrefix         = "space.remove:"
	ActionSpaceList                 = "space.list"
	ActionBookmarkToggle            = "bookmark.toggle"
	ActionBookmarkJumpPrefix        = "bookmark.jump:"
	ActionBookmarkRemovePrefix      = "bookmark.remove:"
	ActionBookmarkList              = "bookmark.list"
	ActionRenderMetrics             = "render.metrics"
	ActionQuit                      = "app.quit"
)

func RequiresEditableMode(action string) bool {
	trimmed := strings.TrimSpace(action)
	switch trimmed {
	case ActionEditorUndo,
		ActionEditorRedo,
		ActionTableInsertRowBelow,
		ActionTableDeleteRow,
		ActionTableInsertColRight,
		ActionTableDeleteCol,
		ActionEditorBold,
		ActionEditorItalic,
		ActionEditorCode,
		ActionEditorCut,
		ActionEditorPaste,
		ActionEditorMoveLinesUp,
		ActionEditorMoveLinesDown,
		ActionSearchReplace,
		ActionSearchReplaceAll:
		return true
	}
	for _, prefix := range []string{
		ActionEditorInsertPrefix,
		ActionEditorIMEPreeditPrefix,
		ActionEditorIMECommitPrefix,
		ActionEditorPasteImageB64Prefix,
		ActionDocApplyEditPrefix,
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
		{ID: ActionToggleSidebar, Label: "Toggle Sidebar", Accelerator: "CmdOrCtrl+Shift+B", Click: trigger(ActionToggleSidebar)},
		{ID: ActionToggleOutline, Label: "Toggle Outline", Accelerator: "CmdOrCtrl+Shift+O", Click: trigger(ActionToggleOutline)},
		{ID: ActionToggleSplitPane, Label: "Toggle Split Pane", Accelerator: `CmdOrCtrl+\`, Click: trigger(ActionToggleSplitPane)},
		mygo.Separator(),
		{ID: ActionSearchFind, Label: "Find in Document", Accelerator: "CmdOrCtrl+F", Click: trigger(ActionSearchFind)},
		{ID: ActionSearchNext, Label: "Find Next", Accelerator: "F3", Click: trigger(ActionSearchNext)},
		{ID: ActionSearchPrev, Label: "Find Previous", Accelerator: "Shift+F3", Click: trigger(ActionSearchPrev)},
		mygo.Separator(),
		{ID: ActionTabsNext, Label: "Next Tab", Accelerator: "Ctrl+Tab", Click: trigger(ActionTabsNext)},
		{ID: ActionTabsPrev, Label: "Previous Tab", Accelerator: "Ctrl+Shift+Tab", Click: trigger(ActionTabsPrev)},
		{ID: ActionOutlineJumpNext, Label: "Next Heading", Accelerator: "Alt+PageDown", Click: trigger(ActionOutlineJumpNext)},
		{ID: ActionOutlineJumpPrev, Label: "Previous Heading", Accelerator: "Alt+PageUp", Click: trigger(ActionOutlineJumpPrev)},
		{ID: ActionBookmarkToggle, Label: "Toggle Bookmark", Accelerator: "CmdOrCtrl+Alt+B", Click: trigger(ActionBookmarkToggle)},
		mygo.Separator(),
		{ID: ActionForceRepaint, Label: "Force Repaint", Accelerator: "CmdOrCtrl+Shift+R", Click: trigger(ActionForceRepaint)},
	}

	fileSubmenu := []*mygo.MenuItem{
		{ID: ActionFileOpenDialog, Label: "Open File...", Accelerator: "CmdOrCtrl+O", Click: trigger(ActionFileOpenDialog)},
		mygo.Separator(),
		{ID: ActionEditorSave, Label: "Save Document", Accelerator: "CmdOrCtrl+S", Click: trigger(ActionEditorSave)},
		{ID: ActionReloadDocument, Label: "Reload Document", Accelerator: "CmdOrCtrl+R", Click: trigger(ActionReloadDocument)},
		{ID: ActionTabsClose, Label: "Close Tab", Accelerator: "CmdOrCtrl+W", Click: trigger(ActionTabsClose)},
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

// RegisterRootShortcuts binds global UI shortcuts on the root view tree for both
// native execution and headless ui.Tester runs (Pitfall 5).
func RegisterRootShortcuts(dispatch func(action string), isEditable func() bool, isEditorFocused func() bool) {
	if dispatch == nil {
		return
	}
	fire := func(action string) func() {
		return func() { dispatch(action) }
	}
	canEdit := func() bool {
		if isEditable == nil || !isEditable() {
			return false
		}
		return isEditorFocused == nil || isEditorFocused()
	}
	fireEditable := func(action string) func() {
		return func() {
			if canEdit() {
				dispatch(action)
			}
		}
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyE, fire(ActionCycleMode))
	ui.Shortcut(ui.Cmd, ui.Key1, fire(ActionModeRead))
	ui.Shortcut(ui.Cmd, ui.Key2, fire(ActionModeSource))
	ui.Shortcut(ui.Cmd, ui.Key3, fire(ActionModeSplit))
	ui.Shortcut(ui.Cmd, ui.Key4, fire(ActionModeLivePreview))
	ui.Shortcut(ui.Cmd, ui.KeyO, fire(ActionFileOpenDialog))
	ui.Shortcut(ui.Cmd, ui.KeyS, fire(ActionEditorSave))
	ui.Shortcut(ui.Cmd, ui.KeyR, fire(ActionReloadDocument))
	ui.Shortcut(0, ui.KeyF5, fire(ActionReloadDocument))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, fire(ActionForceRepaint))

	ui.Shortcut(ui.Cmd, ui.KeyB, func() {
		if isEditable != nil && isEditable() {
			if isEditorFocused == nil || isEditorFocused() {
				dispatch(ActionEditorBold)
			}
			return
		}
		dispatch(ActionToggleSidebar)
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyB, fire(ActionToggleSidebar))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyO, fire(ActionToggleOutline))
	ui.Shortcut(ui.Cmd, ui.KeyI, fireEditable(ActionEditorItalic))
	ui.Shortcut(ui.Cmd, ui.KeyE, fireEditable(ActionEditorCode))
	ui.Shortcut(ui.Cmd, ui.KeyZ, fireEditable(ActionEditorUndo))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ, fireEditable(ActionEditorRedo))
	ui.Shortcut(ui.Cmd, ui.KeyY, fireEditable(ActionEditorRedo))
	ui.Shortcut(ui.Cmd, ui.KeyX, fireEditable(ActionEditorCut))
	ui.Shortcut(ui.Cmd, ui.KeyV, fireEditable(ActionEditorPaste))
	ui.Shortcut(ui.Cmd, ui.KeyF, fire(ActionSearchFind))
	ui.Shortcut(0, ui.KeyF3, fire(ActionSearchNext))
	ui.Shortcut(ui.Shift, ui.KeyF3, fire(ActionSearchPrev))
	ui.Shortcut(0, ui.KeyEscape, fire(ActionDismissOverlay))
	ui.Shortcut(ui.Alt, ui.KeyPageDown, fire(ActionOutlineJumpNext))
	ui.Shortcut(ui.Alt, ui.KeyPageUp, fire(ActionOutlineJumpPrev))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyB, fire(ActionBookmarkToggle))
	ui.Shortcut(ui.Alt, ui.KeyUp, fireEditable(ActionEditorMoveLinesUp))
	ui.Shortcut(ui.Alt, ui.KeyDown, fireEditable(ActionEditorMoveLinesDown))
	ui.Shortcut(ui.Ctrl, ui.KeyTab, fire(ActionTabsNext))
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, fire(ActionTabsPrev))
	ui.Shortcut(ui.Cmd, ui.KeyW, fire(ActionTabsClose))
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, fire(ActionToggleSplitPane))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyT, fireEditable(ActionToggleTableSource))
}
