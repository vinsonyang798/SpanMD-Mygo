// Package automation implements SpanMD's cross-platform local IPC bridge,
// canonical SemanticId registry, AppStateSnapshot wire types, and MyGo
// plugins/automation client without importing any UI toolkit packages.
package automation

const (
	// EnvAutomationSock is the environment variable naming the SpanMD automation IPC endpoint.
	EnvAutomationSock = "SPANMD_SOCK"

	// EnvMyGoAutomation is the environment variable consumed by MyGo plugins/automation init().
	EnvMyGoAutomation = "MYGO_AUTOMATION"

	// ProtocolVersion is the NDJSON automation wire protocol version reported by ping.
	ProtocolVersion = 1
)

// Canonical SemanticId values (Invariant I4) matching the frozen Rust Golden Oracle
// and UI shell element keys.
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

	// SemanticSearchBar is the M2 find/replace bar identifier verified in L3 runs.
	SemanticSearchBar = "search.bar"
)

// Well-known headless automation action names.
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

// CanonicalSemanticIDs returns a fresh slice containing all 9 canonical SemanticIds.
func CanonicalSemanticIDs() []string {
	out := make([]string, len(canonicalSemanticIDs))
	copy(out, canonicalSemanticIDs[:])
	return out
}

// IsCanonicalSemanticID reports whether id is one of the 9 canonical SemanticIds.
func IsCanonicalSemanticID(id string) bool {
	for _, canonical := range canonicalSemanticIDs {
		if id == canonical {
			return true
		}
	}
	return false
}
