use std::path::PathBuf;

use gpui_kit::{Context, EntityInputHandler, Window, point, px};
use spanmd_automation::actions as auto_actions;
use spanmd_core::{EditorMode, Selection};

use crate::actions::{
    CloseSearch, CloseTab, CycleEditorMode, EditorCopy, EditorCut, EditorPaste, FindNextMatch,
    FindPrevMatch, FormatBold, FormatInlineCode, FormatItalic, NextTab, OpenFile, PrevTab, Redo,
    ReloadDocument, SaveDocument, SelectAll, SetModeLivePreview, SetModeRead, SetModeSource,
    SetModeSplit, ToggleOutline, ToggleSidebar, ToggleSplitPane, Undo,
};
use crate::svg_raster::decode_base64;

use super::SpanMdApp;

/// Command routed from the `spanmd-automation` IPC thread to the GPUI foreground executor.
pub struct AutomationCommand {
    pub action: String,
    pub reply: smol::channel::Sender<Result<serde_json::Value, String>>,
}

/// Typed representation of every automation action supported by `spmdctl action <name>`.
#[derive(Debug, Clone, PartialEq)]
pub enum IpcAction {
    ForceRepaint,
    CycleMode,
    SetMode(EditorMode),
    ToggleSidebar,
    ToggleOutline,
    ReloadDocument,
    OpenFileDialog,
    NextTab,
    PrevTab,
    CloseTab,
    ToggleSplitPane,
    JumpOutline(usize),
    OpenFilePath(PathBuf),
    ScrollY(f32),
    SearchFind(String),
    SearchNext,
    SearchPrev,
    SearchClose,
    // M3 editing, formatting, IME & clipboard actions
    Save,
    Undo,
    Redo,
    Bold,
    Italic,
    InlineCode,
    SelectAll,
    Copy,
    Cut,
    Paste,
    InsertText(String),
    SetCursor(usize),
    SelectRange(usize, usize),
    ActivateBlock(usize),
    ImePreedit(String),
    ImeCommit(String),
    PasteImageBase64(String),
}

impl IpcAction {
    /// Parse a wire-level `spmdctl action <name>` string into a typed [`IpcAction`].
    pub fn parse(raw: &str) -> Result<Self, String> {
        match raw {
            auto_actions::WINDOW_FORCE_REPAINT => Ok(Self::ForceRepaint),
            "editor.cycle_mode" => Ok(Self::CycleMode),
            "editor.mode.read" => Ok(Self::SetMode(EditorMode::Read)),
            "editor.mode.source" => Ok(Self::SetMode(EditorMode::Source)),
            "editor.mode.split" => Ok(Self::SetMode(EditorMode::Split)),
            "editor.mode.live_preview" => Ok(Self::SetMode(EditorMode::LivePreview)),
            "workspace.toggle_sidebar" => Ok(Self::ToggleSidebar),
            "workspace.toggle_outline" => Ok(Self::ToggleOutline),
            "document.reload" => Ok(Self::ReloadDocument),
            "file.open_dialog" => Ok(Self::OpenFileDialog),
            "tabs.next" => Ok(Self::NextTab),
            "tabs.prev" => Ok(Self::PrevTab),
            "tabs.close" => Ok(Self::CloseTab),
            "pane.toggle_split" => Ok(Self::ToggleSplitPane),
            "search.next" => Ok(Self::SearchNext),
            "search.prev" => Ok(Self::SearchPrev),
            "search.close" => Ok(Self::SearchClose),
            "editor.save" => Ok(Self::Save),
            "editor.undo" => Ok(Self::Undo),
            "editor.redo" => Ok(Self::Redo),
            "editor.bold" => Ok(Self::Bold),
            "editor.italic" => Ok(Self::Italic),
            "editor.inline_code" => Ok(Self::InlineCode),
            "editor.select_all" => Ok(Self::SelectAll),
            "editor.copy" => Ok(Self::Copy),
            "editor.cut" => Ok(Self::Cut),
            "editor.paste" => Ok(Self::Paste),
            other => {
                if let Some(idx_str) = other.strip_prefix("outline.jump:") {
                    let idx: usize = idx_str
                        .parse()
                        .map_err(|_| format!("invalid outline index: {idx_str}"))?;
                    Ok(Self::JumpOutline(idx))
                } else if let Some(path_str) = other.strip_prefix("file.open:") {
                    if path_str.is_empty() {
                        return Err("file.open path cannot be empty".to_string());
                    }
                    Ok(Self::OpenFilePath(PathBuf::from(path_str)))
                } else if let Some(y_str) = other.strip_prefix("editor.scroll_y:") {
                    let y: f32 = y_str
                        .parse()
                        .map_err(|_| format!("invalid scroll y: {y_str}"))?;
                    Ok(Self::ScrollY(y))
                } else if let Some(query) = other.strip_prefix("search.find:") {
                    Ok(Self::SearchFind(query.to_string()))
                } else if let Some(text) = other.strip_prefix("editor.insert:") {
                    Ok(Self::InsertText(text.to_string()))
                } else if let Some(byte_str) = other.strip_prefix("editor.set_cursor:") {
                    let b: usize = byte_str
                        .parse()
                        .map_err(|_| format!("invalid cursor byte: {byte_str}"))?;
                    Ok(Self::SetCursor(b))
                } else if let Some(range_str) = other.strip_prefix("editor.select_range:") {
                    let (a, b) = range_str
                        .split_once(':')
                        .ok_or_else(|| format!("expected start:end range, got: {range_str}"))?;
                    let start: usize = a
                        .parse()
                        .map_err(|_| format!("invalid selection start: {a}"))?;
                    let end: usize = b
                        .parse()
                        .map_err(|_| format!("invalid selection end: {b}"))?;
                    Ok(Self::SelectRange(start, end))
                } else if let Some(idx_str) = other.strip_prefix("editor.activate_block:") {
                    let idx: usize = idx_str
                        .parse()
                        .map_err(|_| format!("invalid block index: {idx_str}"))?;
                    Ok(Self::ActivateBlock(idx))
                } else if let Some(text) = other.strip_prefix("editor.ime_preedit:") {
                    Ok(Self::ImePreedit(text.to_string()))
                } else if let Some(text) = other.strip_prefix("editor.ime_commit:") {
                    Ok(Self::ImeCommit(text.to_string()))
                } else if let Some(b64) = other.strip_prefix("editor.paste_image_b64:") {
                    if b64.trim().is_empty() {
                        return Err("editor.paste_image_b64 payload cannot be empty".to_string());
                    }
                    Ok(Self::PasteImageBase64(b64.to_string()))
                } else {
                    Err(format!("unknown automation action: {other}"))
                }
            }
        }
    }
}

impl SpanMdApp {
    /// Execute an automation action by delegating directly to the canonical GPUI `on_*` handlers.
    pub fn handle_automation_action(
        &mut self,
        action: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<serde_json::Value, String> {
        let parsed = IpcAction::parse(action)?;
        match parsed {
            IpcAction::ForceRepaint => {
                self.sync_window_title_and_snapshot(window);
                window.refresh();
                cx.notify();
                Ok(serde_json::json!({
                    "action": action,
                    "frame_seq": self.automation.snapshot().frame_seq
                }))
            }
            IpcAction::CycleMode => {
                self.on_cycle_mode(&CycleEditorMode, window, cx);
                Ok(serde_json::json!({ "editor_mode": self.editor_mode.as_str() }))
            }
            IpcAction::SetMode(mode) => {
                match mode {
                    EditorMode::Read => self.on_set_mode_read(&SetModeRead, window, cx),
                    EditorMode::Source => self.on_set_mode_source(&SetModeSource, window, cx),
                    EditorMode::Split => self.on_set_mode_split(&SetModeSplit, window, cx),
                    EditorMode::LivePreview => {
                        self.on_set_mode_live_preview(&SetModeLivePreview, window, cx);
                    }
                }
                Ok(serde_json::json!({ "editor_mode": self.editor_mode.as_str() }))
            }
            IpcAction::ToggleSidebar => {
                self.on_toggle_sidebar(&ToggleSidebar, window, cx);
                Ok(serde_json::json!({ "sidebar_visible": self.sidebar_visible }))
            }
            IpcAction::ToggleOutline => {
                self.on_toggle_outline(&ToggleOutline, window, cx);
                Ok(serde_json::json!({ "outline_visible": self.outline_visible }))
            }
            IpcAction::ReloadDocument => {
                self.on_reload_document(&ReloadDocument, window, cx);
                Ok(serde_json::json!({ "reloading": true }))
            }
            IpcAction::OpenFileDialog => {
                self.on_open_file(&OpenFile, window, cx);
                Ok(serde_json::json!({ "dialog_opened": true }))
            }
            IpcAction::NextTab => {
                self.on_next_tab(&NextTab, window, cx);
                Ok(serde_json::json!({ "active_tab": self.active_tab }))
            }
            IpcAction::PrevTab => {
                self.on_prev_tab(&PrevTab, window, cx);
                Ok(serde_json::json!({ "active_tab": self.active_tab }))
            }
            IpcAction::CloseTab => {
                self.on_close_tab(&CloseTab, window, cx);
                Ok(serde_json::json!({ "tab_count": self.tabs.len() }))
            }
            IpcAction::ToggleSplitPane => {
                self.on_toggle_split_pane(&ToggleSplitPane, window, cx);
                Ok(serde_json::json!({ "split_active": self.split_tab.is_some() }))
            }
            IpcAction::JumpOutline(idx) => {
                let count = self
                    .tabs
                    .get(self.active_tab)
                    .map(|t| t.doc.outline.len())
                    .unwrap_or(0);
                if idx >= count {
                    return Err(format!("outline index {idx} out of range (len={count})"));
                }
                self.jump_to_outline_item(idx, window, cx);
                Ok(serde_json::json!({ "jumped_to_outline": idx }))
            }
            IpcAction::OpenFilePath(path) => {
                let display = path.to_string_lossy().into_owned();
                self.open_file_in_tab(path, false, window, cx);
                Ok(serde_json::json!({ "opening": display }))
            }
            IpcAction::ScrollY(y) => {
                if let Some(tab) = self.tabs.get(self.active_tab) {
                    tab.active_scroll_handle(self.editor_mode)
                        .set_offset(point(px(0.0), px(y)));
                }
                self.sync_window_title_and_snapshot(window);
                window.refresh();
                cx.notify();
                Ok(serde_json::json!({ "scroll_offset_y": y }))
            }
            IpcAction::SearchFind(query) => {
                self.set_search_query(query, window, cx);
                Ok(serde_json::json!({
                    "search_open": self.search_open,
                    "query": self.search_query,
                    "match_count": self.search_matches.len(),
                    "active_match": self.active_search_match,
                }))
            }
            IpcAction::SearchNext => {
                self.on_find_next_match(&FindNextMatch, window, cx);
                Ok(serde_json::json!({
                    "match_count": self.search_matches.len(),
                    "active_match": self.active_search_match,
                }))
            }
            IpcAction::SearchPrev => {
                self.on_find_prev_match(&FindPrevMatch, window, cx);
                Ok(serde_json::json!({
                    "match_count": self.search_matches.len(),
                    "active_match": self.active_search_match,
                }))
            }
            IpcAction::SearchClose => {
                self.on_close_search(&CloseSearch, window, cx);
                Ok(serde_json::json!({ "search_open": self.search_open }))
            }
            IpcAction::Save => {
                self.on_save_document(&SaveDocument, window, cx);
                Ok(serde_json::json!({ "saving": true }))
            }
            IpcAction::Undo => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot undo in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_undo(&Undo, window, cx);
                let snap = self.automation.snapshot();
                Ok(serde_json::json!({
                    "dirty": snap.dirty,
                    "can_undo": snap.can_undo,
                    "can_redo": snap.can_redo
                }))
            }
            IpcAction::Redo => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot redo in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_redo(&Redo, window, cx);
                let snap = self.automation.snapshot();
                Ok(serde_json::json!({
                    "dirty": snap.dirty,
                    "can_undo": snap.can_undo,
                    "can_redo": snap.can_redo
                }))
            }
            IpcAction::Bold => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot format in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_format_bold(&FormatBold, window, cx);
                Ok(serde_json::json!({ "formatted": "bold" }))
            }
            IpcAction::Italic => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot format in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_format_italic(&FormatItalic, window, cx);
                Ok(serde_json::json!({ "formatted": "italic" }))
            }
            IpcAction::InlineCode => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot format in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_format_inline_code(&FormatInlineCode, window, cx);
                Ok(serde_json::json!({ "formatted": "inline_code" }))
            }
            IpcAction::SelectAll => {
                self.on_select_all(&SelectAll, window, cx);
                Ok(serde_json::json!({ "selection_len": self.automation.snapshot().selection_len }))
            }
            IpcAction::Copy => {
                self.on_editor_copy(&EditorCopy, window, cx);
                Ok(serde_json::json!({ "copied": true }))
            }
            IpcAction::Cut => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot cut in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_editor_cut(&EditorCut, window, cx);
                Ok(serde_json::json!({ "cut": true }))
            }
            IpcAction::Paste => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot paste in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.on_editor_paste(&EditorPaste, window, cx);
                Ok(serde_json::json!({ "pasting": true }))
            }
            IpcAction::InsertText(text) => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot insert text in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.replace_text_in_range(None, &text, window, cx);
                Ok(serde_json::json!({ "inserted": text }))
            }
            IpcAction::SetCursor(byte_idx) => {
                if let Some(tab) = self.tabs.get_mut(self.active_tab) {
                    let clamped = tab.buffer.clamp_cursor_byte(byte_idx);
                    tab.buffer.set_cursor(clamped);
                }
                self.after_cursor_move(window, cx);
                let snap = self.automation.snapshot();
                Ok(serde_json::json!({
                    "cursor_line": snap.cursor_line,
                    "cursor_col": snap.cursor_col,
                    "active_block_index": snap.active_block_index,
                    "preview_sync_block": snap.preview_sync_block,
                }))
            }
            IpcAction::SelectRange(start, end) => {
                if let Some(tab) = self.tabs.get_mut(self.active_tab) {
                    let s = tab.buffer.clamp_cursor_byte(start);
                    let e = tab.buffer.clamp_cursor_byte(end);
                    tab.buffer.set_selection(Selection::new(s, e));
                }
                self.after_cursor_move(window, cx);
                Ok(serde_json::json!({
                    "selection_len": self.automation.snapshot().selection_len
                }))
            }
            IpcAction::ActivateBlock(block_idx) => {
                self.activate_block_index(block_idx, window, cx)?;
                let snap = self.automation.snapshot();
                Ok(serde_json::json!({
                    "active_block_index": snap.active_block_index,
                    "preview_sync_block": snap.preview_sync_block,
                    "cursor_line": snap.cursor_line,
                }))
            }
            IpcAction::ImePreedit(text) => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot start IME preedit in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.replace_and_mark_text_in_range(None, &text, None, window, cx);
                Ok(serde_json::json!({
                    "ime_marked_text": self.automation.snapshot().ime_marked_text
                }))
            }
            IpcAction::ImeCommit(text) => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot commit IME text in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                self.replace_text_in_range(None, &text, window, cx);
                Ok(serde_json::json!({
                    "committed": text,
                    "ime_marked_text": self.automation.snapshot().ime_marked_text
                }))
            }
            IpcAction::PasteImageBase64(b64) => {
                if !self.editor_mode.is_editable() {
                    return Err("cannot paste image in Read mode; switch to Source, Split, or LivePreview".to_string());
                }
                let png_bytes = decode_base64(&b64)
                    .map_err(|e| format!("invalid base64 PNG payload: {e}"))?;
                self.save_and_insert_pasted_image(png_bytes, window, cx);
                Ok(serde_json::json!({ "pasting_image": true }))
            }
        }
    }
}
