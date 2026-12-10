use std::collections::HashMap;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use ignore::WalkBuilder;

use crate::WorkspaceFs;
use crate::error::{FsError, FsResult};
use crate::path::{
    find_repo_root, is_data_uri, is_external_uri, normalize_lexical, normalize_path,
    percent_decode, strip_file_scheme, strip_markdown_link_wrappers, strip_query_and_fragment,
};
use crate::types::{
    DirEntry, DocumentFile, FileMetadata, LineEnding, ListDirOptions, ResolvedAsset,
};
use crate::watch::{WatchHandle, spawn_local_watcher};

static ATOMIC_TMP_COUNTER: AtomicU64 = AtomicU64::new(0);

/// Local filesystem implementation of [`WorkspaceFs`] backed by native OS I/O,
/// `dunce` path normalization, `ignore` `.gitignore` walking, and `notify` (`inotify` on Linux).
///
/// All blocking disk operations execute off the caller's executor thread via `smol::unblock`.
#[derive(Debug, Default, Clone, Copy)]
pub struct LinuxLocalFs;

impl LinuxLocalFs {
    /// Creates a new [`LinuxLocalFs`] handle.
    pub const fn new() -> Self {
        Self
    }
}

#[async_trait]
impl WorkspaceFs for LinuxLocalFs {
    async fn normalize_path(&self, path: &Path) -> PathBuf {
        let path = path.to_path_buf();
        smol::unblock(move || normalize_path(&path)).await
    }

    async fn metadata(&self, path: &Path) -> FsResult<FileMetadata> {
        let path = path.to_path_buf();
        smol::unblock(move || {
            let norm = normalize_path(&path);
            let meta = std::fs::metadata(&norm).map_err(|e| FsError::from_io(&norm, e))?;
            Ok(FileMetadata {
                path: norm,
                is_dir: meta.is_dir(),
                is_file: meta.is_file(),
                len: meta.len(),
            })
        })
        .await
    }

    async fn read_document(&self, path: &Path) -> FsResult<DocumentFile> {
        let path = path.to_path_buf();
        smol::unblock(move || {
            let norm = normalize_path(&path);
            let bytes = std::fs::read(&norm).map_err(|e| FsError::from_io(&norm, e))?;
            let content = String::from_utf8(bytes).map_err(|source| FsError::InvalidUtf8 {
                path: norm.clone(),
                source,
            })?;
            let line_ending = LineEnding::detect(&content);
            Ok(DocumentFile {
                path: norm,
                content,
                line_ending,
            })
        })
        .await
    }

    async fn write_document(
        &self,
        path: &Path,
        content: &str,
        line_ending: LineEnding,
    ) -> FsResult<()> {
        let path = path.to_path_buf();
        let encoded = line_ending.apply(content).into_owned();
        smol::unblock(move || atomic_write_bytes(&path, encoded.as_bytes()).map(|_| ())).await
    }

    async fn read_bytes(&self, path: &Path) -> FsResult<Vec<u8>> {
        let path = path.to_path_buf();
        smol::unblock(move || {
            let norm = normalize_path(&path);
            std::fs::read(&norm).map_err(|e| FsError::from_io(&norm, e))
        })
        .await
    }

    async fn write_bytes(&self, path: &Path, bytes: &[u8]) -> FsResult<()> {
        let path = path.to_path_buf();
        let owned = bytes.to_vec();
        smol::unblock(move || atomic_write_bytes(&path, &owned).map(|_| ())).await
    }

    async fn save_pasted_image(
        &self,
        doc_path: &Path,
        png_bytes: &[u8],
    ) -> FsResult<(PathBuf, String)> {
        if png_bytes.is_empty() {
            return Err(FsError::InvalidPath(
                "cannot save empty pasted image payload".to_string(),
            ));
        }
        let doc_path = doc_path.to_path_buf();
        let owned = png_bytes.to_vec();
        smol::unblock(move || save_pasted_image_sync(&doc_path, &owned)).await
    }

    async fn list_dir_with_options(
        &self,
        root: &Path,
        options: ListDirOptions,
    ) -> FsResult<Vec<DirEntry>> {
        let root = root.to_path_buf();
        smol::unblock(move || list_dir_sync(&root, options)).await
    }

    async fn resolve_asset(&self, doc_path: &Path, raw_link: &str) -> FsResult<ResolvedAsset> {
        let doc_path = doc_path.to_path_buf();
        let raw_link = raw_link.to_string();
        smol::unblock(move || resolve_asset_sync(&doc_path, &raw_link)).await
    }

    async fn watch(&self, path: &Path) -> FsResult<WatchHandle> {
        let path = path.to_path_buf();
        smol::unblock(move || spawn_local_watcher(&path)).await
    }
}

fn save_pasted_image_sync(doc_path: &Path, png_bytes: &[u8]) -> FsResult<(PathBuf, String)> {
    let norm_doc = normalize_path(doc_path);
    let doc_dir = if norm_doc.is_dir() {
        norm_doc
    } else {
        norm_doc
            .parent()
            .ok_or_else(|| {
                FsError::InvalidPath(format!(
                    "cannot determine document directory for pasted image: {}",
                    norm_doc.display()
                ))
            })?
            .to_path_buf()
    };

    let assets_dir = doc_dir.join("assets");
    if !assets_dir.exists() {
        std::fs::create_dir_all(&assets_dir).map_err(|e| FsError::from_io(&assets_dir, e))?;
    }

    let ts_ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis();
    let short_hash = short_content_hash(png_bytes);

    let mut filename = format!("paste-{ts_ms}-{short_hash:08x}.png");
    let mut candidate = assets_dir.join(&filename);
    let mut suffix = 1u64;
    while candidate.exists() {
        filename = format!("paste-{ts_ms}-{short_hash:08x}-{suffix}.png");
        candidate = assets_dir.join(&filename);
        suffix += 1;
    }

    let abs_path = atomic_write_bytes(&candidate, png_bytes)?;
    let relative_link = format!("./assets/{filename}");
    Ok((abs_path, relative_link))
}

/// Deterministic 32-bit folded FNV-1a hash for concise pasted image filenames.
fn short_content_hash(bytes: &[u8]) -> u32 {
    const FNV_OFFSET: u64 = 0xcbf2_9ce4_8422_2325;
    const FNV_PRIME: u64 = 0x0100_0000_01b3;
    let mut hash = FNV_OFFSET;
    for &b in bytes {
        hash ^= u64::from(b);
        hash = hash.wrapping_mul(FNV_PRIME);
    }
    ((hash >> 32) ^ hash) as u32
}

fn atomic_write_bytes(path: &Path, bytes: &[u8]) -> FsResult<PathBuf> {
    let target = normalize_path(path);
    let parent = target.parent().ok_or_else(|| {
        FsError::InvalidPath(format!(
            "cannot write file without parent directory: {}",
            target.display()
        ))
    })?;

    if !parent.exists() {
        std::fs::create_dir_all(parent).map_err(|e| FsError::from_io(parent, e))?;
    }

    let existing_permissions = std::fs::metadata(&target).ok().map(|m| m.permissions());

    let seq = ATOMIC_TMP_COUNTER.fetch_add(1, Ordering::Relaxed);
    let pid = std::process::id();
    let tmp_name = format!(".spanmd-tmp-{pid}-{seq}");
    let tmp_path = parent.join(tmp_name);

    let write_res = (|| -> std::io::Result<()> {
        let mut file = std::fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&tmp_path)?;
        file.write_all(bytes)?;
        file.flush()?;
        if let Some(perms) = existing_permissions {
            let _ = file.set_permissions(perms);
        }
        drop(file);
        std::fs::rename(&tmp_path, &target)?;
        Ok(())
    })();

    if let Err(err) = write_res {
        let _ = std::fs::remove_file(&tmp_path);
        return Err(FsError::from_io(&target, err));
    }

    Ok(target)
}

fn list_dir_sync(root: &Path, options: ListDirOptions) -> FsResult<Vec<DirEntry>> {
    let norm_root = normalize_path(root);
    let meta = std::fs::metadata(&norm_root).map_err(|e| FsError::from_io(&norm_root, e))?;
    if !meta.is_dir() {
        return Err(FsError::InvalidPath(format!(
            "expected directory, got file: {}",
            norm_root.display()
        )));
    }
    // Fail fast if the workspace root itself is unreadable, while skipping
    // permission errors on nested subdirectories (e.g., systemd inaccessible dirs).
    let _ = std::fs::read_dir(&norm_root).map_err(|e| FsError::from_io(&norm_root, e))?;

    let mut children_map: HashMap<PathBuf, Vec<(PathBuf, String, bool)>> = HashMap::new();

    let mut builder = WalkBuilder::new(&norm_root);
    builder
        .standard_filters(true)
        .require_git(false)
        .follow_links(false)
        .max_depth(options.max_depth)
        .filter_entry(|entry| {
            if entry.depth() == 0 {
                return true;
            }
            let is_dir = entry.file_type().is_some_and(|ft| ft.is_dir());
            if is_dir
                && entry
                    .file_name()
                    .to_str()
                    .is_some_and(|name| matches!(name, ".git" | "node_modules" | "target"))
            {
                return false;
            }
            true
        });

    let walker = builder.build();
    let mut collected = 0usize;

    for result in walker {
        let entry = match result {
            Ok(entry) => entry,
            Err(err) => {
                tracing::warn!(
                    root = %norm_root.display(),
                    error = %err,
                    "skipping unreadable entry during workspace walk"
                );
                continue;
            }
        };
        if entry.depth() == 0 {
            continue;
        }

        if let Some(limit) = options.max_entries
            && collected >= limit
        {
            tracing::warn!(
                root = %norm_root.display(),
                max_entries = limit,
                "directory walk reached entry cap; truncating remaining entries"
            );
            break;
        }

        let entry_path = dunce::simplified(entry.path()).to_path_buf();
        let Some(parent) = entry_path.parent() else {
            continue;
        };
        let parent_key = dunce::simplified(parent).to_path_buf();
        let name = entry.file_name().to_string_lossy().into_owned();
        let is_dir = entry.file_type().is_some_and(|ft| ft.is_dir());

        children_map
            .entry(parent_key)
            .or_default()
            .push((entry_path, name, is_dir));
        collected += 1;
    }

    Ok(build_sorted_tree(&norm_root, &mut children_map))
}

fn build_sorted_tree(
    dir: &Path,
    children_map: &mut HashMap<PathBuf, Vec<(PathBuf, String, bool)>>,
) -> Vec<DirEntry> {
    let Some(mut raw_entries) = children_map.remove(dir) else {
        return Vec::new();
    };

    raw_entries.sort_by(|a, b| {
        b.2.cmp(&a.2)
            .then_with(|| a.1.to_lowercase().cmp(&b.1.to_lowercase()))
            .then_with(|| a.1.cmp(&b.1))
    });

    raw_entries
        .into_iter()
        .map(|(path, name, is_dir)| {
            let children = if is_dir {
                build_sorted_tree(&path, children_map)
            } else {
                Vec::new()
            };
            DirEntry {
                path,
                name,
                is_dir,
                children,
            }
        })
        .collect()
}

fn resolve_asset_sync(doc_path: &Path, raw_link: &str) -> FsResult<ResolvedAsset> {
    let unwrapped = strip_markdown_link_wrappers(raw_link);
    if is_data_uri(unwrapped) {
        return Ok(ResolvedAsset::DataUri(unwrapped.to_string()));
    }
    if is_external_uri(unwrapped) {
        return Ok(ResolvedAsset::External(unwrapped.to_string()));
    }

    let without_scheme = strip_file_scheme(unwrapped).unwrap_or(unwrapped);
    let cleaned = strip_query_and_fragment(without_scheme);
    if cleaned.is_empty() {
        return Ok(ResolvedAsset::External(unwrapped.to_string()));
    }

    let decoded = percent_decode(cleaned);
    let candidates: Vec<&str> = if decoded == cleaned {
        vec![cleaned]
    } else {
        vec![cleaned, decoded.as_str()]
    };

    let logical_doc = normalize_lexical(doc_path);
    let logical_dir = logical_doc
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| PathBuf::from("."));

    let canonical_doc = normalize_path(doc_path);
    let canonical_dir = canonical_doc
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| logical_dir.clone());

    for cand in &candidates {
        let cand_path = Path::new(cand);

        if cand_path.is_absolute() {
            if cand_path.exists() {
                return Ok(ResolvedAsset::Local(normalize_path(cand_path)));
            }

            // Markdown wikis/docs often use `/assets/...` relative to the repository root.
            if let Some(rel_from_root) = cand.strip_prefix('/') {
                for base in [&logical_dir, &canonical_dir] {
                    if let Some(repo_root) = find_repo_root(base) {
                        let repo_candidate = repo_root.join(rel_from_root);
                        if repo_candidate.exists() {
                            return Ok(ResolvedAsset::Local(normalize_path(&repo_candidate)));
                        }
                    }
                }
            }
        } else {
            let logical_candidate = logical_dir.join(cand_path);
            if logical_candidate.exists() {
                return Ok(ResolvedAsset::Local(normalize_path(&logical_candidate)));
            }

            if canonical_dir != logical_dir {
                let canonical_candidate = canonical_dir.join(cand_path);
                if canonical_candidate.exists() {
                    return Ok(ResolvedAsset::Local(normalize_path(&canonical_candidate)));
                }
            }
        }
    }

    // Target does not exist yet on disk — return a clean normalized path for the preferred candidate.
    let preferred = Path::new(decoded.as_str());
    let fallback = if preferred.is_absolute() {
        normalize_path(preferred)
    } else {
        normalize_path(&logical_dir.join(preferred))
    };

    Ok(ResolvedAsset::Local(fallback))
}
