use std::ops::Range;
use std::sync::Arc;

use gpui_kit::{
    AppContext, Bounds, Context, EntityInputHandler, MouseButton, MouseDownEvent, MouseMoveEvent,
    MouseUpEvent, Pixels, Point, ScrollEvent, UTF16Selection, Window,
};
use spanmd_core::{EditDelta, EditorMode, LivePreviewState, MarkdownDocument, Selection};
use tracing::warn;

use crate::actions::{
    DeleteBackward, DeleteForward, EditorCopy, EditorCut, EditorPaste, FormatBold,
    FormatInlineCode, FormatItalic, InsertNewline, InsertTab, MoveDown, MoveEnd, MoveHome,
    MoveLeft, MoveRight, MoveUp, MoveWordLeft, MoveWordRight, PageDown, PageUp, Redo, SaveDocument,
    SelectAll, SelectDown, SelectEnd, SelectHome, SelectLeft, SelectRight, SelectUp,
    SelectWordLeft, SelectWordRight, Undo,
};
use crate::clipboard::{
    ClipboardPayload, read_system_clipboard_blocking, write_system_clipboard_text_blocking,
};
use crate::editor_input::{SOURCE_PADDING_Y, editor_line_height};

use super::SpanMdApp;
use super::tabs::SplitSyncOrigin;

impl EntityInputHandler for SpanMdApp {
    fn text_for_range(
        &mut self,
        range_utf16: Range<usize>,
        adjusted_range: &mut Option<Range<usize>>,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) -> Option<String> {
        let tab = self.tabs.get(self.active_tab)?;
        let byte_range = tab.buffer.utf16_range_to_byte_range(range_utf16);
        *adjusted_range = Some(tab.buffer.byte_range_to_utf16_range(byte_range.clone()));
        Some(tab.buffer.slice_bytes(byte_range))
    }

    fn selected_text_range(
        &mut self,
        _ignore_disabled_input: bool,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) -> Option<UTF16Selection> {
        let tab = self.tabs.get(self.active_tab)?;
        let sel = tab.buffer.selection();
        let range = tab.buffer.byte_range_to_utf16_range(sel.range());
        Some(UTF16Selection {
            range,
            reversed: sel.is_reversed(),
        })
    }

    fn marked_text_range(
        &self,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) -> Option<Range<usize>> {
        self.tabs.get(self.active_tab)?.buffer.marked_range_utf16()
    }

    fn unmark_text(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            tab.buffer.unmark_text();
        }
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    fn replace_text_in_range(
        &mut self,
        range_utf16: Option<Range<usize>>,
        new_text: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            match tab.buffer.replace_text_in_utf16_range(range_utf16, new_text) {
                Ok(delta) => Some(delta),
                Err(err) => {
                    self.last_error = Some(format!("Edit error: {err}"));
                    None
                }
            }
        } else {
            None
        };
        self.after_buffer_edit(delta, window, cx);
    }

    fn replace_and_mark_text_in_range(
        &mut self,
        range_utf16: Option<Range<usize>>,
        new_text: &str,
        new_selected_range_utf16: Option<Range<usize>>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            match tab.buffer.replace_and_mark_text_in_range(
                range_utf16,
                new_text,
                new_selected_range_utf16,
            ) {
                Ok(delta) => Some(delta),
                Err(err) => {
                    self.last_error = Some(format!("IME preedit error: {err}"));
                    None
                }
            }
        } else {
            None
        };
        self.after_buffer_edit(delta, window, cx);
    }

    fn bounds_for_range(
        &mut self,
        range_utf16: Range<usize>,
        _element_bounds: Bounds<Pixels>,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) -> Option<Bounds<Pixels>> {
        let tab = self.tabs.get(self.active_tab)?;
        let byte_range = tab.buffer.utf16_range_to_byte_range(range_utf16);
        let snap = tab.editor_layout.lock();
        snap.bounds_for_byte_range(byte_range)
    }

    fn character_index_for_point(
        &mut self,
        point: Point<Pixels>,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) -> Option<usize> {
        let tab = self.tabs.get(self.active_tab)?;
        let byte_offset = tab.editor_layout.lock().byte_offset_for_point(point)?;
        Some(tab.buffer.byte_to_utf16_offset(byte_offset))
    }

    fn set_selected_text_range(
        &mut self,
        range_utf16: Range<usize>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let byte_range = tab.buffer.utf16_range_to_byte_range(range_utf16);
            tab.buffer
                .set_selection(Selection::new(byte_range.start, byte_range.end));
        }
        self.after_cursor_move(window, cx);
    }

    fn text_length_utf16(&mut self, _window: &mut Window, _cx: &mut Context<Self>) -> Option<usize> {
        let tab = self.tabs.get(self.active_tab)?;
        Some(tab.buffer.byte_to_utf16_offset(tab.buffer.len_bytes()))
    }

    fn accepts_text_input(&self, _window: &mut Window, _cx: &mut Context<Self>) -> bool {
        self.editor_mode.is_editable() && !self.search_open
    }
}

impl SpanMdApp {
    /// Synchronize parsed AST, incremental syntax tree, Split preview scroll, viewport caret
    /// visibility, assets, window title, and automation snapshot after any text mutation.
    pub(super) fn after_buffer_edit(
        &mut self,
        delta: Option<EditDelta>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let tab_idx = self.active_tab;
        if let Some(tab) = self.tabs.get_mut(tab_idx) {
            tab.doc = MarkdownDocument::parse_buffer(&tab.buffer);
            tab.syntax_tree
                .sync_with_buffer(&tab.buffer, delta.as_ref());
            let cursor = tab.cursor_byte();
            tab.active_heading_idx = tab.doc.outline_index_at_byte(cursor);
            tab.sync_preview_to_cursor(self.editor_mode);
            if matches!(self.editor_mode, EditorMode::Source | EditorMode::Split) {
                tab.ensure_source_caret_visible(&self.typography);
            }
        }
        self.recompute_search_matches();
        self.schedule_assets_for_tab(tab_idx, false, window, cx);
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    /// Synchronize Split preview scroll, viewport caret visibility, active heading, and
    /// automation snapshot after cursor movement.
    pub(super) fn after_cursor_move(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let cursor = tab.cursor_byte();
            tab.active_heading_idx = tab.doc.outline_index_at_byte(cursor);
            tab.sync_preview_to_cursor(self.editor_mode);
            if matches!(self.editor_mode, EditorMode::Source | EditorMode::Split) {
                tab.ensure_source_caret_visible(&self.typography);
            }
        }
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    /// Activate a specific block (used by clicking blocks in `LivePreview` / `Split` preview
    /// and by `spmdctl action editor.activate_block:<idx>`).
    pub(super) fn activate_block_index(
        &mut self,
        block_idx: usize,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<(), String> {
        let Some(tab) = self.tabs.get_mut(self.active_tab) else {
            return Err("no active tab".to_string());
        };
        if block_idx >= tab.doc.block_count() {
            return Err(format!(
                "block index {block_idx} out of range (len={})",
                tab.doc.block_count()
            ));
        }

        if let Some((_, new_cursor)) =
            LivePreviewState::activate_block(&tab.doc, &tab.buffer, block_idx)
        {
            tab.buffer.set_cursor(new_cursor);
            tab.preview_sync_block = Some(block_idx);
            let target_line = tab.doc.line_for_block_index(block_idx);
            if matches!(self.editor_mode, EditorMode::Source | EditorMode::Split) {
                tab.scroll_source_to_line(target_line, &self.typography);
            }
            if matches!(self.editor_mode, EditorMode::LivePreview | EditorMode::Read) {
                tab.scroll_handle.scroll_to_item(block_idx);
            }
        }
        window.focus(&self.focus_handle, cx);
        self.after_cursor_move(window, cx);
        Ok(())
    }

    // --- Bidirectional Split scroll synchronization ---

    pub(super) fn on_source_pane_scroll_wheel(
        &mut self,
        _: &ScrollEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.editor_mode != EditorMode::Split {
            return;
        }
        let window_handle = window.window_handle();
        cx.spawn(async move |this, cx| {
            let _ = cx.update_window(window_handle, |_, window, cx| {
                let _ = this.update(cx, |view, cx| {
                    view.sync_split_scroll_from_source(window, cx);
                });
            });
        })
        .detach();
    }

    pub(super) fn on_preview_pane_scroll_wheel(
        &mut self,
        _: &ScrollEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.editor_mode != EditorMode::Split {
            return;
        }
        let window_handle = window.window_handle();
        cx.spawn(async move |this, cx| {
            let _ = cx.update_window(window_handle, |_, window, cx| {
                let _ = this.update(cx, |view, cx| {
                    view.sync_split_scroll_from_preview(window, cx);
                });
            });
        })
        .detach();
    }

    /// Synchronize the `Split` preview pane to match the top visible line in the Source pane.
    pub(super) fn sync_split_scroll_from_source(
        &mut self,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.editor_mode != EditorMode::Split {
            return;
        }
        let Some(tab) = self.tabs.get_mut(self.active_tab) else {
            return;
        };
        if tab.split_sync_guard == Some(SplitSyncOrigin::FromPreview) {
            return;
        }
        let scroll_y = (-f32::from(tab.source_scroll_handle.offset().y)).max(0.0);
        let line_h = editor_line_height(&self.typography);
        let top_line = ((scroll_y - SOURCE_PADDING_Y).max(0.0) / line_h).floor() as usize;
        let Some(block_idx) = tab.doc.block_index_for_line(top_line) else {
            return;
        };
        if tab.preview_sync_block == Some(block_idx) {
            return;
        }
        tab.split_sync_guard = Some(SplitSyncOrigin::FromSource);
        tab.preview_sync_block = Some(block_idx);
        tab.scroll_handle.scroll_to_top_of_item(block_idx);
        tab.split_sync_guard = None;
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    /// Synchronize the `Split` source pane to match the top visible block in the Preview pane.
    pub(super) fn sync_split_scroll_from_preview(
        &mut self,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.editor_mode != EditorMode::Split {
            return;
        }
        let Some(tab) = self.tabs.get_mut(self.active_tab) else {
            return;
        };
        if tab.split_sync_guard == Some(SplitSyncOrigin::FromSource) {
            return;
        }
        let top_block = tab.scroll_handle.top_item();
        if top_block >= tab.doc.block_count() {
            return;
        }
        let target_line = tab.doc.line_for_block_index(top_block);
        tab.split_sync_guard = Some(SplitSyncOrigin::FromPreview);
        tab.preview_sync_block = Some(top_block);
        tab.scroll_source_to_line(target_line, &self.typography);
        tab.split_sync_guard = None;
        self.sync_window_title_and_snapshot(window);
        window.refresh();
        cx.notify();
    }

    // --- Pointer selection in editor surface ---

    fn editor_byte_offset_at(&self, pos: Point<Pixels>) -> Option<usize> {
        self.tabs
            .get(self.active_tab)?
            .editor_layout
            .lock()
            .byte_offset_for_point(pos)
    }

    pub(super) fn on_editor_mouse_down(
        &mut self,
        event: &MouseDownEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if event.button != MouseButton::Left || !self.editor_mode.is_editable() {
            return;
        }
        window.focus(&self.focus_handle, cx);
        let Some(byte_offset) = self.editor_byte_offset_at(event.position) else {
            return;
        };
        let Some(tab) = self.tabs.get_mut(self.active_tab) else {
            return;
        };

        let new_sel = if event.modifiers.shift {
            Selection::new(tab.buffer.selection().anchor, byte_offset)
        } else {
            Selection::caret(byte_offset)
        };
        tab.buffer.set_selection(new_sel);
        self.is_selecting_editor = true;
        self.after_cursor_move(window, cx);
    }

    pub(super) fn on_editor_mouse_move(
        &mut self,
        event: &MouseMoveEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.is_selecting_editor || !self.editor_mode.is_editable() {
            return;
        }
        if event.pressed_button != Some(MouseButton::Left) {
            self.is_selecting_editor = false;
            return;
        }
        let Some(byte_offset) = self.editor_byte_offset_at(event.position) else {
            return;
        };
        let Some(tab) = self.tabs.get_mut(self.active_tab) else {
            return;
        };
        let anchor = tab.buffer.selection().anchor;
        tab.buffer.set_selection(Selection::new(anchor, byte_offset));
        self.after_cursor_move(window, cx);
    }

    pub(super) fn on_editor_mouse_up(
        &mut self,
        _event: &MouseUpEvent,
        _window: &mut Window,
        _cx: &mut Context<Self>,
    ) {
        self.is_selecting_editor = false;
    }

    // --- Save, Undo/Redo, Formatting & Clipboard ---

    pub(super) fn on_save_document(
        &mut self,
        _: &SaveDocument,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(tab) = self.tabs.get(self.active_tab) else {
            return;
        };
        let Some(path) = tab.path.clone() else {
            self.last_error = Some("Cannot save untitled document without a file path".to_string());
            self.sync_window_title_and_snapshot(window);
            cx.notify();
            return;
        };

        let tab_id = tab.id;
        let line_ending = tab.line_ending;
        let content = tab.buffer.to_serialized_string();
        let saved_rev = tab.buffer.revision();

        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let write_res = cx
                .background_executor()
                .spawn({
                    let p = path.clone();
                    async move { fs.write_document(&p, &content, line_ending).await }
                })
                .await;

            match write_res {
                Ok(()) => {
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            if let Some(tab) = view.tabs.iter_mut().find(|t| t.id == tab_id) {
                                if tab.buffer.revision() == saved_rev {
                                    tab.buffer.mark_saved();
                                }
                                view.last_error = None;
                                view.sync_window_title_and_snapshot(window);
                                window.refresh();
                                cx.notify();
                            }
                        });
                    });
                }
                Err(err) => {
                    let msg = format!("Failed to save {}: {err}", path.display());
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

    pub(super) fn on_undo(&mut self, _: &Undo, window: &mut Window, cx: &mut Context<Self>) {
        if !self.editor_mode.is_editable() {
            return;
        }
        let changed = self
            .tabs
            .get_mut(self.active_tab)
            .map(|tab| tab.buffer.undo().is_some())
            .unwrap_or(false);
        if changed {
            self.after_buffer_edit(None, window, cx);
        }
    }

    pub(super) fn on_redo(&mut self, _: &Redo, window: &mut Window, cx: &mut Context<Self>) {
        if !self.editor_mode.is_editable() {
            return;
        }
        let changed = self
            .tabs
            .get_mut(self.active_tab)
            .map(|tab| tab.buffer.redo().is_some())
            .unwrap_or(false);
        if changed {
            self.after_buffer_edit(None, window, cx);
        }
    }

    pub(super) fn on_format_bold(
        &mut self,
        _: &FormatBold,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.apply_inline_wrap("**", window, cx);
    }

    pub(super) fn on_format_italic(
        &mut self,
        _: &FormatItalic,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.apply_inline_wrap("*", window, cx);
    }

    pub(super) fn on_format_inline_code(
        &mut self,
        _: &FormatInlineCode,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.apply_inline_wrap("`", window, cx);
    }

    fn apply_inline_wrap(&mut self, marker: &str, window: &mut Window, cx: &mut Context<Self>) {
        if !self.editor_mode.is_editable() {
            return;
        }
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let range = tab.buffer.selection().range();
            match tab.buffer.toggle_inline_wrap(range, marker) {
                Ok((_, delta)) => Some(delta),
                Err(err) => {
                    self.last_error = Some(format!("Format error: {err}"));
                    None
                }
            }
        } else {
            None
        };
        if delta.is_some() {
            self.after_buffer_edit(delta, window, cx);
        }
    }

    pub(super) fn on_select_all(
        &mut self,
        _: &SelectAll,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() {
            return;
        }
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            tab.buffer.select_all();
        }
        self.after_cursor_move(window, cx);
    }

    pub(super) fn on_editor_copy(
        &mut self,
        _: &EditorCopy,
        _window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(text) = self
            .tabs
            .get(self.active_tab)
            .map(|t| t.buffer.selected_text())
            .filter(|s| !s.is_empty())
        else {
            return;
        };
        self.internal_clipboard_text = Some(text.clone());
        cx.background_executor()
            .spawn(async move {
                let _ = smol::unblock(move || write_system_clipboard_text_blocking(&text)).await;
            })
            .detach();
    }

    pub(super) fn on_editor_cut(
        &mut self,
        _: &EditorCut,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() {
            return;
        }
        self.on_editor_copy(&EditorCopy, window, cx);
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();
            if !sel.is_empty() {
                tab.buffer.replace_byte_range(sel.range(), "").ok()
            } else {
                None
            }
        } else {
            None
        };
        if delta.is_some() {
            self.after_buffer_edit(delta, window, cx);
        }
    }

    pub(super) fn on_editor_paste(
        &mut self,
        _: &EditorPaste,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() {
            return;
        }
        let fallback_text = self.internal_clipboard_text.clone();
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let payload_res = cx
                .background_executor()
                .spawn(async move { smol::unblock(read_system_clipboard_blocking).await })
                .await;

            let _ = cx.update_window(window_handle, |_, window, cx| {
                let _ = this.update(cx, |view, cx| match payload_res {
                    Ok(ClipboardPayload::ImagePng(png_bytes)) => {
                        view.save_and_insert_pasted_image(png_bytes, window, cx);
                    }
                    Ok(ClipboardPayload::Text(text)) => {
                        view.insert_plain_text_at_selection(&text, window, cx);
                    }
                    Ok(ClipboardPayload::Empty) => {
                        if let Some(text) = fallback_text {
                            view.insert_plain_text_at_selection(&text, window, cx);
                        }
                    }
                    Err(err) => {
                        let msg = format!("System clipboard error: {err}");
                        warn!("{msg}");
                        view.last_error = Some(msg);
                        if let Some(text) = fallback_text {
                            view.insert_plain_text_at_selection(&text, window, cx);
                        } else {
                            view.sync_window_title_and_snapshot(window);
                            cx.notify();
                        }
                    }
                });
            });
        })
        .detach();
    }

    /// Save PNG bytes via `WorkspaceFs::save_pasted_image` on `cx.background_executor()`,
    /// insert `![pasted image](./assets/<file>.png)` at cursor, and render the image live.
    pub(super) fn save_and_insert_pasted_image(
        &mut self,
        png_bytes: Vec<u8>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(tab) = self.tabs.get(self.active_tab) else {
            return;
        };
        let Some(doc_path) = tab.path.clone() else {
            self.last_error = Some("Save document to disk before pasting images".to_string());
            self.sync_window_title_and_snapshot(window);
            cx.notify();
            return;
        };

        let tab_id = tab.id;
        let fs = Arc::clone(&self.fs);
        let window_handle = window.window_handle();

        cx.spawn(async move |this, cx| {
            let save_res = cx
                .background_executor()
                .spawn(async move { fs.save_pasted_image(&doc_path, &png_bytes).await })
                .await;

            match save_res {
                Ok((_abs_path, rel_link)) => {
                    let _ = cx.update_window(window_handle, |_, window, cx| {
                        let _ = this.update(cx, |view, cx| {
                            if let Some(idx) = view.tabs.iter().position(|t| t.id == tab_id) {
                                view.active_tab = idx;
                                let md_img = format!("![pasted image]({rel_link})");
                                view.insert_plain_text_at_selection(&md_img, window, cx);
                            }
                        });
                    });
                }
                Err(err) => {
                    let msg = format!("Failed to save pasted image: {err}");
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

    pub(super) fn insert_plain_text_at_selection(
        &mut self,
        text: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let range = tab.buffer.selection().range();
            match tab.buffer.replace_byte_range(range, text) {
                Ok(delta) => Some(delta),
                Err(err) => {
                    self.last_error = Some(format!("Insert error: {err}"));
                    None
                }
            }
        } else {
            None
        };
        if delta.is_some() {
            self.after_buffer_edit(delta, window, cx);
        }
    }

    // --- Backspace, Delete, Enter, Tab ---

    pub(super) fn on_delete_backward(
        &mut self,
        _: &DeleteBackward,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();
            tab.buffer.delete_backward(sel).ok().and_then(|(_, d)| d)
        } else {
            None
        };
        if delta.is_some() {
            self.after_buffer_edit(delta, window, cx);
        }
    }

    pub(super) fn on_delete_forward(
        &mut self,
        _: &DeleteForward,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        let delta = if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();
            tab.buffer.delete_forward(sel).ok().and_then(|(_, d)| d)
        } else {
            None
        };
        if delta.is_some() {
            self.after_buffer_edit(delta, window, cx);
        }
    }

    pub(super) fn on_insert_newline(
        &mut self,
        _: &InsertNewline,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        self.insert_plain_text_at_selection("\n", window, cx);
    }

    pub(super) fn on_insert_tab(
        &mut self,
        _: &InsertTab,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        self.insert_plain_text_at_selection("    ", window, cx);
    }

    // --- Keyboard cursor & selection navigation ---

    fn move_cursor_horizontal(
        &mut self,
        forward: bool,
        by_word: bool,
        extend_selection: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();
            let new_head = if !extend_selection && !sel.is_empty() && !by_word {
                if forward { sel.end() } else { sel.start() }
            } else if forward {
                if by_word {
                    tab.buffer.next_word_boundary(sel.head)
                } else {
                    tab.buffer.next_char_boundary(sel.head)
                }
            } else if by_word {
                tab.buffer.prev_word_boundary(sel.head)
            } else {
                tab.buffer.prev_char_boundary(sel.head)
            };
            let next_sel = if extend_selection {
                Selection::new(sel.anchor, new_head)
            } else {
                Selection::caret(new_head)
            };
            tab.buffer.set_selection(next_sel);
        }
        self.after_cursor_move(window, cx);
    }

    fn move_cursor_vertical(
        &mut self,
        delta_lines: isize,
        extend_selection: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();

            // LivePreview seamless active-block boundary stepping on Up/Down.
            if self.editor_mode == EditorMode::LivePreview && !extend_selection {
                let live = LivePreviewState::compute(&tab.doc, &tab.buffer, sel.head);
                if delta_lines < 0
                    && live.is_on_first_line_of_active_block()
                    && let Some((_, next_cursor)) = live.step_to_prev_block(&tab.doc, &tab.buffer)
                {
                    tab.buffer.set_cursor(next_cursor);
                    if let Some(b) = tab.doc.block_index_for_byte_offset(next_cursor) {
                        tab.scroll_handle.scroll_to_item(b);
                    }
                    self.after_cursor_move(window, cx);
                    return;
                }
                if delta_lines > 0
                    && live.is_on_last_line_of_active_block()
                    && let Some((_, next_cursor)) = live.step_to_next_block(&tab.doc, &tab.buffer)
                {
                    tab.buffer.set_cursor(next_cursor);
                    if let Some(b) = tab.doc.block_index_for_byte_offset(next_cursor) {
                        tab.scroll_handle.scroll_to_item(b);
                    }
                    self.after_cursor_move(window, cx);
                    return;
                }
            }

            let (line, col) = tab.buffer.byte_to_line_col(sel.head);
            let max_line = tab.buffer.len_lines().saturating_sub(1);
            let target_line = (line as isize + delta_lines).clamp(0, max_line as isize) as usize;
            let new_head = tab.buffer.line_col_to_byte(target_line, col);
            let next_sel = if extend_selection {
                Selection::new(sel.anchor, new_head)
            } else {
                Selection::caret(new_head)
            };
            tab.buffer.set_selection(next_sel);
        }
        self.after_cursor_move(window, cx);
    }

    fn move_cursor_line_edge(
        &mut self,
        to_end: bool,
        extend_selection: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if !self.editor_mode.is_editable() || self.search_open {
            return;
        }
        if let Some(tab) = self.tabs.get_mut(self.active_tab) {
            let sel = tab.buffer.selection();
            let (line, _) = tab.buffer.byte_to_line_col(sel.head);
            let new_head = if to_end {
                tab.buffer.line_end_byte(line)
            } else {
                tab.buffer.line_start_byte(line)
            };
            let next_sel = if extend_selection {
                Selection::new(sel.anchor, new_head)
            } else {
                Selection::caret(new_head)
            };
            tab.buffer.set_selection(next_sel);
        }
        self.after_cursor_move(window, cx);
    }

    pub(super) fn on_move_left(&mut self, _: &MoveLeft, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_horizontal(false, false, false, w, cx);
    }
    pub(super) fn on_move_right(&mut self, _: &MoveRight, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_horizontal(true, false, false, w, cx);
    }
    pub(super) fn on_move_word_left(
        &mut self,
        _: &MoveWordLeft,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(false, true, false, w, cx);
    }
    pub(super) fn on_move_word_right(
        &mut self,
        _: &MoveWordRight,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(true, true, false, w, cx);
    }
    pub(super) fn on_move_up(&mut self, _: &MoveUp, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_vertical(-1, false, w, cx);
    }
    pub(super) fn on_move_down(&mut self, _: &MoveDown, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_vertical(1, false, w, cx);
    }
    pub(super) fn on_page_up(&mut self, _: &PageUp, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_vertical(-15, false, w, cx);
    }
    pub(super) fn on_page_down(&mut self, _: &PageDown, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_vertical(15, false, w, cx);
    }
    pub(super) fn on_move_home(&mut self, _: &MoveHome, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_line_edge(false, false, w, cx);
    }
    pub(super) fn on_move_end(&mut self, _: &MoveEnd, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_line_edge(true, false, w, cx);
    }
    pub(super) fn on_select_left(
        &mut self,
        _: &SelectLeft,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(false, false, true, w, cx);
    }
    pub(super) fn on_select_right(
        &mut self,
        _: &SelectRight,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(true, false, true, w, cx);
    }
    pub(super) fn on_select_word_left(
        &mut self,
        _: &SelectWordLeft,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(false, true, true, w, cx);
    }
    pub(super) fn on_select_word_right(
        &mut self,
        _: &SelectWordRight,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_horizontal(true, true, true, w, cx);
    }
    pub(super) fn on_select_up(&mut self, _: &SelectUp, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_vertical(-1, true, w, cx);
    }
    pub(super) fn on_select_down(
        &mut self,
        _: &SelectDown,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_vertical(1, true, w, cx);
    }
    pub(super) fn on_select_home(
        &mut self,
        _: &SelectHome,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.move_cursor_line_edge(false, true, w, cx);
    }
    pub(super) fn on_select_end(&mut self, _: &SelectEnd, w: &mut Window, cx: &mut Context<Self>) {
        self.move_cursor_line_edge(true, true, w, cx);
    }
}
