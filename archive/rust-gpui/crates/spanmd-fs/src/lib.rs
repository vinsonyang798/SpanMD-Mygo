//! SpanMD cross-platform virtual filesystem (`WorkspaceFs`).
//!
//! All disk I/O, `.gitignore`-pruned workspace traversal, line-ending preservation,
//! asset path resolution, and file watching in SpanMD flow through [`WorkspaceFs`]
//! so UI crates (`spanmd-app`) never invoke `std::fs` directly.

mod error;
mod local;
mod path;
mod types;
mod watch;

use std::path::{Path, PathBuf};
use std::sync::Arc;

use async_trait::async_trait;

pub use error::{FsError, FsResult};
pub use local::LinuxLocalFs;
pub use path::{normalize_lexical, parse_wsl_unc_root};
pub use types::{
    DirEntry, DocumentFile, FileMetadata, LineEnding, ListDirOptions, ResolvedAsset, WatchEvent,
    WatchEventKind,
};
pub use watch::{WatchGuard, WatchHandle};

/// Default local filesystem adapter for the current platform.
pub type LocalFs = LinuxLocalFs;

/// Constructs a shared default [`WorkspaceFs`] instance.
pub fn local_fs() -> Arc<dyn WorkspaceFs> {
    Arc::new(LocalFs::new())
}

/// Cross-platform asynchronous virtual filesystem abstraction for SpanMD.
///
/// Designed for execution on GPUI's background executor (`cx.background_executor()`)
/// with zero GPUI dependency and a clean plug-in path for Windows/WSL2 (`WinUncWslFs`).
#[async_trait]
pub trait WorkspaceFs: Send + Sync + 'static {
    /// Asynchronously normalizes a path via `dunce` (canonicalizing when present and stripping
    /// `\\?\UNC\` prefixes) without blocking the caller's thread.
    async fn normalize_path(&self, path: &Path) -> PathBuf;

    /// Fetches lightweight metadata (file/directory kind and byte length) for `path`.
    async fn metadata(&self, path: &Path) -> FsResult<FileMetadata>;

    /// Reads a UTF-8 Markdown document, normalizes its path, and detects its original [`LineEnding`].
    async fn read_document(&self, path: &Path) -> FsResult<DocumentFile>;

    /// Atomically writes `content` to `path`, preserving `line_ending` verbatim without
    /// corrupting untouched lines or duplicating `\r`.
    async fn write_document(
        &self,
        path: &Path,
        content: &str,
        line_ending: LineEnding,
    ) -> FsResult<()>;

    /// Reads raw bytes asynchronously (e.g., local images or binary assets).
    async fn read_bytes(&self, path: &Path) -> FsResult<Vec<u8>>;

    /// Atomically writes raw bytes (creating missing parent directories via temp file + rename).
    async fn write_bytes(&self, path: &Path, bytes: &[u8]) -> FsResult<()>;

    /// Saves pasted PNG bytes into `<doc_dir>/assets/` with a unique filename
    /// (`paste-<timestamp>-<short_hash>.png`), creating `assets/` if needed.
    ///
    /// Returns `(normalized_abs_path, "./assets/<filename>.png")`.
    async fn save_pasted_image(
        &self,
        doc_path: &Path,
        png_bytes: &[u8],
    ) -> FsResult<(PathBuf, String)>;

    /// Lists a workspace directory tree respecting `.gitignore` (and pruning `.git`,
    /// `node_modules`, `target`), bounded by [`ListDirOptions::default`] and sorted
    /// deterministically with directories first followed by files alphabetically.
    async fn list_dir(&self, root: &Path) -> FsResult<Vec<DirEntry>> {
        self.list_dir_with_options(root, ListDirOptions::default())
            .await
    }

    /// Lists a workspace directory tree with explicit depth and entry-count bounds.
    async fn list_dir_with_options(
        &self,
        root: &Path,
        options: ListDirOptions,
    ) -> FsResult<Vec<DirEntry>>;

    /// Resolves a Markdown image or asset link relative to `doc_path`.
    ///
    /// Inline `data:` URIs return [`ResolvedAsset::DataUri`]. External or fragment-only
    /// URIs (`http://`, `https://`, `mailto:`, `#anchor`) return [`ResolvedAsset::External`].
    /// Local relative, repo-root, and symlinked paths return [`ResolvedAsset::Local`].
    async fn resolve_asset(&self, doc_path: &Path, raw_link: &str) -> FsResult<ResolvedAsset>;

    /// Subscribes to external modification events for a file or directory.
    ///
    /// Single-file watches reliably detect both in-place writes and atomic save/rename
    /// patterns used by editors such as Vim and Git.
    async fn watch(&self, path: &Path) -> FsResult<WatchHandle>;
}
