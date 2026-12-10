mod assets;
mod editor;
mod ipc;
mod panels;
mod tabs;

use std::collections::HashSet;
use std::path::{Path, PathBuf};
use std::sync::Arc;

use gpui_kit::{
    App, AppContext, Context, FocusHandle, Focusable, InteractiveElement, IntoElement,
    ParentElement, Render, Styled, Task, Window, div, px,
};
use spanmd_automation::{AppStateSnapshot, AutomationRegistry, actions as auto_actions};
use spanmd_core::{EditorMode, LivePreviewState};
use spanmd_fs::{DirEntry, LineEnding, ListDirOptions, WorkspaceFs};
use spanmd_render::RenderService;
use tracing::warn;

use crate::actions::EDITOR_KEY_CONTEXT;
use crate::bounds::track_frame_root;
use crate::svg_raster::GraphicCache;
use crate::theme::{ThemePalette, ThemeTypography};

pub use ipc::{AutomationCommand, IpcAction};
use tabs::{DocumentTab, SearchMatch};

const WELCOME_MARKDOWN: &str = r#"# Welcome to SpanMD

Native GPU-accelerated Markdown viewer & editor built with **Rust + GPUI** (`gpui-kit`) — zero Electron or WebView overhead.

## Key Features

- [x] Native Wayland + Vulkan on Omarchy Linux (`xwayland: false`)
- [x] `ropey::Rope` single source of truth preserving `LF` / `CRLF`
- [x] GFM tables, task lists, syntax-highlighted code blocks, Typst math & Mermaid diagrams
- [ ] Press `Ctrl+Shift+E` to cycle modes (`Read` / `Source` / `Split` / `LivePreview`)

| Mode | Shortcut / Action | Description |
| :--- | :---: | :--- |
| **Read** | `editor.mode.read` | Distraction-free rendered viewer with hot-reload |
| **Source** | `editor.mode.source` | Monospace raw Markdown source |
| **Split** | `editor.mode.split` | Side-by-side Source and Rendered view |
| **LivePreview** | `editor.mode.live_preview` | Active block expands raw Markdown |

> Inline math $E = mc^2$ and display equations render natively in Rust without a browser:

$$
\sum_{i=1}^{n} i = \frac{n(n+1)}{2}
$$

```rust
fn main() {
    println!("Hello from SpanMD!");
}
```

```mermaid
flowchart LR
    A[Markdown Rope] --> B[pulldown-cmark]
    B --> C[GPUI Vulkan Canvas]
```
"#;

pub struct SpanMdApp {
    fs: Arc<dyn WorkspaceFs>,
    render_service: RenderService,
    graphic_cache: Arc<GraphicCache>,
    automation: AutomationRegistry,
    typography: ThemeTypography,
    palette: ThemePalette,
    focus_handle: FocusHandle,

    workspace_root: Option<PathBuf>,
    dir_entries: Vec<DirEntry>,
    expanded_dirs: HashSet<PathBuf>,

    tabs: Vec<DocumentTab>,
    active_tab: usize,
    split_tab: Option<usize>,
    next_tab_id: u64,

    editor_mode: EditorMode,
    sidebar_visible: bool,
    outline_visible: bool,
    search_open: bool,
    search_query: String,
    search_matches: Vec<SearchMatch>,
    active_search_match: usize,
    is_selecting_editor: bool,
    internal_clipboard_text: Option<String>,

    last_error: Option<String>,
    window_title: String,

    _automation_task: Option<Task<()>>,
    _startup_task: Option<Task<()>>,
}

impl SpanMdApp {
    pub fn new(
        fs: Arc<dyn WorkspaceFs>,
        automation: AutomationRegistry,
        initial_path: Option<PathBuf>,
        cmd_rx: Option<smol::channel::Receiver<AutomationCommand>>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let focus_handle = cx.focus_handle();
        window.focus(&focus_handle, cx);

        let welcome_tab = DocumentTab::from_content(
            1,
            None,
            "Welcome.md".to_string(),
            WELCOME_MARKDOWN,
            LineEnding::Lf,
        );

        let mut app = Self {
            fs,
            render_service: RenderService::default(),
            graphic_cache: GraphicCache::new(),
            automation,
            typography: ThemeTypography::platform_default(),
            palette: ThemePalette::dark(),
            focus_handle,
            workspace_root: None,
            dir_entries: Vec::new(),
            expanded_dirs: HashSet::new(),
            tabs: vec![welcome_tab],
            active_tab: 0,
            split_tab: None,
            next_tab_id: 2,
            editor_mode: EditorMode::Read,
            sidebar_visible: true,
            outline_visible: true,
            search_open: false,
            search_query: String::new(),
            search_matches: Vec::new(),
            active_search_match: 0,
            is_selecting_editor: false,
            internal_clipboard_text: None,
            last_error: None,
            window_title: String::new(),
            _automation_task: None,
            _startup_task: None,
        };

        app.sync_window_title_and_snapshot(window);
        app.schedule_assets_for_tab(0, false, window, cx);

        if let Some(rx) = cmd_rx {
            let window_handle = window.window_handle();
            let automation_for_cmd = app.automation.clone();
            app._automation_task = Some(cx.spawn(async move |this, cx| {
                while let Ok(cmd) = rx.recv().await {
                    let action_name = cmd.action.clone();
                    let automation_ref = automation_for_cmd.clone();
                    let result = cx.update_window(window_handle, |_, window, cx| {
                        let action_res = this.update(cx, |view, cx| {
                            view.handle_automation_action(&action_name, window, cx)
                        });

                        // Synchronously run GPUI layout + prepaint + draw so `frame_seq`,
                        // `LogicalBounds`, and post-scroll `scroll_offset_y` update immediately
                        // even when a hidden Wayland workspace pauses `wl_surface.frame` callbacks.
                        window.refresh();
                        let arena_clear = window.draw(cx);
                        arena_clear.clear(cx);

                        if action_name == auto_actions::WINDOW_FORCE_REPAINT {
                            let seq = automation_ref.snapshot().frame_seq;
                            return Ok(serde_json::json!({
                                "action": action_name,
                                "frame_seq": seq
                            }));
                        }

                        match action_res {
                            Ok(val) => val,
                            Err(err) => Err(format!("view update failed: {err}")),
                        }
                    });

                    let reply_payload = match result {
                        Ok(val) => val,
                        Err(err) => Err(format!("window update failed: {err}")),
                    };
                    let _ = cmd.reply.send(reply_payload).await;
                }
            }));
        }

        if let Some(path) = initial_path {
            let fs = Arc::clone(&app.fs);
            let window_handle = window.window_handle();
            app._startup_task = Some(cx.spawn(async move |this, cx| {
                let (normalized, meta_res) = cx
                    .background_executor()
                    .spawn(async move {
                        let normalized = fs.normalize_path(&path).await;
                        let meta = fs.metadata(&normalized).await;
                        (normalized, meta)
                    })
                    .await;

                match meta_res {
                    Ok(meta) if meta.is_dir => {
                        let _ = cx.update_window(window_handle, |_, window, cx| {
                            let _ = this.update(cx, |view, cx| {
                                view.open_workspace_dir(
                                    meta.path.clone(),
                                    true,
                                    ListDirOptions::default(),
                                    window,
                                    cx,
                                );
                            });
                        });
                    }
                    Ok(meta) => {
                        let parent = meta.path.parent().map(Path::to_path_buf);
                        let _ = cx.update_window(window_handle, |_, window, cx| {
                            let _ = this.update(cx, |view, cx| {
                                if let Some(dir) = parent {
                                    view.open_workspace_dir(
                                        dir,
                                        false,
                                        ListDirOptions::single_file_parent(),
                                        window,
                                        cx,
                                    );
                                }
                                view.open_file_in_tab(meta.path.clone(), true, window, cx);
                            });
                        });
                    }
                    Err(err) => {
                        let msg = format!("Failed to inspect {}: {err}", normalized.display());
                        warn!("{msg}");
                        let _ = cx.update_window(window_handle, |_, window, cx| {
                            let _ = this.update(cx, |view, cx| {
                                view.last_error = Some(msg.clone());
                                view.sync_window_title_and_snapshot(window);
                                cx.notify();
                            });
                        });
                    }
                }
            }));
        }

        app
    }

    pub fn editor_mode(&self) -> EditorMode {
        self.editor_mode
    }

    pub fn sidebar_visible(&self) -> bool {
        self.sidebar_visible
    }

    pub fn outline_visible(&self) -> bool {
        self.outline_visible
    }

    pub fn active_tab_title(&self) -> &str {
        self.tabs
            .get(self.active_tab)
            .map(|t| t.title.as_str())
            .unwrap_or("Untitled.md")
    }

    pub(super) fn sync_window_title_and_snapshot(&mut self, window: &mut Window) {
        let mode_label = self.editor_mode.display_label();
        let (
            title,
            active_file,
            line_ending,
            cursor_line,
            cursor_col,
            block_count,
            dirty,
            outline_count,
            scroll_offset_y,
            selection_len,
            can_undo,
            can_redo,
            active_block_index,
            ime_marked_text,
            preview_sync_block,
        ) = if let Some(tab) = self.tabs.get(self.active_tab) {
            let (cl, cc) = tab.cursor_line_col();
            let active_block_index = if self.editor_mode == EditorMode::LivePreview {
                LivePreviewState::compute(&tab.doc, &tab.buffer, tab.cursor_byte())
                    .active_block_index
            } else {
                tab.doc.block_index_for_byte_offset(tab.cursor_byte())
            };
            (
                tab.title.clone(),
                tab.path.as_ref().map(|p| p.to_string_lossy().into_owned()),
                tab.line_ending.as_str().to_string(),
                cl,
                cc,
                tab.doc.block_count(),
                tab.buffer.is_dirty(),
                tab.doc.outline.len(),
                f32::from(tab.active_scroll_handle(self.editor_mode).offset().y),
                tab.buffer.selection().len(),
                tab.buffer.can_undo(),
                tab.buffer.can_redo(),
                active_block_index,
                tab.buffer.marked_text(),
                tab.preview_sync_block,
            )
        } else {
            (
                "Untitled.md".to_string(),
                None,
                "LF".to_string(),
                0,
                0,
                0,
                false,
                0,
                0.0,
                0,
                false,
                false,
                None,
                None,
                None,
            )
        };

        let dirty_star = if dirty { "*" } else { "" };
        let formatted_title = format!("{title}{dirty_star} [{mode_label}] - SpanMD");
        if self.window_title != formatted_title {
            self.window_title = formatted_title.clone();
            window.set_window_title(&formatted_title);
        }

        let open_tabs: Vec<String> = self.tabs.iter().map(|t| t.title.clone()).collect();
        let editor_mode_str = self.editor_mode.as_str().to_string();
        let last_error = self.last_error.clone();
        let search_open = self.search_open;
        let search_query = self.search_query.clone();
        let search_match_count = self.search_matches.len();
        let search_active_match = self.active_search_match;

        self.automation.update_state(|state: &mut AppStateSnapshot| {
            state.window_title = formatted_title;
            state.active_file = active_file;
            state.line_ending = line_ending;
            state.editor_mode = editor_mode_str;
            state.cursor_line = cursor_line;
            state.cursor_col = cursor_col;
            state.block_count = block_count;
            state.dirty = dirty;
            state.last_error = last_error;
            state.open_tabs = open_tabs;
            state.outline_count = outline_count;
            state.scroll_offset_y = scroll_offset_y;
            state.search_open = search_open;
            state.search_query = search_query;
            state.search_match_count = search_match_count;
            state.search_active_match = search_active_match;
            state.selection_len = selection_len;
            state.can_undo = can_undo;
            state.can_redo = can_redo;
            state.active_block_index = active_block_index;
            state.ime_marked_text = ime_marked_text;
            state.preview_sync_block = preview_sync_block;
        });
    }
}

impl Focusable for SpanMdApp {
    fn focus_handle(&self, _cx: &App) -> FocusHandle {
        self.focus_handle.clone()
    }
}

impl Render for SpanMdApp {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        self.sync_window_title_and_snapshot(window);

        let mut body = div()
            .flex()
            .flex_row()
            .flex_1()
            .w_full()
            .min_h(px(0.0))
            .overflow_hidden();

        if self.sidebar_visible {
            body = body.child(self.render_sidebar(cx));
        }
        body = body.child(self.render_editor_canvas(window, cx));
        if self.outline_visible {
            body = body.child(self.render_outline(cx));
        }

        let mut root = div()
            .id("spanmd-root")
            .track_focus(&self.focus_handle);

        if self.editor_mode.is_editable() && !self.search_open {
            root = root.key_context(EDITOR_KEY_CONTEXT);
        }

        root = root
            .size_full()
            .bg(self.palette.app_bg)
            .text_color(self.palette.text_primary)
            .flex()
            .flex_col()
            .overflow_hidden()
            .on_key_down(cx.listener(Self::on_key_down))
            .on_action(cx.listener(Self::on_cycle_mode))
            .on_action(cx.listener(Self::on_set_mode_read))
            .on_action(cx.listener(Self::on_set_mode_source))
            .on_action(cx.listener(Self::on_set_mode_split))
            .on_action(cx.listener(Self::on_set_mode_live_preview))
            .on_action(cx.listener(Self::on_open_file))
            .on_action(cx.listener(Self::on_save_document))
            .on_action(cx.listener(Self::on_undo))
            .on_action(cx.listener(Self::on_redo))
            .on_action(cx.listener(Self::on_format_bold))
            .on_action(cx.listener(Self::on_format_italic))
            .on_action(cx.listener(Self::on_format_inline_code))
            .on_action(cx.listener(Self::on_editor_copy))
            .on_action(cx.listener(Self::on_editor_cut))
            .on_action(cx.listener(Self::on_editor_paste))
            .on_action(cx.listener(Self::on_select_all))
            .on_action(cx.listener(Self::on_move_left))
            .on_action(cx.listener(Self::on_move_right))
            .on_action(cx.listener(Self::on_move_up))
            .on_action(cx.listener(Self::on_move_down))
            .on_action(cx.listener(Self::on_move_home))
            .on_action(cx.listener(Self::on_move_end))
            .on_action(cx.listener(Self::on_move_word_left))
            .on_action(cx.listener(Self::on_move_word_right))
            .on_action(cx.listener(Self::on_page_up))
            .on_action(cx.listener(Self::on_page_down))
            .on_action(cx.listener(Self::on_select_left))
            .on_action(cx.listener(Self::on_select_right))
            .on_action(cx.listener(Self::on_select_up))
            .on_action(cx.listener(Self::on_select_down))
            .on_action(cx.listener(Self::on_select_home))
            .on_action(cx.listener(Self::on_select_end))
            .on_action(cx.listener(Self::on_select_word_left))
            .on_action(cx.listener(Self::on_select_word_right))
            .on_action(cx.listener(Self::on_delete_backward))
            .on_action(cx.listener(Self::on_delete_forward))
            .on_action(cx.listener(Self::on_insert_newline))
            .on_action(cx.listener(Self::on_insert_tab))
            .on_action(cx.listener(Self::on_find_in_document))
            .on_action(cx.listener(Self::on_find_next_match))
            .on_action(cx.listener(Self::on_find_prev_match))
            .on_action(cx.listener(Self::on_close_search))
            .on_action(cx.listener(Self::on_toggle_sidebar))
            .on_action(cx.listener(Self::on_toggle_outline))
            .on_action(cx.listener(Self::on_reload_document))
            .on_action(cx.listener(Self::on_next_tab))
            .on_action(cx.listener(Self::on_prev_tab))
            .on_action(cx.listener(Self::on_close_tab))
            .on_action(cx.listener(Self::on_toggle_split_pane))
            .on_action(cx.listener(Self::on_jump_next_heading))
            .on_action(cx.listener(Self::on_jump_prev_heading))
            .on_action(cx.listener(Self::on_force_repaint))
            .on_action(cx.listener(Self::on_quit))
            .child(self.render_tabs_bar(cx));

        if self.search_open {
            root = root.child(self.render_search_bar(cx));
        }

        root = root.child(body).child(self.render_status_bar());

        let active_scroll = self
            .tabs
            .get(self.active_tab)
            .map(|t| t.active_scroll_handle(self.editor_mode).clone());
        track_frame_root(&self.automation, active_scroll, root)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::actions::register_keybindings;
    use crate::markdown_view::{AssetJob, GraphicState};
    use crate::svg_raster::parse_data_uri;
    use gpui_kit::TestAppContext;
    use spanmd_automation::semantic_ids;
    use spanmd_fs::local_fs;
    use std::time::Duration;

    #[gpui_kit::test]
    async fn m1_and_m2_shell_bounds_all_interactive_controls_and_shortcuts(
        cx: &mut TestAppContext,
    ) {
        cx.update(|app| {
            gpui_kit::init(app);
            register_keybindings(app);
        });

        let automation = AutomationRegistry::new();
        let fs = local_fs();
        let auto_clone = automation.clone();

        let (view, vcx) = cx.add_window_view(|window, cx| {
            SpanMdApp::new(fs, auto_clone, None, None, window, cx)
        });

        vcx.refresh().unwrap();

        // Verify all 6 core surfaces AND all interactive toolbar/tab/outline controls have bounds.
        for id in [
            semantic_ids::WORKSPACE_SIDEBAR,
            semantic_ids::WORKSPACE_OUTLINE,
            semantic_ids::TABS_BAR,
            semantic_ids::EDITOR_CANVAS,
            semantic_ids::EDITOR_MODE_BADGE,
            semantic_ids::STATUSBAR_ROOT,
            "tabs.item.0",
            "toolbar.toggle_sidebar",
            "toolbar.open_file",
            "toolbar.search",
            "toolbar.toggle_split",
            "toolbar.toggle_outline",
            "workspace.outline.item.0",
            "workspace.outline.item.1",
        ] {
            let rec = automation
                .get_bounds(id)
                .unwrap_or_else(|| panic!("expected bounds for semantic_id '{id}'"));
            assert!(
                rec.bounds.is_non_empty(),
                "expected non-empty bounds for '{id}', got {:?}",
                rec.bounds
            );
        }

        let snap = automation.snapshot();
        assert_eq!(snap.editor_mode, "read");
        assert_eq!(snap.line_ending, "LF");
        assert!(snap.block_count >= 4);
        assert!(snap.outline_count >= 2);
        assert!(snap.frame_seq >= 1);
        assert_eq!(snap.window_title, "Welcome.md [Read] - SpanMD");

        // Direct mode shortcuts (Ctrl+1..4) and cycle shortcut (Ctrl+Shift+E).
        vcx.simulate_keystrokes("ctrl-2");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "source");

        vcx.simulate_keystrokes("ctrl-3");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "split");

        vcx.simulate_keystrokes("ctrl-4");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "live_preview");

        vcx.simulate_keystrokes("ctrl-1");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "read");

        vcx.simulate_keystrokes("ctrl-shift-e");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "source");

        // Search bar opens on Ctrl+F, handles live typing, Backspace, Enter, Shift+Enter, and Esc.
        vcx.simulate_keystrokes("ctrl-f");
        vcx.refresh().unwrap();
        assert!(automation.snapshot().search_open);
        assert!(automation.get_bounds("search.bar").is_some());
        assert!(automation.get_bounds("search.next").is_some());

        // Type "modex" via real keyboard events -> 0 matches, then Backspace -> "mode" with >= 2 matches.
        vcx.simulate_keystrokes("m o d e x");
        vcx.refresh().unwrap();
        let s1 = automation.snapshot();
        assert_eq!(s1.search_query, "modex");
        assert_eq!(s1.search_match_count, 0);

        vcx.simulate_keystrokes("backspace");
        vcx.refresh().unwrap();
        let s2 = automation.snapshot();
        assert_eq!(s2.search_query, "mode");
        assert!(
            s2.search_match_count >= 2,
            "expected >= 2 matches for 'mode', got {}",
            s2.search_match_count
        );
        assert_eq!(s2.search_active_match, 0);

        // Enter advances active match; Shift+Enter moves back.
        vcx.simulate_keystrokes("enter");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().search_active_match, 1);

        vcx.simulate_keystrokes("shift-enter");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().search_active_match, 0);

        vcx.simulate_keystrokes("escape");
        vcx.refresh().unwrap();
        assert!(!automation.snapshot().search_open);
        assert!(automation.snapshot().search_query.is_empty());
        assert!(automation.get_bounds("search.bar").is_none());

        // Toggling sidebar in Read mode (`ctrl-b` or `ctrl-shift-b`) unmounts workspace.sidebar and prunes bounds.
        vcx.simulate_keystrokes("ctrl-1");
        vcx.refresh().unwrap();
        vcx.simulate_keystrokes("ctrl-b");
        vcx.refresh().unwrap();
        assert!(
            automation
                .get_bounds(semantic_ids::WORKSPACE_SIDEBAR)
                .is_none()
        );
        vcx.simulate_keystrokes("ctrl-shift-b");
        vcx.refresh().unwrap();
        assert!(
            automation
                .get_bounds(semantic_ids::WORKSPACE_SIDEBAR)
                .is_some()
        );

        // Outline jump updates cursor_line and synchronous window.draw increments frame_seq.
        let seq_before = automation.snapshot().frame_seq;
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                let res = app.handle_automation_action("outline.jump:1", window, cx);
                assert!(res.is_ok(), "outline jump should succeed: {res:?}");
            });
            window.refresh();
            let arena_clear = window.draw(cx);
            arena_clear.clear(cx);
        });
        assert!(automation.snapshot().cursor_line > 0);
        assert!(automation.snapshot().frame_seq > seq_before);
    }

    #[gpui_kit::test]
    async fn m2_async_file_open_tabs_split_close_data_uri_footnotes_and_hot_reload(
        cx: &mut TestAppContext,
    ) {
        cx.executor().allow_parking();
        cx.update(|app| {
            gpui_kit::init(app);
            register_keybindings(app);
        });

        // 1x1 red PNG as base64 data URI.
        let data_uri = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";
        let (mime, raw_png) = parse_data_uri(data_uri).unwrap();
        assert_eq!(mime.as_deref(), Some("image/png"));
        assert!(raw_png.starts_with(&[0x89, b'P', b'N', b'G']));

        let tmp = tempfile::tempdir().unwrap();
        let fs = local_fs();
        let md_path = tmp.path().join("notes.md");
        let second_path = tmp.path().join("second.md");
        let third_path = tmp.path().join("third.md");
        let img_path = tmp.path().join("badge.png");
        fs.write_bytes(&img_path, &raw_png).await.unwrap();

        let long_body: String = (0..45)
            .map(|i| {
                format!(
                    "Paragraph {i} with nested linked image [![icon]({data_uri})](https://example.com) and **math $x_{i}^2$**.\n\n"
                )
            })
            .collect();
        let initial_md = format!(
            "# Heading One[^fn1]\n\n![local](badge.png)\n\n## Heading Two\n\n- [x] Done\n\n{long_body}\n[^fn1]: Structured footnote content.\n"
        );
        fs.write_document(&md_path, &initial_md, LineEnding::Crlf)
            .await
            .unwrap();
        fs.write_document(&second_path, "# Second Doc\n\nBody\n", LineEnding::Lf)
            .await
            .unwrap();
        fs.write_document(&third_path, "# Third Doc\n\nBody\n", LineEnding::Lf)
            .await
            .unwrap();

        let automation = AutomationRegistry::new();
        let auto_clone = automation.clone();

        let (view, vcx) = cx.add_window_view(|window, cx| {
            SpanMdApp::new(
                Arc::clone(&fs),
                auto_clone,
                Some(md_path.clone()),
                None,
                window,
                cx,
            )
        });

        for _ in 0..80 {
            vcx.run_until_parked();
            if automation.snapshot().active_file.is_some() {
                break;
            }
            smol::Timer::after(Duration::from_millis(20)).await;
        }
        vcx.refresh().unwrap();

        let snap = automation.snapshot();
        assert_eq!(snap.line_ending, "CRLF");
        assert_eq!(snap.window_title, "notes.md [Read] - SpanMD");
        assert_eq!(snap.outline_count, 2);

        // Verify sidebar tree items registered bounds.
        assert!(
            automation
                .get_bounds("workspace.sidebar.item.0")
                .is_some(),
            "sidebar items must register AutomationRegistry bounds"
        );

        // Wait for data URI and local image assets to decode.
        for _ in 0..80 {
            vcx.run_until_parked();
            let ready = vcx.read(|cx| {
                let app = view.read(cx);
                let tab = &app.tabs[app.active_tab];
                matches!(
                    tab.assets.get(&AssetJob::LocalImage(data_uri.to_string())),
                    Some(GraphicState::Ready(_))
                ) && matches!(
                    tab.assets.get(&AssetJob::LocalImage("badge.png".to_string())),
                    Some(GraphicState::Ready(_))
                )
            });
            if ready {
                break;
            }
            smol::Timer::after(Duration::from_millis(20)).await;
        }

        // Set scroll offset, write updated file externally, reload, and verify scroll preservation.
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("editor.scroll_y:-42.0", window, cx)
                    .unwrap();
            });
        });

        let updated_md = format!(
            "# Heading One\n\n![local](badge.png)\n\n## Heading Two\n\n### Heading Three\n\n{long_body}"
        );
        fs.write_document(&md_path, &updated_md, LineEnding::Crlf)
            .await
            .unwrap();

        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("document.reload", window, cx)
                    .unwrap();
            });
        });

        for _ in 0..80 {
            vcx.run_until_parked();
            if automation.snapshot().outline_count == 3 {
                break;
            }
            smol::Timer::after(Duration::from_millis(20)).await;
        }
        vcx.refresh().unwrap();

        let reloaded = automation.snapshot();
        assert_eq!(reloaded.outline_count, 3);
        assert_eq!(reloaded.line_ending, "CRLF");
        assert!(
            (reloaded.scroll_offset_y - (-42.0)).abs() < 1.0,
            "expected scroll offset preserved around -42.0, got {}",
            reloaded.scroll_offset_y
        );

        // Duplicate open of same file does not create a duplicate tab.
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action(
                    &format!("file.open:{}", md_path.display()),
                    window,
                    cx,
                )
                .unwrap();
            });
        });
        for _ in 0..20 {
            vcx.run_until_parked();
            smol::Timer::after(Duration::from_millis(10)).await;
        }
        assert_eq!(automation.snapshot().open_tabs.len(), 1);

        // Open tabs 2 and 3, split tab 3 while active on tab 1, then close tab 1 -> split_tab shifts cleanly.
        for p in [&second_path, &third_path] {
            vcx.update(|window, cx| {
                view.update(cx, |app, cx| {
                    app.handle_automation_action(&format!("file.open:{}", p.display()), window, cx)
                        .unwrap();
                });
            });
            for _ in 0..50 {
                vcx.run_until_parked();
                if automation
                    .snapshot()
                    .active_file
                    .as_deref()
                    .unwrap_or_default()
                    .ends_with(p.file_name().unwrap().to_str().unwrap())
                {
                    break;
                }
                smol::Timer::after(Duration::from_millis(15)).await;
            }
        }
        assert_eq!(automation.snapshot().open_tabs.len(), 3);

        // Active tab is 2 (third.md). Toggle split -> split_tab = Some(0) (notes.md).
        // Switch active to 0 (notes.md) and close it -> split_tab was 0 (same as closed) => clears to None.
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("pane.toggle_split", window, cx)
                    .unwrap();
                assert_eq!(app.split_tab, Some(0));
                app.active_tab = 0;
                app.handle_automation_action("tabs.close", window, cx)
                    .unwrap();
                assert_eq!(app.tabs.len(), 2);
                assert_eq!(app.split_tab, None);
            });
        });
        vcx.refresh().unwrap();

        // Outline jump in Source mode scrolls `source_scroll_handle` cleanly without panic.
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("editor.mode.source", window, cx)
                    .unwrap();
                app.handle_automation_action("outline.jump:0", window, cx)
                    .unwrap();
            });
        });
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "source");
    }

    #[gpui_kit::test]
    async fn m3_source_editing_undo_redo_bold_crlf_save_ime_split_live_preview_and_image_paste(
        cx: &mut TestAppContext,
    ) {
        use gpui_kit::{Bounds, EntityInputHandler};

        cx.executor().allow_parking();
        cx.update(|app| {
            gpui_kit::init(app);
            register_keybindings(app);
        });

        let tmp = tempfile::tempdir().unwrap();
        let fs = local_fs();
        let crlf_path = tmp.path().join("edit_crlf.md");
        let original_crlf =
            "# Title\r\n\r\nHello world\r\n\r\nUntouched custom {{syntax}} line.\r\n";
        fs.write_bytes(&crlf_path, original_crlf.as_bytes())
            .await
            .unwrap();

        let automation = AutomationRegistry::new();
        let auto_clone = automation.clone();

        let (view, vcx) = cx.add_window_view(|window, cx| {
            SpanMdApp::new(
                Arc::clone(&fs),
                auto_clone,
                Some(crlf_path.clone()),
                None,
                window,
                cx,
            )
        });

        for _ in 0..80 {
            vcx.run_until_parked();
            if automation.snapshot().active_file.is_some() {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().line_ending, "CRLF");

        // 1. Switch to Source mode (`Ctrl+2`), verify `editor.source_pane` bounds.
        vcx.simulate_keystrokes("ctrl-2");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "source");
        assert!(
            automation
                .get_bounds(semantic_ids::EDITOR_SOURCE_PANE)
                .is_some()
        );

        // 2. Select "world" on line 2 and apply Bold (`Ctrl+B`), Undo (`Ctrl+Z`), Redo (`Ctrl+Shift+Z`).
        let world_start = original_crlf.find("world").unwrap();
        let world_end = world_start + "world".len();
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action(
                    &format!("editor.select_range:{world_start}:{world_end}"),
                    window,
                    cx,
                )
                .unwrap();
            });
        });
        assert_eq!(automation.snapshot().selection_len, 5);

        vcx.simulate_keystrokes("ctrl-b");
        vcx.refresh().unwrap();
        assert!(automation.snapshot().dirty);
        assert!(automation.snapshot().can_undo);
        assert_eq!(
            automation.snapshot().window_title,
            "edit_crlf.md* [Source] - SpanMD"
        );
        vcx.read(|cx| {
            let text = view.read(cx).tabs[0].buffer.to_serialized_string();
            assert!(text.contains("Hello **world**\r\n"));
            assert!(text.contains("Untouched custom {{syntax}} line.\r\n"));
        });

        // Undo returns to clean state (`dirty == false`).
        vcx.simulate_keystrokes("ctrl-z");
        vcx.refresh().unwrap();
        assert!(!automation.snapshot().dirty);
        assert!(automation.snapshot().can_redo);

        // Redo restores `**world**`, then `Ctrl+S` saves preserving exact CRLF & untouched lines!
        vcx.simulate_keystrokes("ctrl-shift-z");
        vcx.refresh().unwrap();
        assert!(automation.snapshot().dirty);

        vcx.simulate_keystrokes("ctrl-s");
        for _ in 0..80 {
            vcx.run_until_parked();
            if !automation.snapshot().dirty {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        vcx.refresh().unwrap();
        assert!(!automation.snapshot().dirty);
        assert_eq!(
            automation.snapshot().window_title,
            "edit_crlf.md [Source] - SpanMD"
        );

        let disk_bytes = fs.read_bytes(&crlf_path).await.unwrap();
        let disk_str = String::from_utf8(disk_bytes).unwrap();
        assert_eq!(
            disk_str,
            "# Title\r\n\r\nHello **world**\r\n\r\nUntouched custom {{syntax}} line.\r\n"
        );

        // 3. EntityInputHandler CJK + emoji preedit (`replace_and_mark_text_in_range` + `bounds_for_range` + commit).
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.replace_and_mark_text_in_range(None, "你好🚀", None, window, cx);
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
            view.update(cx, |app, cx| {
                let marked = app.marked_text_range(window, cx).expect("marked range");
                assert_eq!(marked.len(), 4); // '你'(1) + '好'(1) + '🚀'(2 UTF-16 CUs)
                let rect = app
                    .bounds_for_range(marked.clone(), Bounds::default(), window, cx)
                    .expect("IME bounds_for_range must return caret rect");
                assert!(rect.size.width > px(0.0) && rect.size.height > px(0.0));
                app.replace_text_in_range(None, "你好🚀世界", window, cx);
                assert!(app.marked_text_range(window, cx).is_none());
            });
        });
        assert_eq!(automation.snapshot().ime_marked_text, None);

        // 4. Split mode (`Ctrl+3`) bidirectional sync & bounds.
        vcx.simulate_keystrokes("ctrl-3");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "split");
        assert!(
            automation
                .get_bounds(semantic_ids::EDITOR_SOURCE_PANE)
                .is_some()
        );
        assert!(
            automation
                .get_bounds(semantic_ids::EDITOR_PREVIEW_PANE)
                .is_some()
        );
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("editor.activate_block:2", window, cx)
                    .unwrap();
            });
        });
        assert_eq!(automation.snapshot().preview_sync_block, Some(2));
        assert!(automation.snapshot().cursor_line >= 4);

        // 5. LivePreview mode (`Ctrl+4`) active-block expansion & Up/Down block stepping.
        vcx.simulate_keystrokes("ctrl-4");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().editor_mode, "live_preview");
        assert!(
            automation
                .get_bounds(semantic_ids::EDITOR_ACTIVE_BLOCK)
                .is_some()
        );
        assert_eq!(automation.snapshot().active_block_index, Some(2));
        vcx.simulate_keystrokes("up");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().active_block_index, Some(1));
        vcx.simulate_keystrokes("down");
        vcx.refresh().unwrap();
        assert_eq!(automation.snapshot().active_block_index, Some(2));

        // 6. Clipboard image paste (`editor.paste_image_b64:...`) writes `./assets/*.png` and inserts Markdown link.
        let b64_png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action(&format!("editor.paste_image_b64:{b64_png}"), window, cx)
                    .unwrap();
            });
        });
        for _ in 0..80 {
            vcx.run_until_parked();
            let inserted = vcx.read(|cx| {
                view.read(cx).tabs[0]
                    .buffer
                    .text()
                    .contains("![pasted image](./assets/paste-")
            });
            if inserted {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        let assets_entries = fs.list_dir(&tmp.path().join("assets")).await.unwrap();
        assert_eq!(assets_entries.len(), 1);
        assert!(assets_entries[0].name.ends_with(".png"));
    }

    #[gpui_kit::test]
    async fn m3_review_fixes_source_scroll_split_wheel_sync_live_blank_line_dirty_reload_and_read_guards(
        cx: &mut TestAppContext,
    ) {
        use gpui_kit::{Bounds, EntityInputHandler, point};

        cx.executor().allow_parking();
        cx.update(|app| {
            gpui_kit::init(app);
            register_keybindings(app);
        });

        let tmp = tempfile::tempdir().unwrap();
        let fs = local_fs();
        let long_path = tmp.path().join("long_review.md");
        let mut long_md = String::from("# Top Heading\n\nIntro paragraph.\n\n");
        for i in 1..=60 {
            long_md.push_str(&format!("## Section {i}\n\nBody paragraph {i} with content.\n\n"));
        }
        fs.write_document(&long_path, &long_md, LineEnding::Lf)
            .await
            .unwrap();

        let automation = AutomationRegistry::new();
        let auto_clone = automation.clone();

        let (view, vcx) = cx.add_window_view(|window, cx| {
            SpanMdApp::new(
                Arc::clone(&fs),
                auto_clone,
                Some(long_path.clone()),
                None,
                window,
                cx,
            )
        });

        for _ in 0..80 {
            vcx.run_until_parked();
            if automation.snapshot().active_file.is_some() {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        vcx.refresh().unwrap();

        // 1. Read-mode IPC mutation guards must reject every mutating action with Err(...).
        assert_eq!(automation.snapshot().editor_mode, "read");
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                for blocked in [
                    "editor.insert:blocked",
                    "editor.bold",
                    "editor.italic",
                    "editor.inline_code",
                    "editor.undo",
                    "editor.redo",
                    "editor.cut",
                    "editor.paste",
                    "editor.ime_preedit:中",
                    "editor.ime_commit:中",
                    "editor.paste_image_b64:AAAA",
                ] {
                    assert!(
                        app.handle_automation_action(blocked, window, cx).is_err(),
                        "expected Read mode to reject {blocked}"
                    );
                }
            });
        });
        assert!(!automation.snapshot().dirty);

        // 2. Source mode pixel-offset scrolling & keyboard caret auto-scroll.
        vcx.simulate_keystrokes("ctrl-2");
        vcx.refresh().unwrap();
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("outline.jump:40", window, cx)
                    .unwrap();
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
        });
        let source_offset_after_jump = vcx.read(|cx| {
            f32::from(view.read(cx).tabs[0].source_scroll_handle.offset().y)
        });
        assert!(
            source_offset_after_jump < -100.0,
            "expected Source outline jump to scroll pixel offset negatively, got {source_offset_after_jump}"
        );

        // Reset to top and verify PageDown auto-scrolls viewport to follow caret.
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("outline.jump:0", window, cx)
                    .unwrap();
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
        });
        for _ in 0..4 {
            vcx.simulate_keystrokes("pagedown");
            vcx.refresh().unwrap();
        }
        let source_offset_after_pagedown = vcx.read(|cx| {
            f32::from(view.read(cx).tabs[0].source_scroll_handle.offset().y)
        });
        assert!(
            source_offset_after_pagedown < -50.0,
            "expected PageDown in Source mode to auto-scroll viewport, got {source_offset_after_pagedown}"
        );

        // 3. Split mode bidirectional scroll sync + per-block AutomationRegistry bounds.
        vcx.simulate_keystrokes("ctrl-3");
        vcx.refresh().unwrap();
        assert!(
            automation
                .get_bounds("editor.preview.block.0")
                .map(|r| r.bounds.is_non_empty())
                .unwrap_or(false),
            "expected interactive preview block 0 bounds in Split mode"
        );
        // Source -> Preview sync
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.tabs[0]
                    .source_scroll_handle
                    .set_offset(point(px(0.0), px(-1200.0)));
                app.sync_split_scroll_from_source(window, cx);
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
        });
        let synced_from_source = automation
            .snapshot()
            .preview_sync_block
            .expect("preview_sync_block should be set after source sync");
        assert!(
            synced_from_source > 10,
            "expected source scroll to sync preview to a later block, got {synced_from_source}"
        );

        // Preview -> Source sync (scroll preview back near block 2 and sync source)
        vcx.update(|window, cx| {
            view.update(cx, |app, _cx| {
                app.tabs[0].scroll_handle.scroll_to_top_of_item(2);
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
            view.update(cx, |app, cx| {
                app.sync_split_scroll_from_preview(window, cx);
            });
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
        });
        let source_y_after_preview_sync = vcx.read(|cx| {
            f32::from(view.read(cx).tabs[0].source_scroll_handle.offset().y)
        });
        assert!(
            source_y_after_preview_sync > -400.0,
            "expected preview scroll near top to pull source back near top, got {source_y_after_preview_sync}"
        );

        // 4. LivePreview pressing Enter at end of active block keeps caret + IME bounds on the new blank line.
        vcx.simulate_keystrokes("ctrl-4");
        vcx.refresh().unwrap();
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                app.handle_automation_action("editor.activate_block:1", window, cx)
                    .unwrap();
            });
        });
        vcx.refresh().unwrap();
        assert!(
            automation
                .get_bounds("editor.preview.block.0")
                .map(|r| r.bounds.is_non_empty())
                .unwrap_or(false),
            "expected inactive preview block 0 bounds in LivePreview mode"
        );
        vcx.simulate_keystrokes("end");
        vcx.refresh().unwrap();
        let line_before_enter = automation.snapshot().cursor_line;
        vcx.simulate_keystrokes("enter");
        vcx.refresh().unwrap();
        let line_after_enter = automation.snapshot().cursor_line;
        assert_eq!(
            line_after_enter,
            line_before_enter + 1,
            "Enter at end of LivePreview block must advance caret onto blank line"
        );
        vcx.update(|window, cx| {
            window.refresh();
            let arena = window.draw(cx);
            arena.clear(cx);
            view.update(cx, |app, cx| {
                let sel = app
                    .selected_text_range(false, window, cx)
                    .expect("selected range");
                let rect = app
                    .bounds_for_range(sel.range, Bounds::default(), window, cx)
                    .expect("bounds_for_range must resolve on newly created blank line");
                assert!(rect.size.width > px(0.0) && rect.size.height > px(0.0));
                app.replace_and_mark_text_in_range(None, "空行输入", None, window, cx);
                assert_eq!(app.tabs[0].buffer.marked_text().as_deref(), Some("空行输入"));
                app.replace_text_in_range(None, "空行输入", window, cx);
            });
        });
        assert!(automation.snapshot().dirty);
        assert!(automation.snapshot().can_undo);

        // 5. Non-destructive dirty hot-reload preserves unsaved buffer & undo history, sets last_error.
        let external_edit = "# External Disk Edit\n\nShould NOT overwrite dirty tab.\n";
        fs.write_document(&long_path, external_edit, LineEnding::Lf)
            .await
            .unwrap();
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                let tab_id = app.tabs[0].id;
                app.reload_tab(tab_id, true, window, cx);
            });
        });
        for _ in 0..50 {
            vcx.run_until_parked();
            if automation.snapshot().last_error.is_some() {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        let dirty_snap = automation.snapshot();
        assert!(dirty_snap.dirty, "dirty flag must remain true");
        assert!(dirty_snap.can_undo, "undo stack must NOT be wiped by watcher");
        assert!(
            dirty_snap
                .last_error
                .as_deref()
                .unwrap_or_default()
                .contains("unsaved changes"),
            "expected warning in last_error, got {:?}",
            dirty_snap.last_error
        );
        vcx.read(|cx| {
            assert!(
                view.read(cx).tabs[0].buffer.text().contains("空行输入"),
                "unsaved edits must remain intact after external disk write"
            );
        });

        // 6. Save then simulate a late self-save watcher echo (content identical) -> undo_stack preserved!
        vcx.simulate_keystrokes("ctrl-s");
        for _ in 0..60 {
            vcx.run_until_parked();
            if !automation.snapshot().dirty {
                break;
            }
            smol::Timer::after(Duration::from_millis(15)).await;
        }
        assert!(!automation.snapshot().dirty);
        assert!(automation.snapshot().can_undo);
        vcx.update(|window, cx| {
            view.update(cx, |app, cx| {
                let tab_id = app.tabs[0].id;
                app.reload_tab(tab_id, true, window, cx);
            });
        });
        for _ in 0..30 {
            vcx.run_until_parked();
            smol::Timer::after(Duration::from_millis(10)).await;
        }
        assert!(
            automation.snapshot().can_undo,
            "identical-content watcher echo must NOT reset undo_stack"
        );
    }
}
