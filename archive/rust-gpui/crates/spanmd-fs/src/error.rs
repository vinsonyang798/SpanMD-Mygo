use std::path::PathBuf;
use thiserror::Error;

/// Error type returned by [`crate::WorkspaceFs`] operations.
#[derive(Debug, Error)]
pub enum FsError {
    #[error("path not found: {0}")]
    NotFound(PathBuf),

    #[error("invalid path: {0}")]
    InvalidPath(String),

    #[error("I/O error at {path}: {source}")]
    Io {
        path: PathBuf,
        #[source]
        source: std::io::Error,
    },

    #[error("file is not valid UTF-8 at {path}: {source}")]
    InvalidUtf8 {
        path: PathBuf,
        #[source]
        source: std::string::FromUtf8Error,
    },

    #[error("directory walk error: {0}")]
    Walk(String),

    #[error("filesystem watch error: {0}")]
    Watch(#[from] notify::Error),
}

impl FsError {
    pub(crate) fn from_io(path: impl Into<PathBuf>, source: std::io::Error) -> Self {
        let path = path.into();
        if source.kind() == std::io::ErrorKind::NotFound {
            Self::NotFound(path)
        } else {
            Self::Io { path, source }
        }
    }
}

/// Convenience result alias for filesystem operations.
pub type FsResult<T> = Result<T, FsError>;
