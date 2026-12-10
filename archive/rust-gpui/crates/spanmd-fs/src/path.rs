use std::path::{Component, Path, PathBuf};

/// Normalizes a path using `dunce` so Windows extended-length prefixes (`\\?\UNC\`)
/// are stripped and existing paths resolve symlinks cleanly.
///
/// When `path` does not yet exist on disk, canonicalizes its deepest existing ancestor
/// (if any) and lexically normalizes the remaining components.
pub fn normalize_path(path: &Path) -> PathBuf {
    if let Ok(canonical) = dunce::canonicalize(path) {
        return canonical;
    }

    let simplified = dunce::simplified(path);
    let lexical = normalize_lexical(simplified);

    // Try canonicalizing the deepest existing ancestor so symlinks like `/var -> /private/var`
    // or temp dirs resolve consistently even before a file is created.
    let mut tail: Vec<std::ffi::OsString> = Vec::new();
    let mut current = lexical.as_path();
    while let Some(parent) = current.parent() {
        if let Some(name) = current.file_name() {
            tail.push(name.to_os_string());
        }
        if parent.as_os_str().is_empty() {
            break;
        }
        if let Ok(canon_parent) = dunce::canonicalize(parent) {
            let mut result = canon_parent;
            for part in tail.into_iter().rev() {
                result.push(part);
            }
            return dunce::simplified(&result).to_path_buf();
        }
        current = parent;
    }

    lexical
}

/// Normalizes a path lexically (resolving `.` and `..` without touching the filesystem)
/// and simplifies it with `dunce`.
pub fn normalize_lexical(path: &Path) -> PathBuf {
    let simplified = dunce::simplified(path);
    let mut out = PathBuf::new();

    for comp in simplified.components() {
        match comp {
            Component::CurDir => {}
            Component::ParentDir => {
                if !matches!(
                    out.components().next_back(),
                    None | Some(Component::RootDir | Component::Prefix(_) | Component::ParentDir)
                ) {
                    out.pop();
                } else if !out.has_root() {
                    out.push(comp.as_os_str());
                }
            }
            Component::Normal(part) => out.push(part),
            Component::RootDir => out.push(comp.as_os_str()),
            Component::Prefix(prefix) => out.push(prefix.as_os_str()),
        }
    }

    if out.as_os_str().is_empty() {
        PathBuf::from(".")
    } else {
        dunce::simplified(&out).to_path_buf()
    }
}

/// Returns `true` if `link` is an inline `data:` URI (case-insensitive).
pub fn is_data_uri(link: &str) -> bool {
    let trimmed = link.trim();
    trimmed.len() >= 5 && trimmed[..5].eq_ignore_ascii_case("data:")
}

/// Returns `true` if `link` is an external or fragment-only URI that should not
/// be resolved against the local filesystem.
pub fn is_external_uri(link: &str) -> bool {
    let trimmed = link.trim();
    if trimmed.is_empty() || trimmed.starts_with('#') {
        return true;
    }

    let lower = trimmed.to_ascii_lowercase();
    const EXTERNAL_PREFIXES: &[&str] = &[
        "http://",
        "https://",
        "mailto:",
        "tel:",
        "ftp://",
        "ftps://",
        "blob:",
        "about:",
        "javascript:",
    ];

    EXTERNAL_PREFIXES.iter().any(|p| lower.starts_with(p))
}

/// Strips optional Markdown angle brackets (`<...>`) and surrounding whitespace.
pub fn strip_markdown_link_wrappers(raw_link: &str) -> &str {
    let trimmed = raw_link.trim();
    trimmed
        .strip_prefix('<')
        .and_then(|s| s.strip_suffix('>'))
        .map(str::trim)
        .unwrap_or(trimmed)
}

/// Strips a `file://` or `file://localhost` scheme prefix if present.
pub fn strip_file_scheme(link: &str) -> Option<&str> {
    let bytes = link.as_bytes();
    if bytes.len() < 7 || !link[..7].eq_ignore_ascii_case("file://") {
        return None;
    }
    let rest = &link[7..];
    if rest.len() >= 9 && rest[..9].eq_ignore_ascii_case("localhost") {
        let after = &rest[9..];
        if after.starts_with('/') {
            return Some(after);
        }
    }
    Some(rest)
}

/// Strips `#fragment` and `?query` suffixes from a local link string.
pub fn strip_query_and_fragment(link: &str) -> &str {
    let without_frag = link.split('#').next().unwrap_or(link);
    without_frag.split('?').next().unwrap_or(without_frag)
}

/// Decodes `%XX` UTF-8 percent-encoded sequences in a local link path.
pub fn percent_decode(input: &str) -> String {
    let bytes = input.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;

    while i < bytes.len() {
        if bytes[i] == b'%'
            && i + 2 < bytes.len()
            && let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2]))
        {
            out.push((hi << 4) | lo);
            i += 3;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }

    String::from_utf8(out).unwrap_or_else(|_| input.to_string())
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

/// Parses a Windows WSL2 UNC path (`\\wsl.localhost\<Distro>\...` or `\\wsl$\<Distro>\...`),
/// returning `(unc_root, distro_name)` so `WinUncWslFs` can remap `/`-rooted Markdown assets
/// and switch `notify` watchers to `PollWatcher`.
pub fn parse_wsl_unc_root(raw: &str) -> Option<(String, String)> {
    let rest = raw
        .strip_prefix(r"\\?\UNC\")
        .or_else(|| raw.strip_prefix(r"\\"))?;

    let mut parts = rest.split(['\\', '/']);
    let host = parts.next()?;
    if !host.eq_ignore_ascii_case("wsl.localhost") && !host.eq_ignore_ascii_case("wsl$") {
        return None;
    }
    let distro = parts.next()?;
    if distro.is_empty() {
        return None;
    }

    let root = format!(r"\\{host}\{distro}");
    Some((root, distro.to_string()))
}

/// Finds the nearest enclosing repository root (directory containing `.git`) starting at `dir`.
pub fn find_repo_root(dir: &Path) -> Option<PathBuf> {
    let mut cur = Some(dir);
    while let Some(p) = cur {
        if p.join(".git").exists() {
            return Some(dunce::simplified(p).to_path_buf());
        }
        cur = p.parent();
    }
    None
}
