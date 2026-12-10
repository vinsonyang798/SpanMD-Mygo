use std::borrow::Cow;
use std::fmt;
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

/// Line-ending convention detected from or applied to a Markdown document.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub enum LineEnding {
    /// Unix line feed (`\n`).
    #[default]
    #[serde(rename = "LF")]
    Lf,
    /// Windows carriage return + line feed (`\r\n`).
    #[serde(rename = "CRLF")]
    Crlf,
}

impl LineEnding {
    /// Returns `"LF"` or `"CRLF"`, matching `AppStateSnapshot::line_ending`.
    pub const fn as_str(&self) -> &'static str {
        match self {
            Self::Lf => "LF",
            Self::Crlf => "CRLF",
        }
    }

    /// Returns the raw newline sequence (`"\n"` or `"\r\n"`).
    pub const fn newline(&self) -> &'static str {
        match self {
            Self::Lf => "\n",
            Self::Crlf => "\r\n",
        }
    }

    /// Detects the dominant line-ending style of `text`.
    ///
    /// Defaults to [`LineEnding::Lf`] when `text` contains no newlines.
    pub fn detect(text: &str) -> Self {
        let bytes = text.as_bytes();
        let mut crlf_count = 0usize;
        let mut lf_count = 0usize;

        let mut i = 0;
        while i < bytes.len() {
            if bytes[i] == b'\n' {
                if i > 0 && bytes[i - 1] == b'\r' {
                    crlf_count += 1;
                } else {
                    lf_count += 1;
                }
            }
            i += 1;
        }

        if crlf_count > 0 && crlf_count >= lf_count {
            Self::Crlf
        } else {
            Self::Lf
        }
    }

    /// Normalizes all `\r\n` sequences in `content` to `\n`, borrowing when unchanged.
    pub fn normalize_lf(content: &str) -> Cow<'_, str> {
        if !content.contains("\r\n") {
            return Cow::Borrowed(content);
        }
        Cow::Owned(content.replace("\r\n", "\n"))
    }

    /// Converts line endings in `content` to match `self` without duplicating `\r`
    /// or modifying untouched content when already compliant.
    pub fn apply<'a>(&self, content: &'a str) -> Cow<'a, str> {
        match self {
            Self::Lf => Self::normalize_lf(content),
            Self::Crlf => {
                let bytes = content.as_bytes();
                let needs_change = bytes
                    .iter()
                    .enumerate()
                    .any(|(i, &b)| b == b'\n' && (i == 0 || bytes[i - 1] != b'\r'));
                if !needs_change {
                    return Cow::Borrowed(content);
                }

                let mut out = String::with_capacity(content.len() + 32);
                let mut prev_cr = false;
                for ch in content.chars() {
                    if ch == '\n' && !prev_cr {
                        out.push('\r');
                    }
                    out.push(ch);
                    prev_cr = ch == '\r';
                }
                Cow::Owned(out)
            }
        }
    }
}

impl fmt::Display for LineEnding {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// A Markdown document loaded from disk with its normalized path and detected line ending.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DocumentFile {
    pub path: PathBuf,
    pub content: String,
    pub line_ending: LineEnding,
}

/// A `.gitignore`-pruned workspace directory entry.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DirEntry {
    pub path: PathBuf,
    pub name: String,
    pub is_dir: bool,
    pub children: Vec<DirEntry>,
}

/// Bounds applied to workspace directory traversal to prevent unbounded walks.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct ListDirOptions {
    /// Maximum directory depth relative to `root` (`None` means unbounded).
    pub max_depth: Option<usize>,
    /// Maximum total entries collected across the walk (`None` means unbounded).
    pub max_entries: Option<usize>,
}

impl ListDirOptions {
    /// Safe default traversal depth for workspace trees.
    pub const DEFAULT_MAX_DEPTH: usize = 6;
    /// Safe default total entry cap for workspace trees.
    pub const DEFAULT_MAX_ENTRIES: usize = 5_000;

    /// Creates bounded directory listing options with explicit depth and entry caps.
    pub const fn bounded(max_depth: usize, max_entries: usize) -> Self {
        Self {
            max_depth: Some(max_depth),
            max_entries: Some(max_entries),
        }
    }

    /// Shallow preset suited for listing a single opened file's parent directory
    /// without scanning an entire home directory or mount point.
    pub const fn single_file_parent() -> Self {
        Self {
            max_depth: Some(2),
            max_entries: Some(500),
        }
    }
}

impl Default for ListDirOptions {
    fn default() -> Self {
        Self {
            max_depth: Some(Self::DEFAULT_MAX_DEPTH),
            max_entries: Some(Self::DEFAULT_MAX_ENTRIES),
        }
    }
}

/// Lightweight metadata for a path inspected via [`crate::WorkspaceFs`].
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FileMetadata {
    pub path: PathBuf,
    pub is_dir: bool,
    pub is_file: bool,
    pub len: u64,
}

/// Result of resolving a Markdown image or asset link.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum ResolvedAsset {
    /// A normalized local filesystem path (with symlinks resolved when the target exists).
    Local(PathBuf),
    /// An inline `data:` URI (e.g., `data:image/png;base64,...`) ready for direct decoding.
    DataUri(String),
    /// An external or fragment-only reference (e.g., `https://...`, `mailto:...`, `#id`).
    External(String),
}

impl ResolvedAsset {
    /// Returns the resolved local path if this asset is local.
    pub fn as_local(&self) -> Option<&Path> {
        match self {
            Self::Local(path) => Some(path.as_path()),
            Self::DataUri(_) | Self::External(_) => None,
        }
    }

    /// Consumes `self` and returns the local [`PathBuf`] if local.
    pub fn into_local(self) -> Option<PathBuf> {
        match self {
            Self::Local(path) => Some(path),
            Self::DataUri(_) | Self::External(_) => None,
        }
    }

    /// Returns the raw `data:` URI string if this asset is an inline data URI.
    pub fn as_data_uri(&self) -> Option<&str> {
        match self {
            Self::DataUri(uri) => Some(uri.as_str()),
            Self::Local(_) | Self::External(_) => None,
        }
    }

    /// Returns `true` if this asset is an inline `data:` URI.
    pub fn is_data_uri(&self) -> bool {
        matches!(self, Self::DataUri(_))
    }

    /// Returns `true` if this asset is an external or fragment URI rather than local or inline data.
    pub fn is_external(&self) -> bool {
        matches!(self, Self::External(_))
    }
}

/// Classification of a filesystem change notification.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum WatchEventKind {
    Created,
    Modified,
    Removed,
}

/// A filesystem change notification emitted by [`crate::WatchHandle`].
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct WatchEvent {
    pub path: PathBuf,
    pub kind: WatchEventKind,
}
