use std::borrow::Cow;
use std::path::Path;
use std::time::Duration;

use futures_lite::future::or;
use spanmd_fs::{
    DirEntry, FsError, LineEnding, LinuxLocalFs, ListDirOptions, LocalFs, ResolvedAsset,
    WatchEvent, WatchEventKind, WorkspaceFs, local_fs, parse_wsl_unc_root,
};
use tempfile::TempDir;

async fn recv_with_timeout(
    rx: &smol::channel::Receiver<WatchEvent>,
    timeout: Duration,
) -> Option<WatchEvent> {
    or(
        async { rx.recv().await.ok() },
        async {
            smol::Timer::after(timeout).await;
            None
        },
    )
    .await
}

#[test]
fn line_ending_detect_and_apply_fidelity() {
    assert_eq!(LineEnding::detect(""), LineEnding::Lf);
    assert_eq!(LineEnding::detect("single line"), LineEnding::Lf);
    assert_eq!(LineEnding::detect("a\nb\nc\n"), LineEnding::Lf);
    assert_eq!(LineEnding::detect("a\r\nb\r\nc\r\n"), LineEnding::Crlf);
    assert_eq!(LineEnding::detect("a\r\nb\nc\r\n"), LineEnding::Crlf);
    assert_eq!(LineEnding::detect("a\nb\r\nc\n"), LineEnding::Lf);

    assert_eq!(LineEnding::Lf.as_str(), "LF");
    assert_eq!(LineEnding::Crlf.as_str(), "CRLF");
    assert_eq!(LineEnding::Lf.to_string(), "LF");
    assert_eq!(LineEnding::Crlf.to_string(), "CRLF");

    // Zero-copy borrow when already matching.
    let lf_text = "# 标题\n正文 **bold** `code`\n";
    assert!(matches!(LineEnding::Lf.apply(lf_text), Cow::Borrowed(_)));
    assert_eq!(LineEnding::Lf.apply(lf_text), lf_text);

    let crlf_text = "# 标题\r\n正文 **bold** `code`\r\n";
    assert!(matches!(
        LineEnding::Crlf.apply(crlf_text),
        Cow::Borrowed(_)
    ));
    assert_eq!(LineEnding::Crlf.apply(crlf_text), crlf_text);

    // Converting mixed/LF into CRLF never produces \r\r\n and never appends trailing newlines.
    let mixed = "line1\r\nline2\nline3";
    assert_eq!(LineEnding::Crlf.apply(mixed), "line1\r\nline2\r\nline3");
    assert_eq!(LineEnding::Lf.apply(mixed), "line1\nline2\nline3");
    assert_eq!(LineEnding::Crlf.apply("no newline"), "no newline");

    // Lone `\r` (without following `\n`) is left untouched consistently by both Lf and Crlf.
    let lone_cr = "a\rb\nc\r\nd";
    assert_eq!(LineEnding::Lf.apply(lone_cr), "a\rb\nc\nd");
    assert_eq!(LineEnding::Crlf.apply(lone_cr), "a\rb\r\nc\r\nd");

    // Serde JSON casing matches `spanmd-core` and `AppStateSnapshot` ("LF" / "CRLF").
    assert_eq!(serde_json::to_string(&LineEnding::Lf).unwrap(), "\"LF\"");
    assert_eq!(
        serde_json::to_string(&LineEnding::Crlf).unwrap(),
        "\"CRLF\""
    );
    assert_eq!(
        serde_json::from_str::<LineEnding>("\"LF\"").unwrap(),
        LineEnding::Lf
    );
    assert_eq!(
        serde_json::from_str::<LineEnding>("\"CRLF\"").unwrap(),
        LineEnding::Crlf
    );
}

#[test]
fn parse_wsl_unc_roots() {
    assert_eq!(
        parse_wsl_unc_root(r"\\wsl.localhost\Ubuntu\home\yang\README.md"),
        Some((r"\\wsl.localhost\Ubuntu".to_string(), "Ubuntu".to_string()))
    );
    assert_eq!(
        parse_wsl_unc_root(r"\\?\UNC\wsl.localhost\Arch\docs\spec.md"),
        Some((r"\\wsl.localhost\Arch".to_string(), "Arch".to_string()))
    );
    assert_eq!(
        parse_wsl_unc_root(r"\\wsl$\Ubuntu-24.04\home\dev\notes.md"),
        Some((
            r"\\wsl$\Ubuntu-24.04".to_string(),
            "Ubuntu-24.04".to_string()
        ))
    );
    assert_eq!(parse_wsl_unc_root(r"C:\Users\dev\README.md"), None);
    assert_eq!(parse_wsl_unc_root("/home/yang/README.md"), None);
}

#[test]
fn read_write_lf_and_crlf_roundtrip() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = LinuxLocalFs::new();

        // LF round-trip with CJK, GFM table, math, and custom HTML comments.
        let lf_path = tmp.path().join("lf_doc.md");
        let lf_original = "# SpanMD 中文文档\n\n| Col A | Col B |\n| :--- | :--- |\n| 1 | $E=mc^2$ |\n\n<!-- untouched -->\n";
        std::fs::write(&lf_path, lf_original.as_bytes()).unwrap();

        let doc = fs.read_document(&lf_path).await.unwrap();
        assert_eq!(doc.line_ending, LineEnding::Lf);
        assert_eq!(doc.content, lf_original);

        fs.write_document(&lf_path, &doc.content, doc.line_ending)
            .await
            .unwrap();
        let disk_lf = std::fs::read(&lf_path).unwrap();
        assert_eq!(disk_lf, lf_original.as_bytes());

        // CRLF round-trip preserving exact bytes, including when editor submits LF-normalized text.
        let crlf_path = tmp.path().join("crlf_doc.md");
        let crlf_original = "# Windows Doc\r\n\r\nLine one\r\nLine two\r\n";
        std::fs::write(&crlf_path, crlf_original.as_bytes()).unwrap();

        let doc = fs.read_document(&crlf_path).await.unwrap();
        assert_eq!(doc.line_ending, LineEnding::Crlf);
        assert_eq!(doc.content, crlf_original);

        // Write raw CRLF content back -> exact 0-byte diff.
        fs.write_document(&crlf_path, &doc.content, doc.line_ending)
            .await
            .unwrap();
        assert_eq!(std::fs::read(&crlf_path).unwrap(), crlf_original.as_bytes());

        // Write LF-normalized string with LineEnding::Crlf -> still exact CRLF on disk.
        let lf_normalized = "# Windows Doc\n\nLine one\nLine two\n";
        fs.write_document(&crlf_path, lf_normalized, LineEnding::Crlf)
            .await
            .unwrap();
        assert_eq!(std::fs::read(&crlf_path).unwrap(), crlf_original.as_bytes());

        // Single-line edit leaves untouched lines byte-for-byte identical and leaves no temp files.
        let crlf_edited = "# Windows Doc\r\n\r\nLine one (edited)\nLine two\r\n";
        fs.write_document(&crlf_path, crlf_edited, LineEnding::Crlf)
            .await
            .unwrap();
        let expected_edited = "# Windows Doc\r\n\r\nLine one (edited)\r\nLine two\r\n";
        assert_eq!(
            std::fs::read(&crlf_path).unwrap(),
            expected_edited.as_bytes()
        );
        let leftovers: Vec<_> = std::fs::read_dir(tmp.path())
            .unwrap()
            .filter_map(Result::ok)
            .filter(|e| e.file_name().to_string_lossy().starts_with(".spanmd-tmp-"))
            .collect();
        assert!(leftovers.is_empty(), "leftover temp files: {leftovers:?}");

        // Missing file & invalid UTF-8 errors.
        let missing = tmp.path().join("nope.md");
        assert!(matches!(
            fs.read_document(&missing).await,
            Err(FsError::NotFound(_))
        ));

        let invalid_utf8 = tmp.path().join("binary.md");
        std::fs::write(&invalid_utf8, [0xff, 0xfe, 0x00, 0x80]).unwrap();
        assert!(matches!(
            fs.read_document(&invalid_utf8).await,
            Err(FsError::InvalidUtf8 { .. })
        ));
    });
}

#[test]
fn read_write_bytes_and_metadata() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = local_fs();

        let asset_path = tmp.path().join("nested").join("assets").join("clip.png");
        let payload = b"\x89PNG\r\n\x1a\nfake-image-bytes";
        fs.write_bytes(&asset_path, payload).await.unwrap();
        assert!(asset_path.exists());

        let norm_asset = fs.normalize_path(&asset_path).await;
        let loaded = fs.read_bytes(&norm_asset).await.unwrap();
        assert_eq!(loaded, payload);

        // Overwriting atomically replaces content without leaving temp files behind.
        let payload_v2 = b"\x89PNG\r\n\x1a\nupdated-image-bytes";
        fs.write_bytes(&asset_path, payload_v2).await.unwrap();
        assert_eq!(fs.read_bytes(&norm_asset).await.unwrap(), payload_v2);
        let leftovers: Vec<_> = std::fs::read_dir(asset_path.parent().unwrap())
            .unwrap()
            .filter_map(Result::ok)
            .filter(|e| e.file_name().to_string_lossy().starts_with(".spanmd-tmp-"))
            .collect();
        assert!(leftovers.is_empty(), "leftover temp files: {leftovers:?}");

        let file_meta = fs.metadata(&norm_asset).await.unwrap();
        assert!(file_meta.is_file);
        assert!(!file_meta.is_dir);
        assert_eq!(file_meta.len, payload_v2.len() as u64);

        let dir_meta = fs.metadata(tmp.path()).await.unwrap();
        assert!(dir_meta.is_dir);
        assert!(!dir_meta.is_file);
    });
}

#[test]
fn save_pasted_image_creates_assets_dir_unique_names_and_valid_png() {
    // Valid 1x1 transparent PNG payload.
    const TINY_PNG: &[u8] = &[
        0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44,
        0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F,
        0x15, 0xC4, 0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x60,
        0x00, 0x02, 0x00, 0x00, 0x05, 0x00, 0x01, 0xE2, 0x26, 0x05, 0x9B, 0x00, 0x00, 0x00, 0x00,
        0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
    ];

    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = local_fs();
        let doc_path = tmp.path().join("notes").join("draft.md");
        fs.write_document(&doc_path, "# Draft\n", LineEnding::Lf)
            .await
            .unwrap();

        // Rejects empty payloads cleanly.
        assert!(matches!(
            fs.save_pasted_image(&doc_path, &[]).await,
            Err(FsError::InvalidPath(_))
        ));

        let (abs1, rel1) = fs.save_pasted_image(&doc_path, TINY_PNG).await.unwrap();
        assert!(rel1.starts_with("./assets/paste-"));
        assert!(rel1.ends_with(".png"));
        assert!(abs1.exists());
        assert_eq!(abs1.parent().unwrap().file_name().unwrap(), "assets");
        assert_eq!(fs.read_bytes(&abs1).await.unwrap(), TINY_PNG);
        assert_eq!(&fs.read_bytes(&abs1).await.unwrap()[..8], b"\x89PNG\r\n\x1a\n");

        // Relative link round-trips back to the exact canonical file via `resolve_asset`.
        let resolved = fs.resolve_asset(&doc_path, &rel1).await.unwrap();
        assert_eq!(resolved, ResolvedAsset::Local(abs1.clone()));

        // Pasting the same image immediately again produces a distinct non-colliding file.
        let (abs2, rel2) = fs.save_pasted_image(&doc_path, TINY_PNG).await.unwrap();
        assert_ne!(abs1, abs2);
        assert_ne!(rel1, rel2);
        assert!(abs2.exists());
        assert_eq!(fs.read_bytes(&abs2).await.unwrap(), TINY_PNG);
    });
}

#[cfg(unix)]
#[test]
fn write_through_symlink_preserves_symlink() {
    use std::os::unix::fs::symlink;

    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = LocalFs::new();

        let real_path = tmp.path().join("real.md");
        let link_path = tmp.path().join("link.md");
        std::fs::write(&real_path, "initial\n").unwrap();
        symlink(&real_path, &link_path).unwrap();

        let loaded = fs.read_document(&link_path).await.unwrap();
        assert_eq!(loaded.content, "initial\n");

        fs.write_document(&link_path, "updated\n", LineEnding::Lf)
            .await
            .unwrap();

        // Symlink itself must remain a symlink, while real target holds updated content.
        assert!(
            std::fs::symlink_metadata(&link_path)
                .unwrap()
                .file_type()
                .is_symlink()
        );
        assert_eq!(std::fs::read_to_string(&real_path).unwrap(), "updated\n");
    });
}

#[test]
fn list_dir_respects_gitignore_and_sorts_cleanly() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path();
        let fs = LinuxLocalFs::new();

        // No `.git` directory initially — `.gitignore` must STILL be respected!
        std::fs::write(root.join(".gitignore"), "ignored_dir/\n*.log\n").unwrap();

        // Ignored / heavy directories that must be pruned.
        std::fs::create_dir_all(root.join("ignored_dir")).unwrap();
        std::fs::write(root.join("ignored_dir/secret.md"), "ignored").unwrap();
        std::fs::write(root.join("app.log"), "log").unwrap();

        std::fs::create_dir_all(root.join("node_modules/pkg")).unwrap();
        std::fs::write(root.join("node_modules/pkg/index.js"), "").unwrap();

        std::fs::create_dir_all(root.join("target/debug")).unwrap();
        std::fs::write(root.join("target/debug/spanmd"), "").unwrap();

        std::fs::create_dir_all(root.join(".git/objects")).unwrap();
        std::fs::write(root.join(".git/HEAD"), "ref: refs/heads/main\n").unwrap();

        // Visible workspace structure.
        std::fs::create_dir_all(root.join("docs")).unwrap();
        std::fs::write(root.join("docs/zebra.md"), "# Z\n").unwrap();
        std::fs::write(root.join("docs/Alpha.md"), "# A\n").unwrap();

        std::fs::create_dir_all(root.join("assets")).unwrap();
        std::fs::write(root.join("assets/logo.png"), "png").unwrap();

        std::fs::write(root.join("README.md"), "# Root\n").unwrap();
        std::fs::write(root.join("notes.md"), "# Notes\n").unwrap();

        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;
            // File symlink is listed; directory symlink to root must not cause infinite recursion.
            symlink(root.join("README.md"), root.join("alias.md")).unwrap();
            symlink(root, root.join("loop_dir")).unwrap();
        }

        let entries = fs.list_dir(root).await.unwrap();
        let top_names: Vec<(&str, bool)> = entries
            .iter()
            .map(|e| (e.name.as_str(), e.is_dir))
            .collect();

        // Directories first alphabetically, then files case-insensitively alphabetically.
        assert_eq!(top_names[0], ("assets", true));
        assert_eq!(top_names[1], ("docs", true));

        let names_only: Vec<&str> = entries.iter().map(|e| e.name.as_str()).collect();
        assert!(!names_only.contains(&".git"));
        assert!(!names_only.contains(&"node_modules"));
        assert!(!names_only.contains(&"target"));
        assert!(!names_only.contains(&"ignored_dir"));
        assert!(!names_only.contains(&"app.log"));

        // Verify nested docs sorting (`Alpha.md` before `zebra.md`).
        let docs = entries.iter().find(|e| e.name == "docs").unwrap();
        let doc_names: Vec<&str> = docs.children.iter().map(|c| c.name.as_str()).collect();
        assert_eq!(doc_names, vec!["Alpha.md", "zebra.md"]);

        // Passing a file path to `list_dir` must return InvalidPath.
        assert!(matches!(
            fs.list_dir(&root.join("README.md")).await,
            Err(FsError::InvalidPath(_))
        ));
    });
}

#[cfg(unix)]
#[test]
fn list_dir_skips_unreadable_subdirectories() {
    use std::os::unix::fs::PermissionsExt;

    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path();
        let fs = LinuxLocalFs::new();

        std::fs::create_dir_all(root.join("docs")).unwrap();
        std::fs::write(root.join("docs/guide.md"), "# Guide\n").unwrap();
        std::fs::write(root.join("README.md"), "# Root\n").unwrap();

        let inaccessible = root.join("inaccessible");
        std::fs::create_dir_all(&inaccessible).unwrap();
        std::fs::write(inaccessible.join("secret.md"), "# Secret\n").unwrap();
        std::fs::set_permissions(&inaccessible, std::fs::Permissions::from_mode(0o000)).unwrap();

        let result = fs.list_dir(root).await;

        // Restore permissions before assertions so TempDir cleanup always succeeds.
        std::fs::set_permissions(&inaccessible, std::fs::Permissions::from_mode(0o755)).unwrap();

        let entries = result.expect("list_dir must not abort when a nested subdir is unreadable");
        let docs = entries
            .iter()
            .find(|e| e.name == "docs")
            .expect("readable docs dir must still be listed");
        assert_eq!(docs.children.len(), 1);
        assert_eq!(docs.children[0].name, "guide.md");
        assert!(entries.iter().any(|e| e.name == "README.md"));

        if let Some(inacc_entry) = entries.iter().find(|e| e.name == "inaccessible") {
            assert!(
                inacc_entry.children.is_empty(),
                "unreadable dir contents must not leak or panic"
            );
        }
    });
}

#[test]
fn resolve_asset_handles_external_relative_root_percent_and_symlinks() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path();
        let fs = LinuxLocalFs::new();

        // Create a fake repo marker so `/assets/...` root-relative resolution can be tested.
        std::fs::create_dir_all(root.join(".git")).unwrap();
        std::fs::create_dir_all(root.join("docs/sub")).unwrap();
        std::fs::create_dir_all(root.join("assets")).unwrap();

        let doc = root.join("docs/sub/guide.md");
        std::fs::write(&doc, "# Guide\n").unwrap();

        let img = root.join("assets/my image.png");
        std::fs::write(&img, b"png").unwrap();
        let canon_img = dunce::canonicalize(&img).unwrap();

        // External / anchor URLs must remain External.
        for ext in [
            "https://example.com/a.png",
            "HTTP://example.com/b.png",
            "#heading-anchor",
            "mailto:test@example.com",
        ] {
            let res = fs.resolve_asset(&doc, ext).await.unwrap();
            assert_eq!(res, ResolvedAsset::External(ext.to_string()));
            assert!(res.is_external());
            assert!(!res.is_data_uri());
            assert!(res.as_local().is_none());
        }

        // Inline data: URIs (case-insensitive, with or without angle brackets) return DataUri.
        let png_data_uri = "data:image/png;base64,iVBORw0KGgo=";
        let res_data = fs.resolve_asset(&doc, png_data_uri).await.unwrap();
        assert_eq!(res_data, ResolvedAsset::DataUri(png_data_uri.to_string()));
        assert!(res_data.is_data_uri());
        assert!(!res_data.is_external());
        assert_eq!(res_data.as_data_uri(), Some(png_data_uri));
        assert!(res_data.as_local().is_none());

        let upper_data = fs
            .resolve_asset(&doc, "<DATA:image/svg+xml;utf8,<svg/>>")
            .await
            .unwrap();
        assert_eq!(
            upper_data,
            ResolvedAsset::DataUri("DATA:image/svg+xml;utf8,<svg/>".to_string())
        );

        // Relative path with percent-encoding and query/fragment.
        let rel = fs
            .resolve_asset(&doc, "../../assets/my%20image.png?v=2#dark")
            .await
            .unwrap();
        assert_eq!(rel.as_local(), Some(canon_img.as_path()));

        // Markdown angle-bracket link with literal spaces.
        let angled = fs
            .resolve_asset(&doc, "<../../assets/my image.png>")
            .await
            .unwrap();
        assert_eq!(angled.as_local(), Some(canon_img.as_path()));

        // Repo-root-relative path (`/assets/...`).
        let repo_rel = fs
            .resolve_asset(&doc, "/assets/my%20image.png")
            .await
            .unwrap();
        assert_eq!(repo_rel.as_local(), Some(canon_img.as_path()));

        // Direct absolute path & file:// URI.
        let abs_str = canon_img.to_string_lossy().into_owned();
        let abs = fs.resolve_asset(&doc, &abs_str).await.unwrap();
        assert_eq!(abs.as_local(), Some(canon_img.as_path()));

        let file_uri = format!("file://{abs_str}");
        let from_uri = fs.resolve_asset(&doc, &file_uri).await.unwrap();
        assert_eq!(from_uri.as_local(), Some(canon_img.as_path()));

        // Symlinked asset resolves cleanly to canonical target.
        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;
            let sym_img = root.join("docs/sub/linked.png");
            symlink(&img, &sym_img).unwrap();
            let resolved_sym = fs.resolve_asset(&doc, "./linked.png").await.unwrap();
            assert_eq!(resolved_sym.as_local(), Some(canon_img.as_path()));
        }

        // Non-existent relative asset still resolves to a clean normalized path without error.
        let future_asset = fs
            .resolve_asset(&doc, "./future/../next.png")
            .await
            .unwrap();
        let expected_future = dunce::canonicalize(root.join("docs/sub"))
            .unwrap()
            .join("next.png");
        assert_eq!(future_asset.as_local(), Some(expected_future.as_path()));
    });
}

#[test]
fn watch_detects_in_place_writes_and_repeated_atomic_renames() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = LinuxLocalFs::new();

        let doc = tmp.path().join("watched.md");
        let sibling = tmp.path().join("other.md");
        std::fs::write(&doc, "# v0\n").unwrap();
        std::fs::write(&sibling, "# sibling\n").unwrap();

        let handle = fs.watch(&doc).await.unwrap();
        let (guard, rx) = handle.into_parts();
        let expected_path = guard.watched_path().to_path_buf();

        // Give OS watcher a brief moment to settle.
        smol::Timer::after(Duration::from_millis(50)).await;

        // Reading the file or editing an unrelated sibling should NOT trigger an event.
        let _ = std::fs::read_to_string(&doc).unwrap();
        std::fs::write(&sibling, "# sibling updated\n").unwrap();
        let spurious = recv_with_timeout(&rx, Duration::from_millis(150)).await;
        assert!(
            spurious.is_none(),
            "unexpected event for read/sibling: {spurious:?}"
        );

        // 1. In-place modification.
        std::fs::write(&doc, "# v1 in-place\n").unwrap();
        let ev1 = recv_with_timeout(&rx, Duration::from_secs(3))
            .await
            .expect("expected watch event on in-place write");
        assert_eq!(ev1.path, expected_path);
        assert_eq!(ev1.kind, WatchEventKind::Modified);

        // Drain any coalesced follow-up event (e.g., Close(Write)).
        while recv_with_timeout(&rx, Duration::from_millis(80))
            .await
            .is_some()
        {}

        // 2. First atomic save via temp file + rename (vim/git pattern).
        let atomic_tmp_1 = tmp.path().join(".watched.md.tmp1");
        std::fs::write(&atomic_tmp_1, "# v2 atomic\n").unwrap();
        std::fs::rename(&atomic_tmp_1, &doc).unwrap();

        let ev2 = recv_with_timeout(&rx, Duration::from_secs(3))
            .await
            .expect("expected watch event on first atomic rename");
        assert_eq!(ev2.path, expected_path);
        assert!(matches!(
            ev2.kind,
            WatchEventKind::Modified | WatchEventKind::Created
        ));

        while recv_with_timeout(&rx, Duration::from_millis(80))
            .await
            .is_some()
        {}

        // 3. Second consecutive atomic save via `WorkspaceFs::write_document` to confirm
        //    watching survives inode replacement indefinitely.
        fs.write_document(&doc, "# v3 atomic via WorkspaceFs\n", LineEnding::Lf)
            .await
            .unwrap();

        let ev3 = recv_with_timeout(&rx, Duration::from_secs(3))
            .await
            .expect("expected watch event on second atomic rename");
        assert_eq!(ev3.path, expected_path);
        assert!(matches!(
            ev3.kind,
            WatchEventKind::Modified | WatchEventKind::Created
        ));

        // Dropping the guard closes the watcher and receiver.
        drop(guard);
        while rx.try_recv().is_ok() {}
        assert!(rx.recv().await.is_err());
    });
}

#[test]
fn watch_directory_emits_events_and_skips_ignored_dirs() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = LinuxLocalFs::new();
        std::fs::create_dir_all(tmp.path().join(".git")).unwrap();

        let handle = fs.watch(tmp.path()).await.unwrap();
        smol::Timer::after(Duration::from_millis(50)).await;

        // Writes inside `.git` must be filtered out.
        std::fs::write(tmp.path().join(".git/index"), b"gitdata").unwrap();
        let git_ev = recv_with_timeout(handle.receiver(), Duration::from_millis(150)).await;
        assert!(git_ev.is_none(), "expected .git write to be ignored");

        // Normal markdown file creation inside watched dir emits an event.
        let new_file = tmp.path().join("added.md");
        std::fs::write(&new_file, "# Added\n").unwrap();
        let ev = recv_with_timeout(handle.receiver(), Duration::from_secs(3))
            .await
            .expect("expected directory watch event");
        assert_eq!(ev.path.file_name(), Path::new("added.md").file_name());
    });
}

fn count_entries(entries: &[DirEntry]) -> usize {
    entries
        .iter()
        .map(|e| 1 + count_entries(&e.children))
        .sum()
}

#[test]
fn async_normalize_path_resolves_canonical_symlinks_and_future_paths() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let fs = local_fs();

        let sub = tmp.path().join("a/b");
        std::fs::create_dir_all(&sub).unwrap();
        let real = sub.join("doc.md");
        std::fs::write(&real, "# ok\n").unwrap();

        let canonical_real = dunce::canonicalize(&real).unwrap();

        // Resolves `..` segments asynchronously.
        let dotted = tmp.path().join("a/b/../b/./doc.md");
        assert_eq!(fs.normalize_path(&dotted).await, canonical_real);

        // Non-existent file under an existing canonical parent.
        let future_file = tmp.path().join("a/b/../b/new.md");
        let expected_future = dunce::canonicalize(&sub).unwrap().join("new.md");
        assert_eq!(fs.normalize_path(&future_file).await, expected_future);

        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;
            let link = tmp.path().join("link.md");
            symlink(&real, &link).unwrap();
            assert_eq!(fs.normalize_path(&link).await, canonical_real);
        }
    });
}

#[test]
fn list_dir_respects_depth_and_entry_bounds() {
    smol::block_on(async {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path();
        let fs = LinuxLocalFs::new();

        // Build a 4-level deep directory chain plus 10 sibling files at depth 1.
        let deep = root.join("d1/d2/d3/d4");
        std::fs::create_dir_all(&deep).unwrap();
        std::fs::write(root.join("d1/l1.md"), "1").unwrap();
        std::fs::write(root.join("d1/d2/l2.md"), "2").unwrap();
        std::fs::write(root.join("d1/d2/d3/l3.md"), "3").unwrap();
        std::fs::write(deep.join("l4.md"), "4").unwrap();
        for i in 0..10 {
            std::fs::write(root.join(format!("file_{i:02}.md")), "x").unwrap();
        }

        // Depth cap = 2: includes `d1` (depth 1) and `d1/l1.md`, `d1/d2` (depth 2),
        // but NOT `d1/d2/l2.md` or `d1/d2/d3` (depth 3).
        let shallow = fs
            .list_dir_with_options(root, ListDirOptions::single_file_parent())
            .await
            .unwrap();
        let d1 = shallow.iter().find(|e| e.name == "d1").unwrap();
        assert!(d1.children.iter().any(|c| c.name == "l1.md"));
        let d2 = d1.children.iter().find(|c| c.name == "d2").unwrap();
        assert!(
            d2.children.is_empty(),
            "depth > 2 children must be pruned under max_depth=2"
        );

        // Entry cap = 5: total collected entries must not exceed 5.
        let capped = fs
            .list_dir_with_options(root, ListDirOptions::bounded(6, 5))
            .await
            .unwrap();
        assert!(
            count_entries(&capped) <= 5,
            "expected <= 5 entries, got {}",
            count_entries(&capped)
        );
        assert!(count_entries(&capped) > 0);

        // Default options verify sane constants (depth 6, entries 5000).
        let defaults = ListDirOptions::default();
        assert_eq!(defaults.max_depth, Some(ListDirOptions::DEFAULT_MAX_DEPTH));
        assert_eq!(
            defaults.max_entries,
            Some(ListDirOptions::DEFAULT_MAX_ENTRIES)
        );
    });
}
