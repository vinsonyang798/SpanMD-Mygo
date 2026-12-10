package doc

import (
	"encoding/json"
	"fmt"
	"strings"
)

// EditorMode selects one of SpanMD's four workspace viewing/editing modes.
type EditorMode uint8

const (
	ModeRead EditorMode = iota
	ModeSource
	ModeSplit
	ModeLivePreview
)

// AllModes returns the four modes in canonical Ctrl+Shift+E cycle order.
func AllModes() [4]EditorMode {
	return [4]EditorMode{ModeRead, ModeSource, ModeSplit, ModeLivePreview}
}

// String returns the human-readable title badge label matching the Rust Golden Oracle.
func (m EditorMode) String() string {
	switch m {
	case ModeRead:
		return "Read"
	case ModeSource:
		return "Source"
	case ModeSplit:
		return "Split"
	case ModeLivePreview:
		return "LivePreview"
	default:
		return "Unknown"
	}
}

// ID returns the canonical snake_case identifier used in IPC JSON snapshots.
func (m EditorMode) ID() string {
	switch m {
	case ModeRead:
		return "read"
	case ModeSource:
		return "source"
	case ModeSplit:
		return "split"
	case ModeLivePreview:
		return "live_preview"
	default:
		return "unknown"
	}
}

// Next returns the next mode in Read -> Source -> Split -> LivePreview -> Read order.
func (m EditorMode) Next() EditorMode {
	switch m {
	case ModeRead:
		return ModeSource
	case ModeSource:
		return ModeSplit
	case ModeSplit:
		return ModeLivePreview
	default:
		return ModeRead
	}
}

// Prev returns the previous mode in reverse cycle order.
func (m EditorMode) Prev() EditorMode {
	switch m {
	case ModeRead:
		return ModeLivePreview
	case ModeSource:
		return ModeRead
	case ModeSplit:
		return ModeSource
	default:
		return ModeSplit
	}
}

// IsEditable reports whether the mode permits text mutations.
func (m EditorMode) IsEditable() bool {
	return m != ModeRead
}

// ParseEditorMode parses snake_case, kebab-case, or CamelCase mode names.
func ParseEditorMode(raw string) (EditorMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "read":
		return ModeRead, nil
	case "source":
		return ModeSource, nil
	case "split":
		return ModeSplit, nil
	case "live_preview", "livepreview", "live-preview":
		return ModeLivePreview, nil
	default:
		return ModeRead, fmt.Errorf("unknown editor mode: %q", raw)
	}
}

// MarshalJSON encodes EditorMode as its snake_case identifier.
func (m EditorMode) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.ID())
}

// UnmarshalJSON decodes a snake_case or display-label EditorMode JSON string.
func (m *EditorMode) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	parsed, err := ParseEditorMode(s)
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}
