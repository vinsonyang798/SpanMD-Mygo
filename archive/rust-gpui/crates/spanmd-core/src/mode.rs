//! Editing mode state and cycling helpers for SpanMD.

use serde::{Deserialize, Serialize};
use std::fmt;
use std::str::FromStr;

/// Active editing/viewing mode for a Markdown document pane.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum EditorMode {
    /// Zero-distraction high-speed rendered viewer with hot-reload.
    #[default]
    Read,
    /// Raw Markdown source editor with syntax highlighting.
    Source,
    /// Side-by-side source + rendered view with byte-span scroll sync.
    Split,
    /// Obsidian-style live preview: active block shows raw syntax, inactive blocks render cleanly.
    LivePreview,
}

impl EditorMode {
    /// All modes in default cycle order.
    pub const ALL: [EditorMode; 4] = [
        EditorMode::Read,
        EditorMode::Source,
        EditorMode::Split,
        EditorMode::LivePreview,
    ];

    /// Stable machine-readable snake_case identifier (matches serde & `spmdctl state`).
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            EditorMode::Read => "read",
            EditorMode::Source => "source",
            EditorMode::Split => "split",
            EditorMode::LivePreview => "live_preview",
        }
    }

    /// Human-readable display label (used in window title `<file>[*] [<Mode>] - SpanMD` and UI badges).
    #[must_use]
    pub const fn display_label(self) -> &'static str {
        match self {
            EditorMode::Read => "Read",
            EditorMode::Source => "Source",
            EditorMode::Split => "Split",
            EditorMode::LivePreview => "LivePreview",
        }
    }

    /// Cycle forward: `Read -> Source -> Split -> LivePreview -> Read`.
    #[must_use]
    pub const fn next_mode(self) -> Self {
        match self {
            EditorMode::Read => EditorMode::Source,
            EditorMode::Source => EditorMode::Split,
            EditorMode::Split => EditorMode::LivePreview,
            EditorMode::LivePreview => EditorMode::Read,
        }
    }

    /// Cycle backward: `Read -> LivePreview -> Split -> Source -> Read`.
    #[must_use]
    pub const fn prev_mode(self) -> Self {
        match self {
            EditorMode::Read => EditorMode::LivePreview,
            EditorMode::Source => EditorMode::Read,
            EditorMode::Split => EditorMode::Source,
            EditorMode::LivePreview => EditorMode::Split,
        }
    }

    /// Parse a mode string (accepts snake_case or display label, case-insensitive).
    #[must_use]
    pub fn from_str_id(s: &str) -> Option<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "read" => Some(EditorMode::Read),
            "source" => Some(EditorMode::Source),
            "split" => Some(EditorMode::Split),
            "live_preview" | "livepreview" | "live-preview" => Some(EditorMode::LivePreview),
            _ => None,
        }
    }

    /// Whether this mode allows direct text editing.
    #[must_use]
    pub const fn is_editable(self) -> bool {
        !matches!(self, EditorMode::Read)
    }
}

impl fmt::Display for EditorMode {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.display_label())
    }
}

impl FromStr for EditorMode {
    type Err = ParseEditorModeError;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Self::from_str_id(s).ok_or_else(|| ParseEditorModeError(s.to_string()))
    }
}

/// Error returned when parsing an unknown [`EditorMode`] identifier.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
#[error("unknown editor mode: `{0}`")]
pub struct ParseEditorModeError(pub String);
