use std::ffi::OsString;
use std::path::{Path, PathBuf};

use notify::event::{AccessKind, AccessMode, ModifyKind, RenameMode};
use notify::{Config, Event, EventKind, RecommendedWatcher, RecursiveMode, Watcher};

use crate::error::{FsError, FsResult};
use crate::path::normalize_path;
use crate::types::{WatchEvent, WatchEventKind};

const WATCH_CHANNEL_CAPACITY: usize = 256;

/// Keeps an active OS filesystem watcher alive until dropped.
pub struct WatchGuard {
    _watcher: Box<dyn Watcher + Send>,
    watched_path: PathBuf,
    tx: smol::channel::Sender<WatchEvent>,
}

impl Drop for WatchGuard {
    fn drop(&mut self) {
        self.tx.close();
    }
}

impl std::fmt::Debug for WatchGuard {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("WatchGuard")
            .field("watched_path", &self.watched_path)
            .finish_non_exhaustive()
    }
}

impl WatchGuard {
    /// Returns the normalized path being watched.
    pub fn watched_path(&self) -> &Path {
        &self.watched_path
    }
}

/// Active filesystem watch handle combining a lifetime guard and an async event channel.
///
/// Dropping this handle stops the underlying OS watcher and closes the channel.
/// Call [`WatchHandle::into_parts`] to keep the [`WatchGuard`] on a view/state struct
/// while moving the [`smol::channel::Receiver`] into a background task.
pub struct WatchHandle {
    guard: WatchGuard,
    receiver: smol::channel::Receiver<WatchEvent>,
}

impl std::fmt::Debug for WatchHandle {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("WatchHandle")
            .field("watched_path", &self.guard.watched_path)
            .finish_non_exhaustive()
    }
}

impl WatchHandle {
    /// Awaits the next filesystem change event, or returns `None` if the watcher closed.
    pub async fn next_event(&self) -> Option<WatchEvent> {
        self.receiver.recv().await.ok()
    }

    /// Attempts to receive a queued event without blocking.
    pub fn try_next_event(&self) -> Option<WatchEvent> {
        self.receiver.try_recv().ok()
    }

    /// Borrows the underlying `smol::channel::Receiver`.
    pub fn receiver(&self) -> &smol::channel::Receiver<WatchEvent> {
        &self.receiver
    }

    /// Returns the normalized path being watched.
    pub fn watched_path(&self) -> &Path {
        self.guard.watched_path()
    }

    /// Splits this handle into a lifetime [`WatchGuard`] and the event receiver.
    pub fn into_parts(self) -> (WatchGuard, smol::channel::Receiver<WatchEvent>) {
        (self.guard, self.receiver)
    }
}

/// Starts a native `notify` watcher for either a single file or a directory.
///
/// For single files, watches the parent directory non-recursively and filters events
/// by target file name so atomic save/rename workflows (e.g., Vim, Git, temp+rename)
/// emit notifications reliably without losing the watched inode.
pub fn spawn_local_watcher(path: &Path) -> FsResult<WatchHandle> {
    let target_path = normalize_path(path);
    let metadata = std::fs::metadata(&target_path).map_err(|e| FsError::from_io(&target_path, e))?;
    let is_dir = metadata.is_dir();

    let (watch_root, recursive_mode, target_file_name): (PathBuf, RecursiveMode, Option<OsString>) =
        if is_dir {
            (target_path.clone(), RecursiveMode::Recursive, None)
        } else {
            let parent = target_path.parent().ok_or_else(|| {
                FsError::InvalidPath(format!(
                    "cannot watch file without parent directory: {}",
                    target_path.display()
                ))
            })?;
            let file_name = target_path.file_name().ok_or_else(|| {
                FsError::InvalidPath(format!(
                    "cannot determine file name to watch: {}",
                    target_path.display()
                ))
            })?;
            (
                parent.to_path_buf(),
                RecursiveMode::NonRecursive,
                Some(file_name.to_os_string()),
            )
        };

    let (tx, rx) = smol::channel::bounded(WATCH_CHANNEL_CAPACITY);
    let tx_cb = tx.clone();
    let target_for_cb = target_path.clone();

    let mut watcher = RecommendedWatcher::new(
        move |res: notify::Result<Event>| match res {
            Ok(event) => {
                if let Some(ref wanted_name) = target_file_name {
                    let matches_target = event.paths.iter().any(|p| {
                        p == &target_for_cb || p.file_name() == Some(wanted_name.as_os_str())
                    });
                    if !matches_target {
                        return;
                    }
                    if let Some(kind) = classify_event_kind(&event.kind, Some(&target_for_cb)) {
                        let _ = tx_cb.try_send(WatchEvent {
                            path: target_for_cb.clone(),
                            kind,
                        });
                    }
                } else {
                    for p in &event.paths {
                        if should_skip_dir_watch_path(p) {
                            continue;
                        }
                        if let Some(kind) = classify_event_kind(&event.kind, Some(p)) {
                            let _ = tx_cb.try_send(WatchEvent {
                                path: dunce::simplified(p).to_path_buf(),
                                kind,
                            });
                        }
                    }
                }
            }
            Err(err) => {
                tracing::warn!(error = %err, path = %target_for_cb.display(), "filesystem watcher error");
            }
        },
        Config::default(),
    )?;

    watcher.watch(&watch_root, recursive_mode)?;

    Ok(WatchHandle {
        guard: WatchGuard {
            _watcher: Box::new(watcher),
            watched_path: target_path,
            tx,
        },
        receiver: rx,
    })
}

fn classify_event_kind(kind: &EventKind, target_path: Option<&Path>) -> Option<WatchEventKind> {
    match kind {
        EventKind::Create(_) => Some(WatchEventKind::Created),
        EventKind::Remove(_) => Some(WatchEventKind::Removed),
        EventKind::Modify(ModifyKind::Metadata(_)) => None,
        EventKind::Modify(ModifyKind::Name(RenameMode::From)) => {
            if target_path.is_some_and(|p| !p.exists()) {
                Some(WatchEventKind::Removed)
            } else {
                Some(WatchEventKind::Modified)
            }
        }
        EventKind::Modify(_) => Some(WatchEventKind::Modified),
        EventKind::Access(AccessKind::Close(AccessMode::Write)) => Some(WatchEventKind::Modified),
        EventKind::Access(_) => None,
        EventKind::Any | EventKind::Other => Some(WatchEventKind::Modified),
    }
}

fn should_skip_dir_watch_path(path: &Path) -> bool {
    path.components().any(|c| {
        c.as_os_str()
            .to_str()
            .is_some_and(|name| matches!(name, ".git" | "node_modules" | "target"))
    })
}
