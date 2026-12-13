package ctl

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type ToolSpec struct {
	Name        string
	Description string
	ReadOnly    bool
	InputSchema map[string]any
	Execute     func(ctx context.Context, space *Space, rawArgs json.RawMessage) (any, error)
}

// ToolRegistry is the single source of truth for both spmdctl mcp and spmdctl ask.
type ToolRegistry struct {
	readOnly bool
	specs    []ToolSpec
	byName   map[string]ToolSpec
}

func NewToolRegistry(readOnly bool) *ToolRegistry {
	all := allToolSpecs()
	reg := &ToolRegistry{
		readOnly: readOnly,
		byName:   make(map[string]ToolSpec, len(all)),
	}
	for _, sp := range all {
		if readOnly && !sp.ReadOnly {
			continue
		}
		reg.specs = append(reg.specs, sp)
		reg.byName[sp.Name] = sp
	}
	return reg
}

func (r *ToolRegistry) Specs() []ToolSpec {
	out := make([]ToolSpec, len(r.specs))
	copy(out, r.specs)
	return out
}

func (r *ToolRegistry) Lookup(name string) (ToolSpec, bool) {
	sp, ok := r.byName[strings.TrimSpace(name)]
	return sp, ok
}

func (r *ToolRegistry) Call(ctx context.Context, space *Space, name string, rawArgs json.RawMessage) (any, error) {
	trimmed := strings.TrimSpace(name)
	sp, ok := r.byName[trimmed]
	if !ok {
		if r.readOnly {
			for _, full := range allToolSpecs() {
				if full.Name == trimmed && !full.ReadOnly {
					return nil, fmt.Errorf("tool %q disabled in read-only mode (pass --allow-write / omit --read-only)", trimmed)
				}
			}
		}
		return nil, fmt.Errorf("unknown tool %q", trimmed)
	}
	if space == nil {
		return nil, fmt.Errorf("workspace unavailable for tool %q", trimmed)
	}
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}
	return sp.Execute(ctx, space, rawArgs)
}

func schemaObj(props map[string]any, required ...string) map[string]any {
	obj := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		obj["required"] = required
	}
	return obj
}

func allToolSpecs() []ToolSpec {
	return []ToolSpec{
		{
			Name:        "workspace_info",
			Description: "Inspect SpanMD workspace root, live GUI connection, editor mode, and open tabs.",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{}),
			Execute: func(ctx context.Context, space *Space, _ json.RawMessage) (any, error) {
				return space.Info(ctx)
			},
		},
		{
			Name:        "list_files",
			Description: "List files inside the workspace root respecting .gitignore (via WorkspaceFs).",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"prefix": map[string]any{"type": "string", "description": "Optional relative path prefix filter."},
				"glob":   map[string]any{"type": "string", "description": "Optional glob pattern (e.g. '*.md')."},
				"limit":  map[string]any{"type": "integer", "description": "Maximum files to return (default 200, max 1000)."},
			}),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Prefix string `json:"prefix"`
					Glob   string `json:"glob"`
					Limit  int    `json:"limit"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ListFiles(ctx, a.Prefix, a.Glob, a.Limit)
			},
		},
		{
			Name:        "read_document",
			Description: "Read lines from a document (prefers live unsaved GUI buffer when open; defaults to active GUI doc when path omitted).",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"path":       map[string]any{"type": "string", "description": "Relative or in-root file path (optional if live GUI doc is open)."},
				"start_line": map[string]any{"type": "integer", "description": "1-based start line (default 1)."},
				"end_line":   map[string]any{"type": "integer", "description": "1-based inclusive end line."},
				"max_lines":  map[string]any{"type": "integer", "description": "Maximum lines to return (default 200)."},
				"max_chars":  map[string]any{"type": "integer", "description": "Maximum UTF-8 byte budget (default 24000)."},
			}),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path      string `json:"path"`
					StartLine int    `json:"start_line"`
					EndLine   int    `json:"end_line"`
					MaxLines  int    `json:"max_lines"`
					MaxChars  int    `json:"max_chars"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ReadDocument(ctx, a.Path, a.StartLine, a.EndLine, a.MaxLines, a.MaxChars)
			},
		},
		{
			Name:        "get_outline",
			Description: "Extract Markdown heading outline with anchor IDs and 1-based line ranges.",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"path": map[string]any{"type": "string", "description": "Relative or in-root file path (optional if live GUI doc is open)."},
			}),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path string `json:"path"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.GetOutline(ctx, a.Path)
			},
		},
		{
			Name:        "read_section",
			Description: "Read a specific Markdown section matching heading title, anchor ID, or #index.",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"path":      map[string]any{"type": "string", "description": "Relative or in-root file path (optional if live GUI doc is open)."},
				"heading":   map[string]any{"type": "string", "description": "Heading title, anchor slug, or #index (e.g. '#0')."},
				"max_chars": map[string]any{"type": "integer", "description": "Maximum characters to return (default 24000)."},
			}, "heading"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path     string `json:"path"`
					Heading  string `json:"heading"`
					MaxChars int    `json:"max_chars"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ReadSection(ctx, a.Path, a.Heading, a.MaxChars)
			},
		},
		{
			Name:        "search_workspace",
			Description: "Hybrid BM25 + CJK bigram search across workspace documents including unsaved live GUI buffers.",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"query": map[string]any{"type": "string", "description": "Search query (ASCII keywords, CJK phrases, or heading terms)."},
				"limit": map[string]any{"type": "integer", "description": "Maximum hits (default 20, max 100)."},
			}, "query"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Query string `json:"query"`
					Limit int    `json:"limit"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.Search(ctx, a.Query, a.Limit)
			},
		},
		{
			Name:        "get_state",
			Description: "Fetch live GUI AppStateSnapshot JSON (requires running GUI socket).",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{}),
			Execute: func(ctx context.Context, space *Space, _ json.RawMessage) (any, error) {
				return space.GetState(ctx)
			},
		},
		{
			Name:        "list_bounds",
			Description: "Query live GUI element bounds or a specific SemanticId (requires running GUI socket).",
			ReadOnly:    true,
			InputSchema: schemaObj(map[string]any{
				"semantic_id": map[string]any{"type": "string", "description": "Optional SemanticId filter."},
			}),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					SemanticID string `json:"semantic_id"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ListBounds(ctx, a.SemanticID)
			},
		},
		{
			Name:        "open_document",
			Description: "Open a workspace document in the running SpanMD GUI window.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"path": map[string]any{"type": "string", "description": "Workspace-contained file path to open."},
			}, "path"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path string `json:"path"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.OpenDocument(ctx, a.Path)
			},
		},
		{
			Name:        "jump_heading",
			Description: "Jump the active GUI editor viewport/cursor to a heading title, anchor ID, or index.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"heading": map[string]any{"type": "string", "description": "0-based heading index, #index, anchor ID, or heading title."},
			}, "heading"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Heading string `json:"heading"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.JumpHeading(ctx, a.Heading)
			},
		},
		{
			Name:        "set_mode",
			Description: "Switch the running GUI editor mode: read, source, split, or live_preview.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"mode": map[string]any{"type": "string", "enum": []string{"read", "source", "split", "live_preview"}},
			}, "mode"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Mode string `json:"mode"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.SetMode(ctx, a.Mode)
			},
		},
		{
			Name:        "replace_text",
			Description: "Replace exact text inside a document (atomic GUI Undo edit when open; WorkspaceFs line-ending/hardlink safe write when closed).",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"path":            map[string]any{"type": "string", "description": "Target file path in workspace."},
				"expected_sha256": map[string]any{"type": "string", "description": "Optional SHA-256 guard from read_document."},
				"old_text":        map[string]any{"type": "string", "description": "Exact substring to replace."},
				"new_text":        map[string]any{"type": "string", "description": "Replacement text."},
				"replace_all":     map[string]any{"type": "boolean", "description": "Replace all matches instead of requiring a unique match."},
			}, "path", "old_text", "new_text"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path           string `json:"path"`
					ExpectedSHA256 string `json:"expected_sha256"`
					OldText        string `json:"old_text"`
					NewText        string `json:"new_text"`
					ReplaceAll     bool   `json:"replace_all"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ReplaceText(ctx, a.Path, a.ExpectedSHA256, a.OldText, a.NewText, a.ReplaceAll)
			},
		},
		{
			Name:        "replace_lines",
			Description: "Replace or insert 1-based line range inside a document while preserving LF/CRLF/MIXED line endings.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"path":            map[string]any{"type": "string", "description": "Target file path in workspace."},
				"expected_sha256": map[string]any{"type": "string", "description": "Optional SHA-256 guard from read_document."},
				"start_line":      map[string]any{"type": "integer", "description": "1-based start line."},
				"end_line":        map[string]any{"type": "integer", "description": "1-based inclusive end line (or start_line-1 to insert before start_line)."},
				"new_text":        map[string]any{"type": "string", "description": "Replacement lines."},
			}, "path", "start_line", "new_text"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path           string `json:"path"`
					ExpectedSHA256 string `json:"expected_sha256"`
					StartLine      int    `json:"start_line"`
					EndLine        int    `json:"end_line"`
					NewText        string `json:"new_text"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.ReplaceLines(ctx, a.Path, a.ExpectedSHA256, a.StartLine, a.EndLine, a.NewText)
			},
		},
		{
			Name:        "create_document",
			Description: "Create a new Markdown document inside the workspace (fails if file already exists).",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"path":    map[string]any{"type": "string", "description": "Workspace-relative file path to create."},
				"content": map[string]any{"type": "string", "description": "Initial UTF-8 Markdown content."},
			}, "path", "content"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.CreateDocument(ctx, a.Path, a.Content)
			},
		},
		{
			Name:        "save_document",
			Description: "Save the active document in the running SpanMD GUI window via WorkspaceFs.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{}),
			Execute: func(ctx context.Context, space *Space, _ json.RawMessage) (any, error) {
				return space.SaveDocument(ctx)
			},
		},
		{
			Name:        "dispatch_action",
			Description: "Dispatch a named SpanMD GUI action over SPANMD_SOCK.",
			ReadOnly:    false,
			InputSchema: schemaObj(map[string]any{
				"action": map[string]any{"type": "string", "description": "Action name (e.g. window.force_repaint, editor.undo)."},
			}, "action"),
			Execute: func(ctx context.Context, space *Space, raw json.RawMessage) (any, error) {
				var a struct {
					Action string `json:"action"`
				}
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				return space.DispatchAction(ctx, a.Action)
			},
		},
	}
}
