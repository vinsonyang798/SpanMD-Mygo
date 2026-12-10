//! `ropey::Rope`-backed plain-text document buffer with line-ending fidelity,
//! bidirectional UTF-8 / `(line, col)` / UTF-16 offset conversion, selection state,
//! and atomic Undo/Redo transactions.

mod formatting;
mod ime;

use ropey::Rope;
use serde::{Deserialize, Serialize};
use std::borrow::Cow;
use std::fmt;
use std::ops::Range;

/// Canonical line ending detected on document load and preserved verbatim on save.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub enum LineEnding {
    #[default]
    #[serde(rename = "LF")]
    Lf,
    #[serde(rename = "CRLF")]
    Crlf,
}

impl LineEnding {
    /// Detect line endings from raw document text (defaults to `LF` when no newlines exist).
    #[must_use]
    pub fn detect(text: &str) -> Self {
        let mut crlf = 0usize;
        let mut lf = 0usize;
        let bytes = text.as_bytes();
        let mut i = 0;
        while i < bytes.len() {
            if bytes[i] == b'\r' && i + 1 < bytes.len() && bytes[i + 1] == b'\n' {
                crlf += 1;
                i += 2;
            } else if bytes[i] == b'\n' {
                lf += 1;
                i += 1;
            } else {
                i += 1;
            }
        }
        if crlf > 0 && crlf >= lf {
            LineEnding::Crlf
        } else {
            LineEnding::Lf
        }
    }

    /// Human/protocol label (`"LF"` or `"CRLF"`).
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            LineEnding::Lf => "LF",
            LineEnding::Crlf => "CRLF",
        }
    }

    /// Raw newline byte sequence (`"\n"` or `"\r\n"`).
    #[must_use]
    pub const fn newline(self) -> &'static str {
        match self {
            LineEnding::Lf => "\n",
            LineEnding::Crlf => "\r\n",
        }
    }

    /// Normalize all `\r\n` sequences in `content` to `\n`, preserving lone `\r` verbatim
    /// and borrowing when unchanged.
    #[must_use]
    pub fn normalize_lf(content: &str) -> Cow<'_, str> {
        if !content.contains("\r\n") {
            return Cow::Borrowed(content);
        }
        Cow::Owned(content.replace("\r\n", "\n"))
    }

    /// Convert line endings in `content` to match `self` without duplicating `\r`,
    /// preserving lone `\r` verbatim and borrowing when already compliant.
    #[must_use]
    pub fn apply<'a>(self, content: &'a str) -> Cow<'a, str> {
        match self {
            LineEnding::Lf => Self::normalize_lf(content),
            LineEnding::Crlf => {
                let bytes = content.as_bytes();
                let needs_change = bytes
                    .iter()
                    .enumerate()
                    .any(|(i, &b)| b == b'\n' && (i == 0 || bytes[i - 1] != b'\r'));
                if !needs_change {
                    return Cow::Borrowed(content);
                }

                let mut out = String::with_capacity(content.len() + 32);
                let mut prev_cr = false;
                for ch in content.chars() {
                    if ch == '\n' && !prev_cr {
                        out.push('\r');
                    }
                    out.push(ch);
                    prev_cr = ch == '\r';
                }
                Cow::Owned(out)
            }
        }
    }
}

impl fmt::Display for LineEnding {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// 0-indexed `(line, col)` cursor position where `col` is measured in Unicode scalar values (`char`s).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub struct Position {
    pub line: usize,
    pub col: usize,
}

impl Position {
    #[must_use]
    pub const fn new(line: usize, col: usize) -> Self {
        Self { line, col }
    }

    /// Convert to 1-based `(line, col)` for UI status bars and automation snapshots.
    #[must_use]
    pub const fn one_based(self) -> (usize, usize) {
        (self.line + 1, self.col + 1)
    }
}

/// Directed editor selection in UTF-8 byte offsets (`anchor` = fixed end, `head` = active caret).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub struct Selection {
    pub anchor: usize,
    pub head: usize,
}

impl Selection {
    /// Construct a selection from `anchor` to `head` byte offsets.
    #[must_use]
    pub const fn new(anchor: usize, head: usize) -> Self {
        Self { anchor, head }
    }

    /// Construct a collapsed caret selection at `byte_offset`.
    #[must_use]
    pub const fn caret(byte_offset: usize) -> Self {
        Self {
            anchor: byte_offset,
            head: byte_offset,
        }
    }

    /// Lower byte offset of the selection (`min(anchor, head)`).
    #[must_use]
    pub const fn start(self) -> usize {
        if self.anchor <= self.head {
            self.anchor
        } else {
            self.head
        }
    }

    /// Upper byte offset of the selection (`max(anchor, head)`).
    #[must_use]
    pub const fn end(self) -> usize {
        if self.anchor >= self.head {
            self.anchor
        } else {
            self.head
        }
    }

    /// Non-reversed byte range `start()..end()`.
    #[must_use]
    pub const fn range(self) -> Range<usize> {
        self.start()..self.end()
    }

    /// Selected byte length.
    #[must_use]
    pub const fn len(self) -> usize {
        self.end() - self.start()
    }

    /// Returns `true` when the selection is a collapsed caret (`anchor == head`).
    #[must_use]
    pub const fn is_empty(self) -> bool {
        self.anchor == self.head
    }

    /// Returns `true` when the active caret precedes the anchor (`head < anchor`).
    #[must_use]
    pub const fn is_reversed(self) -> bool {
        self.head < self.anchor
    }

    /// Collapse the selection to its active caret (`head`).
    #[must_use]
    pub const fn collapse(self) -> Self {
        Self::caret(self.head)
    }

    /// Collapse the selection to its start offset.
    #[must_use]
    pub const fn collapse_to_start(self) -> Self {
        Self::caret(self.start())
    }

    /// Collapse the selection to its end offset.
    #[must_use]
    pub const fn collapse_to_end(self) -> Self {
        Self::caret(self.end())
    }

    /// Extract the selected text slice from `buffer` (clamped safely to UTF-8 char boundaries).
    #[must_use]
    pub fn selected_text(self, buffer: &DocumentBuffer) -> String {
        if self.is_empty() {
            return String::new();
        }
        buffer.slice_bytes(self.range())
    }
}

/// Incremental edit descriptor compatible with `tree_sitter::InputEdit`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct EditDelta {
    pub start_byte: usize,
    pub old_end_byte: usize,
    pub new_end_byte: usize,
    /// 0-based `(row, byte_column)` before edit.
    pub start_point: (usize, usize),
    /// 0-based `(row, byte_column)` of old end before edit.
    pub old_end_point: (usize, usize),
    /// 0-based `(row, byte_column)` of new end after edit.
    pub new_end_point: (usize, usize),
}

impl EditDelta {
    /// Convert to a `tree_sitter::InputEdit` for incremental reparsing.
    #[must_use]
    pub fn to_tree_sitter_edit(self) -> tree_sitter::InputEdit {
        tree_sitter::InputEdit {
            start_byte: self.start_byte,
            old_end_byte: self.old_end_byte,
            new_end_byte: self.new_end_byte,
            start_position: tree_sitter::Point::new(self.start_point.0, self.start_point.1),
            old_end_position: tree_sitter::Point::new(self.old_end_point.0, self.old_end_point.1),
            new_end_position: tree_sitter::Point::new(self.new_end_point.0, self.new_end_point.1),
        }
    }
}

/// Errors produced by invalid byte range mutations on [`DocumentBuffer`].
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum BufferError {
    #[error("byte range {start}..{end} is out of bounds for buffer length {len}")]
    OutOfBounds {
        start: usize,
        end: usize,
        len: usize,
    },
    #[error("byte index {index} does not fall on a UTF-8 character boundary")]
    NotCharBoundary { index: usize },
}

/// A single reversible text replacement inside an [`EditTransaction`].
#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct AppliedEdit {
    pub(super) start_byte: usize,
    pub(super) old_text: String,
    pub(super) new_text: String,
}

/// Atomic Undo/Redo transaction containing one or more edits applied in sequence.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct EditTransaction {
    pub(super) edits: Vec<AppliedEdit>,
}

/// Single-source-of-truth plain-text document backed by `ropey::Rope`.
#[derive(Debug, Clone)]
pub struct DocumentBuffer {
    pub(super) rope: Rope,
    pub(super) line_ending: LineEnding,
    pub(super) dirty: bool,
    pub(super) revision: u64,
    /// Undo stack depth corresponding to the last clean/saved document state.
    /// `None` if history diverged after undoing past the saved point or mutating a saved preedit.
    pub(super) saved_undo_depth: Option<usize>,
    pub(super) undo_stack: Vec<EditTransaction>,
    pub(super) redo_stack: Vec<EditTransaction>,
    pub(super) pending_group: Option<Vec<AppliedEdit>>,
    /// Active editor selection in UTF-8 byte offsets.
    pub(super) selection: Selection,
    /// Active IME preedit / marked text range in UTF-8 byte offsets.
    pub(super) marked_range: Option<Range<usize>>,
}

impl Default for DocumentBuffer {
    fn default() -> Self {
        Self::new("")
    }
}

impl DocumentBuffer {
    /// Construct a clean buffer from raw text, auto-detecting `LF` vs `CRLF`.
    #[must_use]
    pub fn new(text: &str) -> Self {
        let line_ending = LineEnding::detect(text);
        Self::with_line_ending(text, line_ending)
    }

    /// Construct a clean buffer with an explicit line-ending preference.
    #[must_use]
    pub fn with_line_ending(text: &str, line_ending: LineEnding) -> Self {
        Self::from_rope(Rope::from_str(text), line_ending)
    }

    /// Construct from an existing `Rope`.
    #[must_use]
    pub fn from_rope(rope: Rope, line_ending: LineEnding) -> Self {
        Self {
            rope,
            line_ending,
            dirty: false,
            revision: 0,
            saved_undo_depth: Some(0),
            undo_stack: Vec::new(),
            redo_stack: Vec::new(),
            pending_group: None,
            selection: Selection::caret(0),
            marked_range: None,
        }
    }

    /// Underlying `ropey::Rope` reference.
    #[must_use]
    pub fn rope(&self) -> &Rope {
        &self.rope
    }

    /// Exact full document text verbatim (zero unintended reformatting).
    #[must_use]
    pub fn text(&self) -> String {
        self.rope.to_string()
    }

    /// Serialize exact text for saving while preserving untouched lines and line endings.
    #[must_use]
    pub fn to_serialized_string(&self) -> String {
        self.rope.to_string()
    }

    #[must_use]
    pub fn len_bytes(&self) -> usize {
        self.rope.len_bytes()
    }

    #[must_use]
    pub fn len_chars(&self) -> usize {
        self.rope.len_chars()
    }

    #[must_use]
    pub fn len_lines(&self) -> usize {
        self.rope.len_lines()
    }

    #[must_use]
    pub fn len_utf16_cu(&self) -> usize {
        self.rope.len_utf16_cu()
    }

    #[must_use]
    pub fn is_empty(&self) -> bool {
        self.rope.len_bytes() == 0
    }

    #[must_use]
    pub const fn line_ending(&self) -> LineEnding {
        self.line_ending
    }

    pub fn set_line_ending(&mut self, line_ending: LineEnding) {
        self.line_ending = line_ending;
    }

    #[must_use]
    pub const fn is_dirty(&self) -> bool {
        self.dirty
    }

    /// Mark the current document state as saved/clean (e.g. after successful save to disk).
    pub fn mark_saved(&mut self) {
        self.commit_transaction();
        self.saved_undo_depth = Some(self.undo_stack.len());
        self.dirty = false;
    }

    /// Current editor selection in UTF-8 byte offsets.
    #[must_use]
    pub const fn selection(&self) -> Selection {
        self.selection
    }

    /// Set the active editor selection, clamping both ends to valid UTF-8 char boundaries.
    pub fn set_selection(&mut self, sel: Selection) {
        self.selection = self.clamp_selection(sel);
    }

    /// Collapse the selection to a single caret at `byte_offset` (clamped safely).
    pub fn set_cursor(&mut self, byte_offset: usize) {
        let clamped = self.clamp_cursor_byte(byte_offset);
        self.selection = Selection::caret(clamped);
    }

    /// Select the entire document (`0..len_bytes()`).
    pub fn select_all(&mut self) {
        self.selection = Selection::new(0, self.len_bytes());
    }

    /// Clamp both endpoints of `sel` to valid UTF-8 char boundaries within `0..=len_bytes()`.
    #[must_use]
    pub fn clamp_selection(&self, sel: Selection) -> Selection {
        Selection::new(
            self.clamp_cursor_byte(sel.anchor),
            self.clamp_cursor_byte(sel.head),
        )
    }

    /// Return the currently selected text slice (empty string if selection is collapsed).
    #[must_use]
    pub fn selected_text(&self) -> String {
        self.selection.selected_text(self)
    }

    /// Monotonically increasing revision counter bumped on every mutation or reload.
    #[must_use]
    pub const fn revision(&self) -> u64 {
        self.revision
    }

    #[must_use]
    pub fn can_undo(&self) -> bool {
        !self.undo_stack.is_empty()
    }

    #[must_use]
    pub fn can_redo(&self) -> bool {
        !self.redo_stack.is_empty()
    }

    /// Replace the entire buffer contents from an external disk reload, clearing dirty & history.
    pub fn reload_from_disk(&mut self, text: &str) {
        self.line_ending = LineEnding::detect(text);
        self.rope = Rope::from_str(text);
        self.dirty = false;
        self.revision = self.revision.saturating_add(1);
        self.saved_undo_depth = Some(0);
        self.undo_stack.clear();
        self.redo_stack.clear();
        self.pending_group = None;
        self.marked_range = None;
        self.selection = self.clamp_selection(self.selection);
    }

    /// Replace the buffer contents from an external disk reload and return `cursor_byte`
    /// clamped safely to a valid UTF-8 character boundary within the new buffer.
    pub fn reload_from_disk_clamping_cursor(&mut self, text: &str, cursor_byte: usize) -> usize {
        self.reload_from_disk(text);
        let clamped = self.clamp_cursor_byte(cursor_byte);
        self.selection = Selection::caret(clamped);
        clamped
    }

    /// Safely clamp any byte offset to a valid UTF-8 character boundary in `0..=len_bytes()`.
    #[must_use]
    pub fn clamp_cursor_byte(&self, byte_idx: usize) -> usize {
        let len = self.rope.len_bytes();
        let clamped = byte_idx.min(len);
        if clamped == len {
            return len;
        }
        let char_idx = self.rope.byte_to_char(clamped);
        self.rope.char_to_byte(char_idx)
    }

    /// Check whether `byte_idx` falls on a valid UTF-8 char boundary in `0..=len_bytes()`.
    #[must_use]
    pub fn is_char_boundary(&self, byte_idx: usize) -> bool {
        let len = self.rope.len_bytes();
        if byte_idx > len {
            return false;
        }
        if byte_idx == len {
            return true;
        }
        let char_idx = self.rope.byte_to_char(byte_idx);
        self.rope.char_to_byte(char_idx) == byte_idx
    }

    /// Convert a byte offset into 0-based `(line, char_col)`.
    #[must_use]
    pub fn byte_to_line_col(&self, byte_idx: usize) -> (usize, usize) {
        let clamped = self.clamp_cursor_byte(byte_idx);
        let line = self.rope.byte_to_line(clamped);
        let line_start_char = self.rope.line_to_char(line);
        let char_idx = self.rope.byte_to_char(clamped);
        (line, char_idx.saturating_sub(line_start_char))
    }

    /// Convert a byte offset into a structured 0-based [`Position`].
    #[must_use]
    pub fn byte_to_position(&self, byte_idx: usize) -> Position {
        let (line, col) = self.byte_to_line_col(byte_idx);
        Position::new(line, col)
    }

    /// Convert a byte offset into 0-based `(line, byte_col)` (useful for Tree-sitter `Point`).
    #[must_use]
    pub fn byte_to_line_col_bytes(&self, byte_idx: usize) -> (usize, usize) {
        let clamped = self.clamp_cursor_byte(byte_idx);
        let line = self.rope.byte_to_line(clamped);
        let line_start_byte = self.rope.line_to_byte(line);
        (line, clamped.saturating_sub(line_start_byte))
    }

    /// Convert 0-based `(line, char_col)` into a UTF-8 byte offset (clamped to line content).
    #[must_use]
    pub fn line_col_to_byte(&self, line: usize, col: usize) -> usize {
        let line_count = self.rope.len_lines();
        if line_count == 0 {
            return 0;
        }
        let line = line.min(line_count - 1);
        let line_slice = self.rope.line(line);
        let max_col = line_content_char_len(line_slice);
        let col = col.min(max_col);
        let char_idx = self.rope.line_to_char(line) + col;
        self.rope.char_to_byte(char_idx)
    }

    /// Convert a UTF-8 byte offset to a global UTF-16 code-unit offset.
    #[must_use]
    pub fn byte_to_utf16_offset(&self, byte_idx: usize) -> usize {
        let clamped = self.clamp_cursor_byte(byte_idx);
        let char_idx = self.rope.byte_to_char(clamped);
        self.rope.char_to_utf16_cu(char_idx)
    }

    /// Convert a global UTF-16 code-unit offset to a UTF-8 byte offset.
    #[must_use]
    pub fn utf16_offset_to_byte(&self, utf16_idx: usize) -> usize {
        let clamped = utf16_idx.min(self.rope.len_utf16_cu());
        let char_idx = self.rope.utf16_cu_to_char(clamped);
        self.rope.char_to_byte(char_idx)
    }

    /// Convert a global UTF-16 code-unit range into a valid UTF-8 byte range.
    #[must_use]
    pub fn utf16_range_to_byte_range(&self, utf16_range: Range<usize>) -> Range<usize> {
        let start = self.utf16_offset_to_byte(utf16_range.start);
        let end = self.utf16_offset_to_byte(utf16_range.end).max(start);
        start..end
    }

    /// Convert a UTF-8 byte range into a global UTF-16 code-unit range.
    #[must_use]
    pub fn byte_range_to_utf16_range(&self, byte_range: Range<usize>) -> Range<usize> {
        let start = self.byte_to_utf16_offset(byte_range.start);
        let end = self.byte_to_utf16_offset(byte_range.end).max(start);
        start..end
    }

    /// Convert a byte offset to 0-based `(line, utf16_col)` for CJK IME preedit alignment.
    #[must_use]
    pub fn byte_to_line_utf16_col(&self, byte_idx: usize) -> (usize, usize) {
        let clamped = self.clamp_cursor_byte(byte_idx);
        let line = self.rope.byte_to_line(clamped);
        let line_start_char = self.rope.line_to_char(line);
        let line_start_utf16 = self.rope.char_to_utf16_cu(line_start_char);
        let global_utf16 = self.byte_to_utf16_offset(clamped);
        (line, global_utf16.saturating_sub(line_start_utf16))
    }

    /// Convert 0-based `(line, utf16_col)` back to a UTF-8 byte offset.
    #[must_use]
    pub fn line_utf16_col_to_byte(&self, line: usize, utf16_col: usize) -> usize {
        let line_count = self.rope.len_lines();
        if line_count == 0 {
            return 0;
        }
        let line = line.min(line_count - 1);
        let line_slice = self.rope.line(line);
        let content_chars = line_content_char_len(line_slice);
        let line_start_char = self.rope.line_to_char(line);
        let line_start_utf16 = self.rope.char_to_utf16_cu(line_start_char);
        let line_end_utf16 = self.rope.char_to_utf16_cu(line_start_char + content_chars);
        let target_utf16 = (line_start_utf16 + utf16_col).min(line_end_utf16);
        self.utf16_offset_to_byte(target_utf16)
    }

    /// Byte offset of the start of 0-based `line` (clamped to valid lines).
    #[must_use]
    pub fn line_start_byte(&self, line: usize) -> usize {
        let line_count = self.rope.len_lines();
        if line_count == 0 {
            return 0;
        }
        self.rope.line_to_byte(line.min(line_count - 1))
    }

    /// Byte offset of the end of content on 0-based `line` (excluding trailing `\r`/`\n`).
    #[must_use]
    pub fn line_end_byte(&self, line: usize) -> usize {
        let line_count = self.rope.len_lines();
        if line_count == 0 {
            return 0;
        }
        let line = line.min(line_count - 1);
        let content_chars = line_content_char_len(self.rope.line(line));
        let char_idx = self.rope.line_to_char(line) + content_chars;
        self.rope.char_to_byte(char_idx)
    }

    /// Byte range covering the visible content of 0-based `line` (excluding trailing `\r`/`\n`).
    #[must_use]
    pub fn line_byte_range(&self, line: usize) -> Range<usize> {
        self.line_start_byte(line)..self.line_end_byte(line)
    }

    /// Previous UTF-8 character boundary before `byte_offset` (treating `\r\n` as one unit).
    #[must_use]
    pub fn prev_char_boundary(&self, byte_offset: usize) -> usize {
        let clamped = self.clamp_cursor_byte(byte_offset);
        if clamped == 0 {
            return 0;
        }
        let char_idx = self.rope.byte_to_char(clamped);
        let mut prev_char = char_idx - 1;
        if self.rope.char(prev_char) == '\n'
            && prev_char > 0
            && self.rope.char(prev_char - 1) == '\r'
        {
            prev_char -= 1;
        }
        self.rope.char_to_byte(prev_char)
    }

    /// Next UTF-8 character boundary after `byte_offset` (treating `\r\n` as one unit).
    #[must_use]
    pub fn next_char_boundary(&self, byte_offset: usize) -> usize {
        let clamped = self.clamp_cursor_byte(byte_offset);
        let len = self.rope.len_bytes();
        if clamped >= len {
            return len;
        }
        let char_idx = self.rope.byte_to_char(clamped);
        let mut next_char = char_idx + 1;
        if self.rope.char(char_idx) == '\r'
            && next_char < self.rope.len_chars()
            && self.rope.char(next_char) == '\n'
        {
            next_char += 1;
        }
        self.rope.char_to_byte(next_char)
    }

    /// Previous word boundary before `byte_offset` (for `Ctrl+Left` navigation).
    #[must_use]
    pub fn prev_word_boundary(&self, byte_offset: usize) -> usize {
        let clamped = self.clamp_cursor_byte(byte_offset);
        if clamped == 0 {
            return 0;
        }
        let mut char_idx = self.rope.byte_to_char(clamped);
        while char_idx > 0 && self.rope.char(char_idx - 1).is_whitespace() {
            char_idx -= 1;
        }
        if char_idx == 0 {
            return 0;
        }
        let target_is_word = is_word_char(self.rope.char(char_idx - 1));
        while char_idx > 0 {
            let ch = self.rope.char(char_idx - 1);
            if ch.is_whitespace() || is_word_char(ch) != target_is_word {
                break;
            }
            char_idx -= 1;
        }
        self.rope.char_to_byte(char_idx)
    }

    /// Next word boundary after `byte_offset` (for `Ctrl+Right` navigation).
    #[must_use]
    pub fn next_word_boundary(&self, byte_offset: usize) -> usize {
        let clamped = self.clamp_cursor_byte(byte_offset);
        let total_chars = self.rope.len_chars();
        let mut char_idx = self.rope.byte_to_char(clamped);
        if char_idx >= total_chars {
            return self.rope.len_bytes();
        }
        while char_idx < total_chars && self.rope.char(char_idx).is_whitespace() {
            char_idx += 1;
        }
        if char_idx >= total_chars {
            return self.rope.len_bytes();
        }
        let target_is_word = is_word_char(self.rope.char(char_idx));
        while char_idx < total_chars {
            let ch = self.rope.char(char_idx);
            if ch.is_whitespace() || is_word_char(ch) != target_is_word {
                break;
            }
            char_idx += 1;
        }
        self.rope.char_to_byte(char_idx)
    }

    /// Extract a UTF-8 substring by clamped byte range.
    #[must_use]
    pub fn slice_bytes(&self, range: Range<usize>) -> String {
        let start = self.clamp_cursor_byte(range.start);
        let end = self.clamp_cursor_byte(range.end).max(start);
        self.rope.byte_slice(start..end).to_string()
    }

    /// Return the text of a 0-based line (without trailing `\r`/`\n`), if in range.
    #[must_use]
    pub fn line_text(&self, line_idx: usize) -> Option<String> {
        if line_idx >= self.rope.len_lines() {
            return None;
        }
        let slice = self.rope.line(line_idx);
        let len = line_content_char_len(slice);
        Some(slice.slice(..len).to_string())
    }

    /// Begin grouping multiple edits into one atomic Undo/Redo transaction.
    pub fn begin_transaction(&mut self) {
        if self.pending_group.is_none() {
            self.pending_group = Some(Vec::new());
        }
    }

    /// Commit an open edit transaction group onto the Undo stack.
    pub fn commit_transaction(&mut self) {
        if let Some(edits) = self.pending_group.take()
            && !edits.is_empty()
        {
            self.invalidate_diverged_saved_depth();
            self.undo_stack.push(EditTransaction { edits });
            self.redo_stack.clear();
            self.recompute_dirty();
        }
    }

    /// Replace an exact byte range with `text` verbatim (recorded for Undo/Redo).
    pub fn replace_range(
        &mut self,
        byte_range: Range<usize>,
        text: &str,
    ) -> Result<EditDelta, BufferError> {
        self.validate_range(&byte_range)?;
        let old_text = self
            .rope
            .byte_slice(byte_range.start..byte_range.end)
            .to_string();
        let delta = self.apply_raw_replace(byte_range.start, byte_range.end, text);

        let applied = AppliedEdit {
            start_byte: byte_range.start,
            old_text,
            new_text: text.to_string(),
        };

        if let Some(group) = self.pending_group.as_mut() {
            group.push(applied);
        } else {
            self.invalidate_diverged_saved_depth();
            self.undo_stack.push(EditTransaction {
                edits: vec![applied],
            });
            self.redo_stack.clear();
        }

        self.revision = self.revision.saturating_add(1);
        self.recompute_dirty();
        Ok(delta)
    }

    /// Replace a byte range, normalizing any inserted newlines to match [`Self::line_ending`]
    /// without rewriting untouched lines. Updates [`Self::selection`] to the end of the insertion
    /// and clears any active IME marked range.
    pub fn replace_byte_range(
        &mut self,
        byte_range: Range<usize>,
        text: &str,
    ) -> Result<EditDelta, BufferError> {
        let normalized = self.line_ending.apply(text);
        let delta = self.replace_range(byte_range, &normalized)?;
        self.selection = Selection::caret(delta.new_end_byte);
        self.marked_range = None;
        Ok(delta)
    }

    /// Insert `text` at `byte_idx` verbatim.
    pub fn insert(&mut self, byte_idx: usize, text: &str) -> Result<EditDelta, BufferError> {
        let delta = self.replace_range(byte_idx..byte_idx, text)?;
        self.selection = Selection::caret(delta.new_end_byte);
        self.marked_range = None;
        Ok(delta)
    }

    /// Insert `text` at `byte_idx`, normalizing inserted newlines to match [`Self::line_ending`].
    pub fn insert_text(&mut self, byte_idx: usize, text: &str) -> Result<EditDelta, BufferError> {
        self.replace_byte_range(byte_idx..byte_idx, text)
    }

    /// Delete the given byte range.
    pub fn delete(&mut self, byte_range: Range<usize>) -> Result<EditDelta, BufferError> {
        let delta = self.replace_range(byte_range, "")?;
        self.selection = Selection::caret(delta.new_end_byte);
        self.marked_range = None;
        Ok(delta)
    }

    /// Delete the active selection, or the character/CRLF sequence immediately before the caret.
    /// Returns the updated collapsed [`Selection`] and the [`EditDelta`] if a deletion occurred.
    pub fn delete_backward(
        &mut self,
        sel: Selection,
    ) -> Result<(Selection, Option<EditDelta>), BufferError> {
        self.delete_selection_or_boundary(sel, |buf, head| {
            (head > 0).then(|| buf.prev_char_boundary(head)..head)
        })
    }

    /// Delete the active selection, or the character/CRLF sequence immediately after the caret.
    /// Returns the updated collapsed [`Selection`] and the [`EditDelta`] if a deletion occurred.
    pub fn delete_forward(
        &mut self,
        sel: Selection,
    ) -> Result<(Selection, Option<EditDelta>), BufferError> {
        self.delete_selection_or_boundary(sel, |buf, head| {
            (head < buf.len_bytes()).then(|| head..buf.next_char_boundary(head))
        })
    }

    fn delete_selection_or_boundary(
        &mut self,
        sel: Selection,
        empty_target: impl FnOnce(&Self, usize) -> Option<Range<usize>>,
    ) -> Result<(Selection, Option<EditDelta>), BufferError> {
        let sel = self.clamp_selection(sel);
        let target = if !sel.is_empty() {
            Some(sel.range())
        } else {
            empty_target(self, sel.head)
        };
        let Some(range) = target else {
            self.selection = sel;
            return Ok((sel, None));
        };
        let delta = self.replace_range(range, "")?;
        let next_sel = Selection::caret(delta.new_end_byte);
        self.selection = next_sel;
        self.marked_range = None;
        Ok((next_sel, Some(delta)))
    }

    /// Undo the most recent transaction. Returns the list of applied inverse deltas.
    pub fn undo(&mut self) -> Option<Vec<EditDelta>> {
        self.commit_transaction();
        let tx = self.undo_stack.pop()?;
        let mut deltas = Vec::with_capacity(tx.edits.len());
        let mut last_caret = self.selection.head;
        for edit in tx.edits.iter().rev() {
            let end_byte = edit.start_byte + edit.new_text.len();
            let delta = self.apply_raw_replace(edit.start_byte, end_byte, &edit.old_text);
            last_caret = delta.new_end_byte;
            deltas.push(delta);
        }
        self.redo_stack.push(tx);
        self.revision = self.revision.saturating_add(1);
        self.marked_range = None;
        self.selection = Selection::caret(self.clamp_cursor_byte(last_caret));
        self.recompute_dirty();
        Some(deltas)
    }

    /// Redo the most recently undone transaction. Returns the list of re-applied deltas.
    pub fn redo(&mut self) -> Option<Vec<EditDelta>> {
        let tx = self.redo_stack.pop()?;
        let mut deltas = Vec::with_capacity(tx.edits.len());
        let mut last_caret = self.selection.head;
        for edit in &tx.edits {
            let end_byte = edit.start_byte + edit.old_text.len();
            let delta = self.apply_raw_replace(edit.start_byte, end_byte, &edit.new_text);
            last_caret = delta.new_end_byte;
            deltas.push(delta);
        }
        self.undo_stack.push(tx);
        self.revision = self.revision.saturating_add(1);
        self.marked_range = None;
        self.selection = Selection::caret(self.clamp_cursor_byte(last_caret));
        self.recompute_dirty();
        Some(deltas)
    }

    pub(super) fn invalidate_diverged_saved_depth(&mut self) {
        if let Some(saved_depth) = self.saved_undo_depth
            && saved_depth > self.undo_stack.len()
        {
            self.saved_undo_depth = None;
        }
    }

    pub(super) fn recompute_dirty(&mut self) {
        let has_pending = self
            .pending_group
            .as_ref()
            .is_some_and(|edits| !edits.is_empty());
        self.dirty = has_pending || self.saved_undo_depth != Some(self.undo_stack.len());
    }

    pub(super) fn validate_range(&self, range: &Range<usize>) -> Result<(), BufferError> {
        let len = self.rope.len_bytes();
        if range.start > range.end || range.end > len {
            return Err(BufferError::OutOfBounds {
                start: range.start,
                end: range.end,
                len,
            });
        }
        if !self.is_char_boundary(range.start) {
            return Err(BufferError::NotCharBoundary { index: range.start });
        }
        if !self.is_char_boundary(range.end) {
            return Err(BufferError::NotCharBoundary { index: range.end });
        }
        Ok(())
    }

    pub(super) fn apply_raw_replace(
        &mut self,
        start_byte: usize,
        old_end_byte: usize,
        text: &str,
    ) -> EditDelta {
        let start_point = self.byte_to_line_col_bytes(start_byte);
        let old_end_point = self.byte_to_line_col_bytes(old_end_byte);

        let start_char = self.rope.byte_to_char(start_byte);
        let end_char = self.rope.byte_to_char(old_end_byte);
        if start_char < end_char {
            self.rope.remove(start_char..end_char);
        }
        if !text.is_empty() {
            self.rope.insert(start_char, text);
        }

        let new_end_byte = start_byte + text.len();
        let new_end_point = self.byte_to_line_col_bytes(new_end_byte);

        EditDelta {
            start_byte,
            old_end_byte,
            new_end_byte,
            start_point,
            old_end_point,
            new_end_point,
        }
    }
}

fn is_word_char(ch: char) -> bool {
    ch.is_alphanumeric() || ch == '_'
}

fn line_content_char_len(line: ropey::RopeSlice<'_>) -> usize {
    let mut len = line.len_chars();
    if len > 0 && line.char(len - 1) == '\n' {
        len -= 1;
        if len > 0 && line.char(len - 1) == '\r' {
            len -= 1;
        }
    } else if len > 0 && line.char(len - 1) == '\r' {
        len -= 1;
    }
    len
}
