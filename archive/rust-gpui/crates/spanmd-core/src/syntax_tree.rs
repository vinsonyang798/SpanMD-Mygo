//! Incremental Markdown syntax tree integration powered by `tree-sitter-md`
//! (dual block + inline grammar) for M3 live editing and syntax highlighting.

use crate::buffer::{DocumentBuffer, EditDelta};
use crate::highlight::{HighlightColor, HighlightSpan, HighlightStyle, HighlightTheme};
use serde::{Deserialize, Serialize};
use std::ops::Range;
use tree_sitter_md::{MarkdownParser, MarkdownTree};

/// Lightweight summary of a Tree-sitter Markdown syntax node.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AstNodeSummary {
    pub kind: String,
    pub byte_range: Range<usize>,
    pub start_row: usize,
    pub end_row: usize,
    pub is_inline: bool,
}

/// Incremental dual-grammar (`LANGUAGE` + `INLINE_LANGUAGE`) Markdown AST holder.
pub struct SyntaxTreeState {
    parser: MarkdownParser,
    tree: Option<MarkdownTree>,
}

impl Default for SyntaxTreeState {
    fn default() -> Self {
        Self::new()
    }
}

impl SyntaxTreeState {
    /// Initialize a new `tree-sitter-md` dual block+inline parser.
    #[must_use]
    pub fn new() -> Self {
        Self {
            parser: MarkdownParser::default(),
            tree: None,
        }
    }

    /// Parse full document text from scratch. Returns `true` if a valid syntax tree was produced.
    pub fn parse(&mut self, source: &str) -> bool {
        self.tree = self.parser.parse(source.as_bytes(), None);
        self.tree.is_some()
    }

    /// Incrementally update the syntax tree using an [`EditDelta`] from [`DocumentBuffer`].
    ///
    /// Falls back to a full reparse if no previous tree exists.
    pub fn apply_edit_and_reparse(&mut self, updated_source: &str, delta: &EditDelta) -> bool {
        if let Some(tree) = self.tree.as_mut() {
            let input_edit = delta.to_tree_sitter_edit();
            tree.edit(&input_edit);
            self.tree = self.parser.parse(updated_source.as_bytes(), Some(tree));
        } else {
            self.tree = self.parser.parse(updated_source.as_bytes(), None);
        }
        self.tree.is_some()
    }

    /// Apply a sequence of [`EditDelta`]s (e.g. from [`DocumentBuffer::undo`] / `redo`) and reparse incrementally.
    pub fn apply_deltas_and_reparse(
        &mut self,
        updated_source: &str,
        deltas: &[EditDelta],
    ) -> bool {
        if let Some(tree) = self.tree.as_mut() {
            for delta in deltas {
                let input_edit = delta.to_tree_sitter_edit();
                tree.edit(&input_edit);
            }
            self.tree = self.parser.parse(updated_source.as_bytes(), Some(tree));
        } else {
            self.tree = self.parser.parse(updated_source.as_bytes(), None);
        }
        self.tree.is_some()
    }

    /// Synchronize the incremental syntax tree from a [`DocumentBuffer`], applying `delta` if provided.
    pub fn sync_with_buffer(&mut self, buffer: &DocumentBuffer, delta: Option<&EditDelta>) -> bool {
        let text = buffer.text();
        match delta {
            Some(d) => self.apply_edit_and_reparse(&text, d),
            None => self.parse(&text),
        }
    }

    /// Whether a parsed syntax tree is currently held.
    #[must_use]
    pub fn has_tree(&self) -> bool {
        self.tree.is_some()
    }

    /// Kind name of the block root node (typically `"document"`).
    #[must_use]
    pub fn root_kind(&self) -> Option<&str> {
        self.tree
            .as_ref()
            .map(|t| t.block_tree().root_node().kind())
    }

    /// Access the underlying `tree_sitter_md::MarkdownTree` for advanced queries.
    #[must_use]
    pub fn markdown_tree(&self) -> Option<&MarkdownTree> {
        self.tree.as_ref()
    }

    /// List direct children of the block document tree (sections / top-level blocks).
    #[must_use]
    pub fn top_level_blocks(&self) -> Vec<AstNodeSummary> {
        let Some(tree) = self.tree.as_ref() else {
            return Vec::new();
        };
        let root = tree.block_tree().root_node();
        let mut cursor = root.walk();
        let mut out = Vec::new();
        for child in root.children(&mut cursor) {
            out.push(AstNodeSummary {
                kind: child.kind().to_string(),
                byte_range: child.start_byte()..child.end_byte(),
                start_row: child.start_position().row,
                end_row: child.end_position().row,
                is_inline: false,
            });
        }
        out
    }

    /// Find the deepest block-level AST node spanning `byte_offset`.
    #[must_use]
    pub fn block_node_at_byte(&self, byte_offset: usize) -> Option<AstNodeSummary> {
        let tree = self.tree.as_ref()?;
        let root = tree.block_tree().root_node();
        let target = root.descendant_for_byte_range(byte_offset, byte_offset)?;
        Some(AstNodeSummary {
            kind: target.kind().to_string(),
            byte_range: target.start_byte()..target.end_byte(),
            start_row: target.start_position().row,
            end_row: target.end_position().row,
            is_inline: false,
        })
    }

    /// Find the deepest inline AST node spanning `byte_offset`, if `byte_offset` lies inside an inline run.
    #[must_use]
    pub fn inline_node_at_byte(&self, byte_offset: usize) -> Option<AstNodeSummary> {
        let tree = self.tree.as_ref()?;
        let block_root = tree.block_tree().root_node();
        let mut node = block_root.descendant_for_byte_range(byte_offset, byte_offset)?;
        loop {
            if let Some(inline_tree) = tree.inline_tree(&node) {
                let inline_root = inline_tree.root_node();
                if let Some(target) =
                    inline_root.descendant_for_byte_range(byte_offset, byte_offset)
                {
                    return Some(AstNodeSummary {
                        kind: target.kind().to_string(),
                        byte_range: target.start_byte()..target.end_byte(),
                        start_row: target.start_position().row,
                        end_row: target.end_position().row,
                        is_inline: true,
                    });
                }
            }
            node = node.parent()?;
        }
    }

    /// Collect all block and inline AST nodes overlapping `byte_range`.
    #[must_use]
    pub fn nodes_overlapping_range(&self, byte_range: Range<usize>) -> Vec<AstNodeSummary> {
        let Some(tree) = self.tree.as_ref() else {
            return Vec::new();
        };
        let mut out = Vec::new();
        collect_overlapping(tree.block_tree().root_node(), &byte_range, false, &mut out);
        let mut stack = vec![tree.block_tree().root_node()];
        while let Some(node) = stack.pop() {
            if node.end_byte() <= byte_range.start || node.start_byte() >= byte_range.end {
                continue;
            }
            if let Some(inline_tree) = tree.inline_tree(&node) {
                collect_overlapping(inline_tree.root_node(), &byte_range, true, &mut out);
            }
            let mut cursor = node.walk();
            for child in node.children(&mut cursor) {
                stack.push(child);
            }
        }
        out.sort_by_key(|n| (n.byte_range.start, n.is_inline, n.byte_range.end));
        out
    }

    /// Produce non-overlapping syntax-highlighted token spans for a single line directly from
    /// the incremental `tree-sitter-md` block + inline trees.
    ///
    /// Returned [`HighlightSpan::byte_range`] values are relative to `line_byte_range.start`,
    /// directly compatible with GPUI `editor_input.rs` line runs.
    #[must_use]
    pub fn highlight_line(
        &self,
        line_text: &str,
        line_byte_range: Range<usize>,
        theme: HighlightTheme,
    ) -> Vec<HighlightSpan> {
        if line_text.is_empty() || line_byte_range.start >= line_byte_range.end {
            return Vec::new();
        }
        let base_style = base_text_style(theme);
        let Some(tree) = self.tree.as_ref() else {
            return vec![HighlightSpan {
                byte_range: 0..line_text.len(),
                text: line_text.to_string(),
                style: base_style,
            }];
        };

        let line_len = line_text.len();
        let line_start = line_byte_range.start;
        let line_end = line_byte_range.start + line_len;
        let clamped_range = line_start..line_end;

        // Collect styled intervals `(rel_range, priority, style)` from overlapping block + inline nodes.
        let mut intervals: Vec<(Range<usize>, u8, HighlightStyle)> = Vec::new();
        collect_styled_intervals(
            tree.block_tree().root_node(),
            &clamped_range,
            false,
            theme,
            &mut intervals,
        );

        let mut stack = vec![tree.block_tree().root_node()];
        while let Some(node) = stack.pop() {
            if node.end_byte() <= clamped_range.start || node.start_byte() >= clamped_range.end {
                continue;
            }
            if let Some(inline_tree) = tree.inline_tree(&node) {
                collect_styled_intervals(
                    inline_tree.root_node(),
                    &clamped_range,
                    true,
                    theme,
                    &mut intervals,
                );
            }
            let mut cursor = node.walk();
            for child in node.children(&mut cursor) {
                stack.push(child);
            }
        }

        if intervals.is_empty() {
            return vec![HighlightSpan {
                byte_range: 0..line_len,
                text: line_text.to_string(),
                style: base_style,
            }];
        }

        // Gather all valid UTF-8 char-boundary cut points within `0..=line_len`.
        let mut boundaries = Vec::with_capacity(intervals.len() * 2 + 2);
        boundaries.push(0);
        boundaries.push(line_len);
        for (r, _, _) in &intervals {
            let s = snap_to_char_boundary(line_text, r.start);
            let e = snap_to_char_boundary(line_text, r.end);
            if s < e {
                boundaries.push(s);
                boundaries.push(e);
            }
        }
        boundaries.sort_unstable();
        boundaries.dedup();

        // Emit merged non-overlapping spans choosing the highest-priority (most specific) style per segment.
        let mut spans: Vec<HighlightSpan> = Vec::with_capacity(boundaries.len());
        for pair in boundaries.windows(2) {
            let seg_start = pair[0];
            let seg_end = pair[1];
            if seg_start >= seg_end {
                continue;
            }
            let mut best_priority = 0u8;
            let mut best_style = base_style;
            for (r, prio, style) in &intervals {
                if r.start <= seg_start && r.end >= seg_end && *prio >= best_priority {
                    best_priority = *prio;
                    best_style = *style;
                }
            }
            if let Some(last) = spans.last_mut()
                && last.style == best_style
                && last.byte_range.end == seg_start
            {
                last.byte_range.end = seg_end;
                last.text.push_str(&line_text[seg_start..seg_end]);
            } else {
                spans.push(HighlightSpan {
                    byte_range: seg_start..seg_end,
                    text: line_text[seg_start..seg_end].to_string(),
                    style: best_style,
                });
            }
        }

        spans
    }

    /// Highlight a half-open line range `line_range` directly from a [`DocumentBuffer`] using the
    /// incremental `tree-sitter-md` syntax tree.
    #[must_use]
    pub fn highlight_lines(
        &self,
        buffer: &DocumentBuffer,
        line_range: Range<usize>,
        theme: HighlightTheme,
    ) -> Vec<Vec<HighlightSpan>> {
        let total = buffer.len_lines();
        if total == 0 || line_range.start >= total {
            return Vec::new();
        }
        let end = line_range.end.min(total);
        let mut out = Vec::with_capacity(end.saturating_sub(line_range.start));
        for line_idx in line_range.start..end {
            let byte_range = buffer.line_byte_range(line_idx);
            let line_text = buffer.slice_bytes(byte_range.clone());
            out.push(self.highlight_line(&line_text, byte_range, theme));
        }
        out
    }
}

fn collect_overlapping(
    node: tree_sitter::Node<'_>,
    range: &Range<usize>,
    is_inline: bool,
    out: &mut Vec<AstNodeSummary>,
) {
    if node.end_byte() <= range.start || node.start_byte() >= range.end {
        return;
    }
    if node.parent().is_some() {
        out.push(AstNodeSummary {
            kind: node.kind().to_string(),
            byte_range: node.start_byte()..node.end_byte(),
            start_row: node.start_position().row,
            end_row: node.end_position().row,
            is_inline,
        });
    }
    let mut cursor = node.walk();
    for child in node.children(&mut cursor) {
        collect_overlapping(child, range, is_inline, out);
    }
}

fn collect_styled_intervals(
    node: tree_sitter::Node<'_>,
    line_range: &Range<usize>,
    is_inline: bool,
    theme: HighlightTheme,
    out: &mut Vec<(Range<usize>, u8, HighlightStyle)>,
) {
    if node.end_byte() <= line_range.start || node.start_byte() >= line_range.end {
        return;
    }
    if let Some((prio, style)) = style_for_markdown_node(node.kind(), is_inline, theme) {
        let rel_start = node.start_byte().saturating_sub(line_range.start);
        let rel_end = node.end_byte().min(line_range.end) - line_range.start;
        if rel_start < rel_end {
            out.push((rel_start..rel_end, prio, style));
        }
    }
    let mut cursor = node.walk();
    for child in node.children(&mut cursor) {
        collect_styled_intervals(child, line_range, is_inline, theme, out);
    }
}

fn base_text_style(theme: HighlightTheme) -> HighlightStyle {
    let fg = match theme {
        HighlightTheme::Dark => HighlightColor::new(0xdf, 0xe1, 0xe5, 0xff),
        HighlightTheme::Light => HighlightColor::new(0x24, 0x29, 0x2f, 0xff),
    };
    HighlightStyle {
        fg,
        bold: false,
        italic: false,
        underline: false,
    }
}

fn style_for_markdown_node(
    kind: &str,
    is_inline: bool,
    theme: HighlightTheme,
) -> Option<(u8, HighlightStyle)> {
    let dark = matches!(theme, HighlightTheme::Dark);
    let make = |r, g, b, bold, italic, underline| HighlightStyle {
        fg: HighlightColor::new(r, g, b, 0xff),
        bold,
        italic,
        underline,
    };

    let (prio, style) = match kind {
        // Headings
        "atx_heading" | "setext_heading" | "heading_content" => (
            10,
            if dark {
                make(0x58, 0xa6, 0xff, true, false, false)
            } else {
                make(0x05, 0x50, 0xae, true, false, false)
            },
        ),
        "atx_h1_marker"
        | "atx_h2_marker"
        | "atx_h3_marker"
        | "atx_h4_marker"
        | "atx_h5_marker"
        | "atx_h6_marker"
        | "setext_h1_underline"
        | "setext_h2_underline" => (
            20,
            if dark {
                make(0x79, 0xc0, 0xff, true, false, false)
            } else {
                make(0x09, 0x69, 0xda, true, false, false)
            },
        ),
        // Fenced / indented code blocks & info strings
        "fenced_code_block" | "indented_code_block" | "code_fence_content" => (
            12,
            if dark {
                make(0x7e, 0xe7, 0x87, false, false, false)
            } else {
                make(0x11, 0x63, 0x29, false, false, false)
            },
        ),
        "fenced_code_block_delimiter" | "info_string" | "language" => (
            22,
            if dark {
                make(0xff, 0xa6, 0x57, false, false, false)
            } else {
                make(0x95, 0x38, 0x00, false, false, false)
            },
        ),
        // Quotes, lists, task markers, thematic breaks, tables
        "block_quote_marker"
        | "list_marker_minus"
        | "list_marker_plus"
        | "list_marker_star"
        | "list_marker_dot"
        | "list_marker_parenthesis"
        | "task_list_marker_checked"
        | "task_list_marker_unchecked"
        | "thematic_break"
        | "pipe_table_delimiter_row" => (
            18,
            if dark {
                make(0xff, 0xa6, 0x57, true, false, false)
            } else {
                make(0x95, 0x38, 0x00, true, false, false)
            },
        ),
        // Inline emphasis / strong / strikethrough
        "strong_emphasis" => (
            30,
            if dark {
                make(0xf0, 0xb8, 0x6e, true, false, false)
            } else {
                make(0x95, 0x38, 0x00, true, false, false)
            },
        ),
        "emphasis" => (
            30,
            if dark {
                make(0xd2, 0xa8, 0xff, false, true, false)
            } else {
                make(0x66, 0x39, 0xba, false, true, false)
            },
        ),
        "strikethrough" => (
            28,
            if dark {
                make(0x8b, 0x94, 0x9e, false, false, false)
            } else {
                make(0x6e, 0x77, 0x81, false, false, false)
            },
        ),
        // Inline code spans
        "code_span" => (
            35,
            if dark {
                make(0x7e, 0xe7, 0x87, false, false, false)
            } else {
                make(0x11, 0x63, 0x29, false, false, false)
            },
        ),
        // Links & images
        "link_text" | "link_label" | "image_description" => (
            32,
            if dark {
                make(0x79, 0xc0, 0xff, false, false, false)
            } else {
                make(0x09, 0x69, 0xda, false, false, false)
            },
        ),
        "link_destination" | "uri_autolink" | "email_autolink" => (
            36,
            if dark {
                make(0x58, 0xa6, 0xff, false, false, true)
            } else {
                make(0x09, 0x69, 0xda, false, false, true)
            },
        ),
        // HTML & escapes & inline delimiters
        "html_tag" | "html_block" | "backslash_escape" => (
            34,
            if dark {
                make(0xff, 0x7b, 0x72, false, false, false)
            } else {
                make(0xcf, 0x22, 0x2e, false, false, false)
            },
        ),
        "emphasis_delimiter"
        | "code_span_delimiter"
        | "strikethrough_delimiter"
        | "latex_span_delimiter" => (
            40,
            if dark {
                make(0x8b, 0x94, 0x9e, false, false, false)
            } else {
                make(0x6e, 0x77, 0x81, false, false, false)
            },
        ),
        _ if is_inline && kind.contains("latex") => (
            35,
            if dark {
                make(0x56, 0xd4, 0xdd, false, false, false)
            } else {
                make(0x05, 0x50, 0xae, false, false, false)
            },
        ),
        _ => return None,
    };

    Some((prio, style))
}

fn snap_to_char_boundary(s: &str, idx: usize) -> usize {
    let mut i = idx.min(s.len());
    while i > 0 && !s.is_char_boundary(i) {
        i -= 1;
    }
    i
}
