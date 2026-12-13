package doc

import (
	"encoding/json"
	"fmt"
	"strings"
)

type EditorMode uint8

const (
	ModeRead EditorMode = iota
	ModeSource
	ModeSplit
	ModeLivePreview
)

func AllModes() [4]EditorMode {
	return [4]EditorMode{ModeRead, ModeSource, ModeSplit, ModeLivePreview}
}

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

func (m EditorMode) IsEditable() bool {
	return m != ModeRead
}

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

func (m EditorMode) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.ID())
}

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
