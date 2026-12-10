//! CJK IME preedit (`marked_range`) tracking & GPUI `EntityInputHandler`-compatible
//! UTF-16 replacement helpers on [`DocumentBuffer`].

use super::{BufferError, DocumentBuffer, EditDelta, Selection};
use std::ops::Range;

impl DocumentBuffer {
    /// Active IME preedit / marked range in UTF-8 bytes, if any.
    #[must_use]
    pub fn marked_range(&self) -> Option<Range<usize>> {
        self.marked_range.clone()
    }

    /// Active IME preedit / marked range in global UTF-16 code units, if any.
    #[must_use]
    pub fn marked_range_utf16(&self) -> Option<Range<usize>> {
        self.marked_range
            .clone()
            .map(|r| self.byte_range_to_utf16_range(r))
    }

    /// Text currently inside the active IME preedit / marked range, if any.
    #[must_use]
    pub fn marked_text(&self) -> Option<String> {
        self.marked_range.clone().map(|r| self.slice_bytes(r))
    }

    /// Clear active IME marked / preedit range without modifying document text.
    pub fn unmark_text(&mut self) {
        self.marked_range = None;
    }

    /// Commit or replace text using a GPUI `EntityInputHandler`-style UTF-16 range.
    ///
    /// If `range_utf16` is `None`, replaces the active IME [`Self::marked_range`] if present,
    /// otherwise replaces the active [`Self::selection`]. Clears [`Self::marked_range`].
    pub fn replace_text_in_utf16_range(
        &mut self,
        range_utf16: Option<Range<usize>>,
        new_text: &str,
    ) -> Result<EditDelta, BufferError> {
        let replace_range = self.resolve_ime_byte_range(range_utf16);
        let normalized = self.line_ending.apply(new_text).into_owned();
        let delta = self.apply_ime_aware_replace(replace_range, &normalized)?;
        self.marked_range = None;
        self.selection = Selection::caret(delta.new_end_byte);
        Ok(delta)
    }

    /// Replace text and update the active IME preedit / marked range
    /// (GPUI `EntityInputHandler::replace_and_mark_text_in_range`).
    ///
    /// - `range_utf16`: UTF-16 range to replace (`None` -> replaces active `marked_range`, or `selection`).
    /// - `new_text`: Preedit text to insert (line endings normalized).
    /// - `new_selected_range_utf16`: Optional selection range in UTF-16 code units **relative to `new_text`**.
    ///   If `None`, places caret at end of `new_text`.
    pub fn replace_and_mark_text_in_range(
        &mut self,
        range_utf16: Option<Range<usize>>,
        new_text: &str,
        new_selected_range_utf16: Option<Range<usize>>,
    ) -> Result<EditDelta, BufferError> {
        let replace_range = self.resolve_ime_byte_range(range_utf16);
        let normalized = self.line_ending.apply(new_text).into_owned();
        let delta = self.apply_ime_aware_replace(replace_range, &normalized)?;

        let mark_start = delta.start_byte;
        let mark_end = delta.new_end_byte;
        if normalized.is_empty() {
            self.marked_range = None;
        } else {
            self.marked_range = Some(mark_start..mark_end);
        }

        if let Some(rel_utf16) = new_selected_range_utf16 {
            let base_utf16 = self.byte_to_utf16_offset(mark_start);
            let sel_start = self.utf16_offset_to_byte(base_utf16 + rel_utf16.start);
            let sel_end = self.utf16_offset_to_byte(base_utf16 + rel_utf16.end);
            self.selection = Selection::new(sel_start, sel_end);
        } else {
            self.selection = Selection::caret(mark_end);
        }

        Ok(delta)
    }

    fn resolve_ime_byte_range(&self, range_utf16: Option<Range<usize>>) -> Range<usize> {
        if let Some(r) = range_utf16 {
            self.utf16_range_to_byte_range(r)
        } else if let Some(marked) = self.marked_range.clone() {
            let start = self.clamp_cursor_byte(marked.start);
            let end = self.clamp_cursor_byte(marked.end).max(start);
            start..end
        } else {
            self.clamp_selection(self.selection).range()
        }
    }

    /// Apply an IME preedit/commit replacement, coalescing consecutive preedit updates on the
    /// same marked range into a single Undo transaction so undoing a committed CJK phrase
    /// reverts the entire composition atomically.
    ///
    /// If the buffer was saved mid-preedit (`saved_undo_depth == Some(undo_stack.len())`)
    /// and the coalesced replacement changes the text, invalidates `saved_undo_depth` so
    /// [`Self::is_dirty`] accurately becomes `true`.
    fn apply_ime_aware_replace(
        &mut self,
        byte_range: Range<usize>,
        normalized: &str,
    ) -> Result<EditDelta, BufferError> {
        self.validate_range(&byte_range)?;
        let can_coalesce = self.marked_range.as_ref() == Some(&byte_range)
            && self.pending_group.is_none()
            && self.undo_stack.last().is_some_and(|last_tx| {
                last_tx.edits.len() == 1
                    && last_tx.edits[0].start_byte == byte_range.start
                    && last_tx.edits[0].start_byte + last_tx.edits[0].new_text.len()
                        == byte_range.end
            });

        if can_coalesce {
            let delta = self.apply_raw_replace(byte_range.start, byte_range.end, normalized);
            let mut text_changed = false;
            let became_noop = if let Some(last_tx) = self.undo_stack.last_mut() {
                text_changed = last_tx.edits[0].new_text != normalized;
                last_tx.edits[0].new_text = normalized.to_string();
                last_tx.edits[0].old_text == last_tx.edits[0].new_text
            } else {
                false
            };
            if text_changed && self.saved_undo_depth == Some(self.undo_stack.len()) {
                self.saved_undo_depth = None;
            }
            if became_noop {
                self.undo_stack.pop();
            }
            self.redo_stack.clear();
            self.revision = self.revision.saturating_add(1);
            self.recompute_dirty();
            return Ok(delta);
        }
        self.replace_range(byte_range, normalized)
    }
}
