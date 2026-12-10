use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use gpui_kit::{AppContext, Context, KeyDownEvent, ScrollHandle, Task, Window, point, px};
use parking_lot::Mutex;
use spanmd_core::{DocumentBuffer, EditorMode, MarkdownDocument, SyntaxTreeState};
use spanmd_fs::{DirEntry, LineEnding, ListDirOptions, WatchEventKind};
use tracing::{debug, warn};

use crate::actions::{
    CloseSearch, CloseTab, CycleEditorMode, FindInDocument, FindNextMatch, FindPrevMatch,
    ForceRepaint, JumpToNextHeading, JumpToPrevHeading, NextTab, OpenFile, PrevTab, Quit,
    ReloadDocument, SetModeLivePreview, SetModeRead, SetModeSource, SetModeSplit, ToggleOutline,
    ToggleSidebar, ToggleSplitPane,
};
use crate::editor_input::{EditorLayoutSnapshot, SOURCE_PADDING_Y, editor_line_height};
use crate::markdown_view::{AssetJob, GraphicState, find_case_insensitive_ranges};
use crate::theme::ThemeTypography;

use super::SpanMdApp;

/// Re-entrancy guard identifying which pane initiated a bidirectional `Split` scroll sync.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum SplitSyncOrigin {
    FromSource,
    FromPreview,
}

/// Single canonical conversion from `spanmd_fs::LineEnding` to `spanmd_core::LineEnding`.
pub(super) fn fs_to_core_line_ending(le: LineEnding) -> spanmd_core::LineEnding {
    match le {
        LineEnding::Lf => spanmd_core::LineEnding::Lf,
        LineEnding::Crlf => spanmd_core::LineEnding::Crlf,
    }
}

pub(super) struct DocumentTab {
    pub(super) id: u64,
    pub(super) path: Option<PathBuf>,
    pub(super) title: String,
    pub(super) buffer: DocumentBuffer,
    pub(super) doc: MarkdownDocument,
    pub(super) syntax_tree: SyntaxTreeState,
    pub(super) line_ending: LineEnding,
    /// Persistent scroll handle for rendered views (`Read`, `LivePreview`, right pane of `Split`).
    pub(super) scroll_handle: ScrollHandle,
    /// Persistent scroll handle for raw source views (`Source`, left pane of `Split`).
    pub(super) source_scroll_handle: ScrollHandle,
    /// Dedicated scroll handle when this tab is shown in the secondary split pane.
    pub(super) split_scroll_handle: ScrollHandle,
    /// Last painted editor line geometry for pixel-accurate IME popup alignment & pointer hit-testing.
    pub(super) editor_layout: Arc<Mutex<EditorLayoutSnapshot>>,
    pub(super) active_heading_idx: Option<usize>,
    /// Block index currently synchronized in `Split` mode's preview pane.
    pub(super) preview_sync_block: Option<usize>,
    /// Active ping-pong guard during bidirectional `Split` scroll synchronization.
    pub(super) split_sync_guard: Option<SplitSyncOrigin>,
    pub(super) assets: HashMap<AssetJob, GraphicState>,
    pub(super) asset_generation: u64,
    pub(super) _watcher_task: Option<Task<()>>,
    pub(super) _asset_task: Option<Task<()>>,
}

impl DocumentTab {
    pub(super) fn from_content(
        id: u64,
        path: Option<PathBuf>,
        title: String,
        content: &str,
        line_ending: LineEnding,
    ) -> Self {
        let buffer = DocumentBuffer::with_line_ending(content, fs_to_core_line_ending(line_ending));
        let doc = MarkdownDocument::parse_buffer(&buffer);
        let mut syntax_tree = SyntaxTreeState::default();
        syntax_tree.sync_with_buffer(&buffer, None);
        let preview_sync_block = doc.block_index_for_byte_offset(0);
        Self {
            id,
            path,
            title,
            buffer,
            doc,
            syntax_tree,
            line_ending,
            scroll_handle: ScrollHandle::new(),
            source_scroll_handle: ScrollHandle::new(),
            split_scroll_handle: ScrollHandle::new(),
            editor_layout: Arc::new(Mutex::new(EditorLayoutSnapshot::default())),
            active_heading_idx: None,
            preview_sync_block,
            split_sync_guard: None,
            assets: HashMap::new(),
            asset_generation: 0,
            _watcher_task: None,
            _asset_task: None,
        }
    }

    /// Canonical cursor UTF-8 byte offset (delegated directly to `DocumentBuffer` SSOT).
    pub(super) fn cursor_byte(&self) -> usize {
        self.buffer.selection().head
    }

    pub(super) fn cursor_line_col(&self) -> (usize, usize) {
        let pos = self.buffer.byte_to_position(self.cursor_byte());
        (pos.line, pos.col)
    }

    pub(super) fn active_scroll_handle(&self, mode: EditorMode) -> &ScrollHandle {
        match mode {
            EditorMode::Source => &self.source_scroll_handle,
            EditorMode::Read | EditorMode::Split | EditorMode::LivePreview => &self.scroll_handle,
        }
    }

    /// Scroll the `Source` / `Split`-left editor pane to `line` using exact pixel offsets
    /// (since the `Source` scroll container wraps a single `EditorCanvasElement`, `scroll_to_item`
    /// is a no-op).
    pub(super) fn scroll_source_to_line(&self, line: usize, typography: &ThemeTypography) {
        let line_h = editor_line_height(typography);
        let raw_y = if line == 0 {
            0.0
        } else {
            SOURCE_PADDING_Y + (line as f32) * line_h
        };
        let max_y = f32::from(self.source_scroll_handle.max_offset().y);
        let clamped_y = if max_y > 0.0 {
            raw_y.clamp(0.0, max_y)
        } else {
            raw_y.max(0.0)
        };
        self.source_scroll_handle
            .set_offset(point(px(0.0), px(-clamped_y)));
    }

    /// Keep the active caret line inside the visible `Source` viewport during keyboard navigation
    /// and typing.
    pub(super) fn ensure_source_caret_visible(&self, typography: &ThemeTypography) {
        let viewport_h = f32::from(self.source_scroll_handle.bounds().size.height);
        if viewport_h <= 1.0 {
            return;
        }
        let line_h = editor_line_height(typography);
        let (line, _) = self.cursor_line_col();
        let caret_top = SOURCE_PADDING_Y + (line as f32) * line_h;
        let caret_bottom = caret_top + line_h;
        let current_scroll_y = (-f32::from(self.source_scroll_handle.offset().y)).max(0.0);
        let max_y = f32::from(self.source_scroll_handle.max_offset().y);

        let target_y = if caret_top < current_scroll_y {
            Some((caret_top - line_h).max(0.0))
        } else if caret_bottom > current_scroll_y + viewport_h {
            Some((caret_bottom - viewport_h + line_h).max(0.0))
        } else {
            None
        };

        if let Some(y) = target_y {
            let clamped = if max_y > 0.0 { y.clamp(0.0, max_y) } else { y };
            self.source_scroll_handle
                .set_offset(point(px(0.0), px(-clamped)));
        }
    }

    /// Synchronize the Split preview pane scroll target to the current cursor byte offset.
    pub(super) fn sync_preview_to_cursor(&mut self, mode: EditorMode) {
        let block_idx = self.doc.block_index_for_byte_offset(self.cursor_byte());
        if mode == EditorMode::Split {
            if block_idx != self.preview_sync_block
                && let Some(idx) = block_idx
            {
                self.scroll_handle.scroll_to_item(idx);
            }
            self.preview_sync_block = block_idx;
        } else {
            self.preview_sync_block = block_idx;
        }
    }

    /// Reload document text from disk, preserving scroll offsets, clamping the cursor
    /// onto a valid UTF-8 char boundary, and recomputing `active_heading_idx`.
    pub(super) fn reload_content(&mut self, content: &str, line_ending: LineEnding) {
        let saved_preview_offset = self.scroll_handle.offset();
        let saved_source_offset = self.source_scroll_handle.offset();
        let prev_cursor = self.cursor_byte();
        self.line_ending = line_ending;
        let clamped_cursor = self
            .buffer
            .reload_from_disk_clamping_cursor(content, prev_cursor);
        self.buffer.set_cursor(clamped_cursor);
        self.doc = MarkdownDocument::parse_buffer(&self.buffer);
        self.syntax_tree.sync_with_buffer(&self.buffer, None);
        self.active_heading_idx = self.doc.outline_index_at_byte(clamped_cursor);
        self.preview_sync_block = self.doc.block_index_for_byte_offset(clamped_cursor);
        self.scroll_handle.set_offset(saved_preview_offset);
        self.source_scroll_handle.set_offset(saved_source_offset);
    }
}

/// Match location inside the active document for `FindInDocument` (`Ctrl+F`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) struct SearchMatch {
    pub(super) byte_start: usize,
    pub(super) line: usize,
    pub(super) block_index: Option<usize>,
}

impl SpanMdApp {
    pub fn open_workspace_dir(
        &mut self,
        dir: PathBuf,
        auto_open_first_md: bool,
        options: ListDirOptions,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let (normalized, entries_res) = cx
                .background_executor()
                .spawn(async move {
                    let normalized = fs.normalize_path(&dir).await;
                    let entries = fs.list_dir_with_options(&normalized, options).await;
                    (normalized, entries)
                })
                .await;

            match entries_res {
                Ok(entries) => {
                    let first_md = if auto_open_first_md {
                        find_preferred_markdown(&entries)
                    } else {
                        None
                    };
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            view.workspace_root = Some(normalized);
                            view.dir_entries = entries;
                            if let Some(md_path) = first_md {
                                view.open_file_in_tab(md_path, true, window, cx);
                            } else {
                                view.sync_window_title_and_snapshot(window);
                                cx.notify();
                            }
                        });
                    });
                }
                Err(err) => {
                    let msg = format!("Failed to list workspace directory: {err}");
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            view.workspace_root = Some(normalized);
                            view.last_error = Some(msg.clone());
                            view.sync_window_title_and_snapshot(window);
                            cx.notify();
                        });
                    });
                }
            }
        })
        .detach();
    }

    pub fn open_file_in_tab(
        &mut self,
        path: PathBuf,
        replace_welcome: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let normalized = cx
                .background_executor()
                .spawn({
                    let fs = Arc::clone(&fs);
                    let p = path.clone();
                    async move { fs.normalize_path(&p).await }
                })
                .await;

            // Fast-path dedup before reading from disk.
            let already_open = cx
                .update_window(window_handle, |_, window, cx| {
                    this.update(cx, |view, cx| {
                        if let Some(existing_idx) = view
                            .tabs
                            .iter()
                            .position(|t| t.path.as_ref() == Some(&normalized))
                        {
                            view.active_tab = existing_idx;
                            view.recompute_search_matches();
                            view.sync_window_title_and_snapshot(window);
                            cx.notify();
                            return true;
                        }
                        false
                    })
                })
                .ok()
                .and_then(Result::ok)
                .unwrap_or(false);

            if already_open {
                return;
            }

            let read_res = cx
                .background_executor()
                .spawn({
                    let p = normalized.clone();
                    async move { fs.read_document(&p).await }
                })
                .await;

            match read_res {
                Ok(doc_file) => {
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            // Post-read dedup handles concurrent opens of the same canonical file.
                            if let Some(existing_idx) = view
                                .tabs
                                .iter()
                                .position(|t| t.path.as_ref() == Some(&doc_file.path))
                            {
                                view.active_tab = existing_idx;
                                view.tabs[existing_idx]
                                    .reload_content(&doc_file.content, doc_file.line_ending);
                                view.last_error = None;
                                view.recompute_search_matches();
                                view.schedule_assets_for_tab(existing_idx, true, window, cx);
                                view.sync_window_title_and_snapshot(window);
                                window.refresh();
                                cx.notify();
                                return;
                            }

                            let file_name = doc_file
                                .path
                                .file_name()
                                .map(|n| n.to_string_lossy().into_owned())
                                .unwrap_or_else(|| "Untitled.md".to_string());
                            let tab_id = view.next_tab_id;
                            view.next_tab_id += 1;

                            let tab = DocumentTab::from_content(
                                tab_id,
                                Some(doc_file.path.clone()),
                                file_name,
                                &doc_file.content,
                                doc_file.line_ending,
                            );

                            let is_only_welcome = replace_welcome
                                && view.tabs.len() == 1
                                && view.tabs[0].path.is_none();

                            let target_idx = if is_only_welcome {
                                view.tabs[0] = tab;
                                0
                            } else {
                                view.tabs.push(tab);
                                view.tabs.len() - 1
                            };

                            view.active_tab = target_idx;
                            view.last_error = None;
                            view.recompute_search_matches();
                            view.start_watcher_for_tab(target_idx, window, cx);
                            view.schedule_assets_for_tab(target_idx, false, window, cx);
                            view.sync_window_title_and_snapshot(window);
                            window.refresh();
                            cx.notify();
                        });
                    });
                }
                Err(err) => {
                    let msg = format!("Failed to open {}: {err}", normalized.display());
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
        })
        .detach();
    }

    pub(super) fn reload_tab(
        &mut self,
        tab_id: u64,
        from_watcher: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(path) = self
            .tabs
            .iter()
            .find(|t| t.id == tab_id)
            .and_then(|t| t.path.clone())
        else {
            return;
        };

        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let res = cx
                .background_executor()
                .spawn({
                    let p = path.clone();
                    async move { fs.read_document(&p).await }
                })
                .await;

            match res {
                Ok(doc_file) => {
                    let disk_serialized = doc_file.line_ending.apply(&doc_file.content).into_owned();
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            if let Some(idx) = view.tabs.iter().position(|t| t.id == tab_id) {
                                if from_watcher {
                                    let current_serialized =
                                        view.tabs[idx].buffer.to_serialized_string();
                                    if view.tabs[idx].buffer.is_dirty() {
                                        // Never clobber unsaved edits or wipe undo history on external disk writes.
                                        if disk_serialized != current_serialized {
                                            view.last_error = Some(
                                                "External disk edit detected while buffer has unsaved changes (Ctrl+R to reload or Ctrl+S to overwrite)"
                                                    .to_string(),
                                            );
                                            view.sync_window_title_and_snapshot(window);
                                            window.refresh();
                                            cx.notify();
                                        }
                                        return;
                                    }
                                    if view.tabs[idx].line_ending == doc_file.line_ending
                                        && disk_serialized == current_serialized
                                    {
                                        debug!(
                                            "Ignored watcher echo with identical disk content for {}",
                                            doc_file.path.display()
                                        );
                                        return;
                                    }
                                }
                                view.tabs[idx]
                                    .reload_content(&doc_file.content, doc_file.line_ending);
                                view.last_error = None;
                                view.recompute_search_matches();
                                view.schedule_assets_for_tab(idx, true, window, cx);
                                view.sync_window_title_and_snapshot(window);
                                window.refresh();
                                cx.notify();
                            }
                        });
                    });
                }
                Err(err) => {
                    let msg = format!("Failed to reload {}: {err}", path.display());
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
        })
        .detach();
    }

    fn start_watcher_for_tab(
        &mut self,
        tab_idx: usize,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(tab) = self.tabs.get_mut(tab_idx) else {
            return;
        };
        let Some(path) = tab.path.clone() else {
            return;
        };
        let tab_id = tab.id;
        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        let task = cx.spawn(async move |this, cx| {
            let watch_res = cx
                .background_executor()
                .spawn({
                    let fs = Arc::clone(&fs);
                    let p = path.clone();
                    async move { fs.watch(&p).await }
                })
                .await;

            let handle = match watch_res {
                Ok(handle) => handle,
                Err(err) => {
                    let msg = format!("File watch unavailable for {}: {err}", path.display());
                    warn!("{msg}");
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            view.last_error = Some(msg.clone());
                            view.sync_window_title_and_snapshot(window);
                            cx.notify();
                        });
                    });
                    return;
                }
            };

            let (_guard, rx) = handle.into_parts();
            while let Ok(ev) = rx.recv().await {
                let mut kind = ev.kind;
                // Brief debounce so atomic rename / multi-write bursts settle before re-reading.
                cx.background_executor()
                    .timer(Duration::from_millis(60))
                    .await;
                while let Ok(next_ev) = rx.try_recv() {
                    kind = next_ev.kind;
                }

                match kind {
                    WatchEventKind::Modified | WatchEventKind::Created => {
                        let _ = cx.update_window(window_handle, |_, window, cx| {
                            let _ = this.update(cx, |view, cx| {
                                view.reload_tab(tab_id, true, window, cx);
                            });
                        });
                    }
                    WatchEventKind::Removed => {
                        let msg = format!("Watched file was removed: {}", path.display());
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
            }
        });

        self.tabs[tab_idx]._watcher_task = Some(task);
    }

    pub(super) fn set_mode(&mut self, mode: EditorMode, window: &mut Window, cx: &mut Context<Self>) {
        self.editor_mode = mode;
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn jump_to_outline_item(
        &mut self,
        outline_idx: usize,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if let Some(tab) = self.tabs.get_mut(self.active_tab)
            && let Some(item) = tab.doc.outline.get(outline_idx).cloned()
        {
            tab.active_heading_idx = Some(outline_idx);
            let clamped = tab.buffer.clamp_cursor_byte(item.byte_span.start);
            tab.buffer.set_cursor(clamped);
            tab.sync_preview_to_cursor(self.editor_mode);
            let target_line = tab.buffer.byte_to_position(clamped).line;
            match self.editor_mode {
                EditorMode::Source => {
                    tab.scroll_source_to_line(target_line, &self.typography);
                }
                EditorMode::Split => {
                    tab.scroll_source_to_line(target_line, &self.typography);
                    tab.scroll_handle.scroll_to_item(item.block_index);
                }
                EditorMode::Read | EditorMode::LivePreview => {
                    tab.scroll_handle.scroll_to_item(item.block_index);
                }
            }
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    // --- In-document search ---

    pub(super) fn set_search_query(
        &mut self,
        query: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.search_open = true;
        self.search_query = query;
        self.active_search_match = 0;
        self.recompute_search_matches();
        self.scroll_to_active_search_match(window);
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn recompute_search_matches(&mut self) {
        self.search_matches.clear();
        if self.search_query.is_empty() {
            self.active_search_match = 0;
            return;
        }
        let Some(tab) = self.tabs.get(self.active_tab) else {
            return;
        };
        let text = tab.buffer.text();
        for range in find_case_insensitive_ranges(&text, &self.search_query) {
            let line = tab.buffer.byte_to_position(range.start).line;
            let block_index = tab.doc.block_index_for_byte_offset(range.start);
            self.search_matches.push(SearchMatch {
                byte_start: range.start,
                line,
                block_index,
            });
        }
        if self.active_search_match >= self.search_matches.len() {
            self.active_search_match = 0;
        }
    }

    fn scroll_to_active_search_match(&mut self, _window: &mut Window) {
        let Some(m) = self.search_matches.get(self.active_search_match).copied() else {
            return;
        };
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let clamped = tab.buffer.clamp_cursor_byte(m.byte_start);
            tab.buffer.set_cursor(clamped);
            match self.editor_mode {
                EditorMode::Source => tab.scroll_source_to_line(m.line, &self.typography),
                EditorMode::Split => {
                    tab.scroll_source_to_line(m.line, &self.typography);
                    if let Some(b) = m.block_index {
                        tab.scroll_handle.scroll_to_item(b);
                    }
                }
                EditorMode::Read | EditorMode::LivePreview => {
                    if let Some(b) = m.block_index {
                        tab.scroll_handle.scroll_to_item(b);
                    }
                }
            }
        }
    }

    pub(super) fn on_key_down(
        &mut self,
        event: &KeyDownEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.search_open {
            return;
        }
        let ks = &event.keystroke;
        if ks.modifiers.control || ks.modifiers.alt || ks.modifiers.platform {
            return;
        }
        match ks.key.as_str() {
            "escape" => {
                self.on_close_search(&CloseSearch, window, cx);
                cx.stop_propagation();
            }
            "backspace" => {
                self.search_query.pop();
                self.active_search_match = 0;
                self.recompute_search_matches();
                self.scroll_to_active_search_match(window);
                self.sync_window_title_and_snapshot(window);
                window.refresh();
                cx.notify();
                cx.stop_propagation();
            }
            "enter" => {
                if ks.modifiers.shift {
                    self.on_find_prev_match(&FindPrevMatch, window, cx);
                } else {
                    self.on_find_next_match(&FindNextMatch, window, cx);
                }
                cx.stop_propagation();
            }
            other => {
                let inserted: Option<String> = match &ks.key_char {
                    Some(ch) if !ch.is_empty() && !ch.chars().all(char::is_control) => {
                        Some(ch.clone())
                    }
                    _ if other == "space" => Some(" ".to_string()),
                    _ if other.chars().count() == 1 && !other.chars().all(char::is_control) => {
                        if ks.modifiers.shift {
                            Some(other.to_uppercase())
                        } else {
                            Some(other.to_string())
                        }
                    }
                    _ => None,
                };
                if let Some(ch) = inserted {
                    self.search_query.push_str(&ch);
                    self.active_search_match = 0;
                    self.recompute_search_matches();
                    self.scroll_to_active_search_match(window);
                    self.sync_window_title_and_snapshot(window);
                    window.refresh();
                    cx.notify();
                    cx.stop_propagation();
                }
            }
        }
    }

    // --- GPUI Action handlers ---

    pub(super) fn on_cycle_mode(
        &mut self,
        _: &CycleEditorMode,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let next = self.editor_mode.next_mode();
        self.set_mode(next, window, cx);
    }

    pub(super) fn on_set_mode_read(
        &mut self,
        _: &SetModeRead,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.set_mode(EditorMode::Read, window, cx);
    }

    pub(super) fn on_set_mode_source(
        &mut self,
        _: &SetModeSource,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.set_mode(EditorMode::Source, window, cx);
    }

    pub(super) fn on_set_mode_split(
        &mut self,
        _: &SetModeSplit,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.set_mode(EditorMode::Split, window, cx);
    }

    pub(super) fn on_set_mode_live_preview(
        &mut self,
        _: &SetModeLivePreview,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.set_mode(EditorMode::LivePreview, window, cx);
    }

    pub(super) fn on_open_file(
        &mut self,
        _: &OpenFile,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let start_dir = self.workspace_root.clone();
        let window_handle = window.window_handle();
        cx.spawn(async move |this, cx| {
            let picked = cx
                .background_executor()
                .spawn(async move {
                    smol::unblock(move || {
                        let mut dialog = rfd::FileDialog::new()
                            .add_filter("Markdown", &["md", "markdown", "mdx", "txt"]);
                        if let Some(dir) = start_dir {
                            dialog = dialog.set_directory(dir);
                        }
                        dialog.pick_file()
                    })
                    .await
                })
                .await;

            if let Some(path) = picked {
                let _ = cx.update_window(window_handle, |_, window, cx| {
                    let _ = this.update(cx, |view, cx| {
                        view.open_file_in_tab(path, false, window, cx);
                    });
                });
            }
        })
        .detach();
    }

    pub(super) fn on_find_in_document(
        &mut self,
        _: &FindInDocument,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.search_open = true;
        window.focus(&self.focus_handle, cx);
        self.recompute_search_matches();
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn on_find_next_match(
        &mut self,
        _: &FindNextMatch,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.search_matches.is_empty() {
            self.active_search_match = (self.active_search_match + 1) % self.search_matches.len();
            self.scroll_to_active_search_match(window);
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_find_prev_match(
        &mut self,
        _: &FindPrevMatch,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.search_matches.is_empty() {
            let len = self.search_matches.len();
            self.active_search_match = (self.active_search_match + len - 1) % len;
            self.scroll_to_active_search_match(window);
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_close_search(
        &mut self,
        _: &CloseSearch,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.search_open {
            self.search_open = false;
            self.search_query.clear();
            self.search_matches.clear();
            self.active_search_match = 0;
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_toggle_sidebar(
        &mut self,
        _: &ToggleSidebar,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.sidebar_visible = !self.sidebar_visible;
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn on_toggle_outline(
        &mut self,
        _: &ToggleOutline,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.outline_visible = !self.outline_visible;
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn on_reload_document(
        &mut self,
        _: &ReloadDocument,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if let Some(tab_id) = self.tabs.get(self.active_tab).map(|t| t.id) {
            self.reload_tab(tab_id, false, window, cx);
        }
    }

    pub(super) fn on_next_tab(
        &mut self,
        _: &NextTab,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.tabs.len() > 1 {
            self.active_tab = (self.active_tab + 1) % self.tabs.len();
            self.recompute_search_matches();
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_prev_tab(
        &mut self,
        _: &PrevTab,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.tabs.len() > 1 {
            self.active_tab = (self.active_tab + self.tabs.len() - 1) % self.tabs.len();
            self.recompute_search_matches();
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_close_tab(
        &mut self,
        _: &CloseTab,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.tabs.len() > 1 {
            let removed = self.active_tab;
            self.tabs.remove(removed);
            if self.active_tab >= self.tabs.len() {
                self.active_tab = self.tabs.len() - 1;
            }
            if let Some(split_idx) = self.split_tab {
                if split_idx == removed {
                    self.split_tab = None;
                } else if split_idx > removed {
                    self.split_tab = Some(split_idx - 1);
                }
            }
            self.recompute_search_matches();
            self.sync_window_title_and_snapshot(window);
            window.refresh();
            cx.notify();
        }
    }

    pub(super) fn on_toggle_split_pane(
        &mut self,
        _: &ToggleSplitPane,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.split_tab.is_some() {
            self.split_tab = None;
        } else {
            let other = if self.tabs.len() > 1 {
                (self.active_tab + 1) % self.tabs.len()
            } else {
                self.active_tab
            };
            self.split_tab = Some(other);
        }
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn on_jump_next_heading(
        &mut self,
        _: &JumpToNextHeading,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let len = self
            .tabs
            .get(self.active_tab)
            .map(|t| t.doc.outline.len())
            .unwrap_or(0);
        if len == 0 {
            return;
        }
        let next = self
            .tabs
            .get(self.active_tab)
            .and_then(|t| t.active_heading_idx)
            .map(|i| (i + 1) % len)
            .unwrap_or(0);
        self.jump_to_outline_item(next, window, cx);
    }

    pub(super) fn on_jump_prev_heading(
        &mut self,
        _: &JumpToPrevHeading,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let len = self
            .tabs
            .get(self.active_tab)
            .map(|t| t.doc.outline.len())
            .unwrap_or(0);
        if len == 0 {
            return;
        }
        let prev = self
            .tabs
            .get(self.active_tab)
            .and_then(|t| t.active_heading_idx)
            .map(|i| (i + len - 1) % len)
            .unwrap_or(len - 1);
        self.jump_to_outline_item(prev, window, cx);
    }

    pub(super) fn on_force_repaint(
        &mut self,
        _: &ForceRepaint,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    pub(super) fn on_quit(&mut self, _: &Quit, _window: &mut Window, cx: &mut Context<Self>) {
        cx.quit();
    }
}

/// Prefer `README.md` (case-insensitive) when opening a directory, else the first `.md` file.
fn find_preferred_markdown(entries: &[DirEntry]) -> Option<PathBuf> {
    for e in entries {
        if !e.is_dir && e.name.eq_ignore_ascii_case("readme.md") {
            return Some(e.path.clone());
        }
    }
    find_first_markdown_recursive(entries)
}

fn find_first_markdown_recursive(entries: &[DirEntry]) -> Option<PathBuf> {
    for e in entries {
        if !e.is_dir
            && e.path
                .extension()
                .and_then(|s| s.to_str())
                .map(|ext| matches!(ext.to_ascii_lowercase().as_str(), "md" | "markdown"))
                .unwrap_or(false)
        {
            return Some(e.path.clone());
        }
    }
    for e in entries {
        if e.is_dir
            && let Some(found) = find_first_markdown_recursive(&e.children)
        {
            return Some(found);
        }
    }
    None
}
