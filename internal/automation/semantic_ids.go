package automation

const (
	EnvAutomationSock = "SPANMD_SOCK"

	EnvMyGoAutomation = "MYGO_AUTOMATION"

	ProtocolVersion = 1
)

const (
	SemanticWorkspaceSidebar  = "workspace.sidebar"
	SemanticWorkspaceOutline  = "workspace.outline"
	SemanticTabsBar           = "tabs.bar"
	SemanticEditorCanvas      = "editor.canvas"
	SemanticEditorModeBadge   = "editor.mode_badge"
	SemanticStatusbarRoot     = "statusbar.root"
	SemanticEditorSourcePane  = "editor.source_pane"
	SemanticEditorPreviewPane = "editor.preview_pane"
	SemanticEditorActiveBlock = "editor.active_block"
)

const SemanticSearchBar = "search.bar"

const (
	ActionWindowForceRepaint = "window.force_repaint"
)

var canonicalSemanticIDs = [9]string{
	SemanticWorkspaceSidebar,
	SemanticWorkspaceOutline,
	SemanticTabsBar,
	SemanticEditorCanvas,
	SemanticEditorModeBadge,
	SemanticStatusbarRoot,
	SemanticEditorSourcePane,
	SemanticEditorPreviewPane,
	SemanticEditorActiveBlock,
}

func CanonicalSemanticIDs() []string {
	out := make([]string, len(canonicalSemanticIDs))
	copy(out, canonicalSemanticIDs[:])
	return out
}

func IsCanonicalSemanticID(id string) bool {
	for _, canonical := range canonicalSemanticIDs {
		if id == canonical {
			return true
		}
	}
	return false
}
