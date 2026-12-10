//! Markdown inline formatting toggle helpers (`**`, `*`, `` ` ``, `~~`) on [`DocumentBuffer`].

use super::{BufferError, DocumentBuffer, EditDelta, Selection};
use std::ops::Range;

impl DocumentBuffer {
    /// Toggle inline Markdown formatting markers (`**`, `*`, `` ` ``, `~~`, etc.) around `range`.
    ///
    /// - If `range` is already wrapped (either inside `range` or immediately outside `range`),
    ///   removes the markers and keeps the inner text selected.
    /// - If `range` is empty, inserts `"{marker}{marker}"` and places the caret in the middle.
    /// - Otherwise wraps the selected text with `marker` and keeps the inner text selected.
    pub fn toggle_inline_wrap(
        &mut self,
        range: Range<usize>,
        marker: &str,
    ) -> Result<(Selection, EditDelta), BufferError> {
        let start = self.clamp_cursor_byte(range.start);
        let end = self.clamp_cursor_byte(range.end).max(start);
        let mlen = marker.len();

        if mlen == 0 {
            let delta = self.replace_range(start..end, &self.slice_bytes(start..end))?;
            let sel = Selection::new(start, end);
            self.selection = sel;
            return Ok((sel, delta));
        }

        let selected = self.slice_bytes(start..end);

        // Case 1: The selection itself starts and ends with `marker` -> unwrap inside.
        let wrapped_inside = selected.len() >= mlen * 2
            && selected.starts_with(marker)
            && selected.ends_with(marker)
            && !(marker == "*"
                && selected.starts_with("**")
                && selected.ends_with("**")
                && selected.len() >= 4);
        if wrapped_inside {
            let inner = &selected[mlen..(selected.len() - mlen)];
            let delta = self.replace_range(start..end, inner)?;
            let next_sel = Selection::new(start, start + inner.len());
            self.selection = next_sel;
            self.marked_range = None;
            return Ok((next_sel, delta));
        }

        // Case 2: Immediately surrounding text matches `marker` -> unwrap outside.
        let outer_matches = if marker == "*" {
            // For `*`, distinguish `*text*` (1) / `***text***` (3) from bold-only `**text**` (2).
            let left_stars = self.count_adjacent_stars_left(start);
            let right_stars = self.count_adjacent_stars_right(end);
            left_stars.min(right_stars) % 2 == 1
        } else {
            let has_outer_left = start >= mlen
                && self.is_char_boundary(start - mlen)
                && self.slice_bytes((start - mlen)..start) == marker;
            let has_outer_right = end + mlen <= self.len_bytes()
                && self.is_char_boundary(end + mlen)
                && self.slice_bytes(end..(end + mlen)) == marker;
            has_outer_left && has_outer_right
        };
        if outer_matches {
            let outer_start = start - mlen;
            let outer_end = end + mlen;
            let delta = self.replace_range(outer_start..outer_end, &selected)?;
            let next_sel = Selection::new(outer_start, outer_start + selected.len());
            self.selection = next_sel;
            self.marked_range = None;
            return Ok((next_sel, delta));
        }

        // Case 3: Empty selection -> insert marker pair and place caret in the middle.
        if start == end {
            let pair = format!("{marker}{marker}");
            let delta = self.replace_range(start..start, &pair)?;
            let caret = Selection::caret(start + mlen);
            self.selection = caret;
            self.marked_range = None;
            return Ok((caret, delta));
        }

        // Case 4: Wrap non-empty selection and keep inner text selected.
        let wrapped = format!("{marker}{selected}{marker}");
        let delta = self.replace_range(start..end, &wrapped)?;
        let next_sel = Selection::new(start + mlen, start + mlen + selected.len());
        self.selection = next_sel;
        self.marked_range = None;
        Ok((next_sel, delta))
    }

    fn count_adjacent_stars_left(&self, start: usize) -> usize {
        let mut count = 0usize;
        while start > count
            && self.is_char_boundary(start - count - 1)
            && self.slice_bytes((start - count - 1)..(start - count)) == "*"
        {
            count += 1;
        }
        count
    }

    fn count_adjacent_stars_right(&self, end: usize) -> usize {
        let mut count = 0usize;
        while end + count < self.len_bytes()
            && self.is_char_boundary(end + count + 1)
            && self.slice_bytes((end + count)..(end + count + 1)) == "*"
        {
            count += 1;
        }
        count
    }
}
