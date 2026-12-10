//! Obsidian-style Live Preview active-block helper for M3.
//!
//! Only the block containing the active cursor expands raw Markdown markers;
//! all inactive blocks fold into cleanly rendered output without mutating buffer offsets.

use crate::buffer::DocumentBuffer;
use crate::markdown::MarkdownDocument;
use serde::{Deserialize, Serialize};
use std::ops::Range;

/// Computed active-block state for `EditorMode::LivePreview`.
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct LivePreviewState {
    /// Clamped cursor byte offset in the buffer.
    pub active_byte: usize,
    /// 0-indexed line containing the cursor.
    pub active_line: usize,
    /// Top-level block index in [`MarkdownDocument::blocks`] currently expanded to raw Markdown.
    pub active_block_index: Option<usize>,
    /// Source byte span covering the expanded block (extended to include the cursor line when
    /// pressing `Enter` or `Right` places the cursor on an inter-block blank line).
    pub active_block_span: Option<Range<usize>>,
    /// 0-indexed half-open line range (`start_line..end_line_exclusive`) of the expanded block.
    /// Guaranteed to include `active_line` so the caret and IME bounds remain visible even on
    /// newly created trailing blank lines.
    pub active_block_line_range: Option<Range<usize>>,
}

impl LivePreviewState {
    /// Compute the active Live Preview expansion state for a cursor byte offset.
    ///
    /// Always expands [`Self::active_block_line_range`] and [`Self::active_block_span`] to cover
    /// the cursor's current line even when the cursor sits on an inter-block blank line right
    /// after pressing `Enter` or `Right` at the end of a block.
    #[must_use]
    pub fn compute(doc: &MarkdownDocument, buffer: &DocumentBuffer, cursor_byte: usize) -> Self {
        let clamped = buffer.clamp_cursor_byte(cursor_byte);
        let pos = buffer.byte_to_position(clamped);
        let total_lines = buffer.len_lines().max(1);
        let clamped_line = pos.line.min(total_lines - 1);

        let active_block_index = doc.block_index_for_byte_offset(clamped);

        let line_range = match active_block_index.and_then(|idx| doc.block_line_range(idx)) {
            Some(range) => {
                let start = range.start.min(clamped_line);
                let end = range.end.max(clamped_line + 1).min(total_lines);
                start..end.max(start + 1)
            }
            None => clamped_line..(clamped_line + 1),
        };

        let active_block_span = match active_block_index.and_then(|idx| doc.block_byte_span(idx)) {
            Some(span) => {
                let expanded_start = span.start.min(buffer.line_start_byte(line_range.start));
                let expanded_end = span
                    .end
                    .max(buffer.line_end_byte(line_range.end.saturating_sub(1)))
                    .max(clamped);
                Some(expanded_start..expanded_end)
            }
            None => {
                let start = buffer.line_start_byte(line_range.start);
                let end = buffer
                    .line_end_byte(line_range.end.saturating_sub(1))
                    .max(clamped);
                Some(start..end)
            }
        };

        Self {
            active_byte: clamped,
            active_line: clamped_line,
            active_block_index,
            active_block_span,
            active_block_line_range: Some(line_range),
        }
    }

    /// Compute Live Preview state directly by activating a specific top-level block index
    /// (e.g. when the user clicks on an inactive rendered block).
    ///
    /// Returns `(new_state, target_cursor_byte)` placed at the start of the block.
    #[must_use]
    pub fn activate_block(
        doc: &MarkdownDocument,
        buffer: &DocumentBuffer,
        block_index: usize,
    ) -> Option<(Self, usize)> {
        let span = doc.block_byte_span(block_index)?;
        let target_byte = buffer.clamp_cursor_byte(span.start);
        let pos = buffer.byte_to_position(target_byte);
        let state = Self {
            active_byte: target_byte,
            active_line: pos.line,
            active_block_index: Some(block_index),
            active_block_span: Some(span),
            active_block_line_range: doc.block_line_range(block_index),
        };
        Some((state, target_byte))
    }

    /// Step backward to the previous top-level block (e.g. pressing `Up` on the first line
    /// of the currently expanded block). Returns `(new_state, target_cursor_byte)` positioned
    /// at the end of the previous block's last line.
    #[must_use]
    pub fn step_to_prev_block(
        &self,
        doc: &MarkdownDocument,
        buffer: &DocumentBuffer,
    ) -> Option<(Self, usize)> {
        let prev_idx = self.active_block_index?.checked_sub(1)?;
        let line_range = doc.block_line_range(prev_idx)?;
        let last_line = line_range.end.saturating_sub(1);
        let target_byte = buffer.line_end_byte(last_line);
        let state = Self {
            active_byte: target_byte,
            active_line: last_line,
            active_block_index: Some(prev_idx),
            active_block_span: doc.block_byte_span(prev_idx),
            active_block_line_range: Some(line_range),
        };
        Some((state, target_byte))
    }

    /// Step forward to the next top-level block (e.g. pressing `Down` on the last line
    /// of the currently expanded block). Returns `(new_state, target_cursor_byte)` positioned
    /// at the start of the next block's first line.
    #[must_use]
    pub fn step_to_next_block(
        &self,
        doc: &MarkdownDocument,
        buffer: &DocumentBuffer,
    ) -> Option<(Self, usize)> {
        let next_idx = self.active_block_index? + 1;
        if next_idx >= doc.blocks.len() {
            return None;
        }
        Self::activate_block(doc, buffer, next_idx)
    }

    /// Returns `true` when the cursor sits on the first line of the active block.
    #[must_use]
    pub fn is_on_first_line_of_active_block(&self) -> bool {
        self.active_block_line_range
            .as_ref()
            .is_some_and(|r| self.active_line <= r.start)
    }

    /// Returns `true` when the cursor sits on the last line of the active block.
    #[must_use]
    pub fn is_on_last_line_of_active_block(&self) -> bool {
        self.active_block_line_range
            .as_ref()
            .is_some_and(|r| self.active_line + 1 >= r.end)
    }

    /// Returns `true` if `block_index` should be rendered as raw editable Markdown source.
    #[must_use]
    pub fn is_block_expanded(&self, block_index: usize) -> bool {
        self.active_block_index == Some(block_index)
    }

    /// Returns `true` if `byte_offset` falls inside the currently expanded block.
    #[must_use]
    pub fn is_byte_in_active_block(&self, byte_offset: usize) -> bool {
        match &self.active_block_span {
            Some(span) => byte_offset >= span.start && byte_offset <= span.end,
            None => false,
        }
    }

    /// Extract the raw Markdown source slice of the active block, if any.
    #[must_use]
    pub fn active_raw_source(&self, buffer: &DocumentBuffer) -> Option<String> {
        let span = self.active_block_span.clone()?;
        Some(buffer.slice_bytes(span))
    }
}
