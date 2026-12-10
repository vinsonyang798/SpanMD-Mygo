//! Headless Markdown document & editing engine for SpanMD.
//!
//! Zero GPUI dependency and zero direct filesystem I/O.

pub mod buffer;
pub mod highlight;
pub mod live_preview;
pub mod markdown;
pub mod mode;
pub mod syntax_tree;

pub use buffer::{
    BufferError, DocumentBuffer, EditDelta, EditTransaction, LineEnding, Position, Selection,
};
pub use highlight::{CodeHighlighter, HighlightColor, HighlightSpan, HighlightStyle, HighlightTheme};
pub use live_preview::LivePreviewState;
pub use markdown::{
    Block, CodeBlockData, InlineSpan, ListItem, MarkdownDocument, OutlineItem, TableAlignment,
    slugify_heading,
};
pub use mode::{EditorMode, ParseEditorModeError};
pub use syntax_tree::{AstNodeSummary, SyntaxTreeState};

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn editor_mode_serde_labels_and_cycling() {
        let cases = [
            (EditorMode::Read, "read", "Read", EditorMode::Source),
            (EditorMode::Source, "source", "Source", EditorMode::Split),
            (EditorMode::Split, "split", "Split", EditorMode::LivePreview),
            (
                EditorMode::LivePreview,
                "live_preview",
                "LivePreview",
                EditorMode::Read,
            ),
        ];

        for (mode, expected_str, expected_label, expected_next) in cases {
            assert_eq!(mode.as_str(), expected_str);
            assert_eq!(mode.display_label(), expected_label);
            assert_eq!(mode.to_string(), expected_label);
            assert_eq!(mode.next_mode(), expected_next);
            assert_eq!(expected_next.prev_mode(), mode);

            let serialized = serde_json::to_string(&mode).unwrap();
            assert_eq!(serialized, format!("\"{expected_str}\""));
            let round_trip: EditorMode = serde_json::from_str(&serialized).unwrap();
            assert_eq!(round_trip, mode);
            assert_eq!(EditorMode::from_str_id(expected_str), Some(mode));
            assert_eq!(EditorMode::from_str_id(expected_label), Some(mode));
        }
    }

    #[test]
    fn rope_offsets_cjk_emoji_and_utf16_bidirectional() {
        // '你' = 3 UTF-8 bytes, 1 char, 1 UTF-16 CU
        // '🚀' = 4 UTF-8 bytes, 1 char, 2 UTF-16 CUs (surrogate pair)
        let text = "Hello 你好\nRust 🚀 世界";
        let buf = DocumentBuffer::new(text);
        assert_eq!(buf.line_ending(), LineEnding::Lf);
        assert_eq!(buf.text(), text);

        // Position of '好' on line 0: "Hello 你" = 6 + 3 = 9 bytes, char col = 7, utf16 col = 7
        let hao_byte = text.find('好').unwrap();
        assert_eq!(buf.byte_to_position(hao_byte), Position::new(0, 7));
        assert_eq!(buf.line_col_to_byte(0, 7), hao_byte);
        assert_eq!(buf.byte_to_line_utf16_col(hao_byte), (0, 7));
        assert_eq!(buf.line_utf16_col_to_byte(0, 7), hao_byte);

        // Position of '世' on line 1 after "Rust 🚀 ":
        // chars on line 1 before '世': 'R','u','s','t',' ','🚀',' ' => 7 chars
        // UTF-16 CUs on line 1 before '世': 5 + 2 + 1 = 8 UTF-16 CUs
        let shi_byte = text.find('世').unwrap();
        assert_eq!(buf.byte_to_position(shi_byte), Position::new(1, 7));
        assert_eq!(buf.line_col_to_byte(1, 7), shi_byte);

        let (line, utf16_col) = buf.byte_to_line_utf16_col(shi_byte);
        assert_eq!((line, utf16_col), (1, 8));
        assert_eq!(buf.line_utf16_col_to_byte(line, utf16_col), shi_byte);

        let global_utf16 = buf.byte_to_utf16_offset(shi_byte);
        assert_eq!(buf.utf16_offset_to_byte(global_utf16), shi_byte);

        // Mid-character byte index clamps cleanly to char start.
        assert!(!buf.is_char_boundary(hao_byte + 1));
        assert_eq!(buf.clamp_cursor_byte(hao_byte + 1), hao_byte);
    }

    #[test]
    fn line_ending_fidelity_and_undo_redo_transactions() {
        let crlf_doc = "# Title\r\n\r\nLine 1\r\nLine 2\r\n";
        let mut buf = DocumentBuffer::new(crlf_doc);
        assert_eq!(buf.line_ending(), LineEnding::Crlf);
        assert!(!buf.is_dirty());
        assert_eq!(buf.to_serialized_string(), crlf_doc);

        // Insert a newline using LF input; insert_text normalizes it to CRLF.
        let pos = buf.text().find("Line 2").unwrap();
        buf.insert_text(pos, "Inserted\n").unwrap();
        assert!(buf.is_dirty());
        assert_eq!(
            buf.to_serialized_string(),
            "# Title\r\n\r\nLine 1\r\nInserted\r\nLine 2\r\n"
        );

        // Undo restores exact original CRLF bytes.
        assert!(buf.can_undo());
        buf.undo().unwrap();
        assert_eq!(buf.to_serialized_string(), crlf_doc);
        assert!(buf.can_redo());

        // Redo reapplies exact edit.
        buf.redo().unwrap();
        assert_eq!(
            buf.to_serialized_string(),
            "# Title\r\n\r\nLine 1\r\nInserted\r\nLine 2\r\n"
        );

        // Atomic multi-edit transaction.
        buf.begin_transaction();
        buf.insert(0, "A").unwrap();
        buf.insert(1, "B").unwrap();
        buf.commit_transaction();
        assert!(buf.text().starts_with("AB# Title"));
        buf.undo().unwrap();
        assert!(buf.text().starts_with("# Title"));

        buf.mark_saved();
        assert!(!buf.is_dirty());
    }

    #[test]
    fn markdown_parser_extracts_gfm_math_mermaid_outline_and_exact_spans() {
        let md = r#"# SpanMD 文档

Intro with **bold**, *italic*, ~~strike~~, `code`, [link](https://example.com), ![img](./a.png), and inline math $E = mc^2$.

## Features & Tables

| Column A | Column B |
| :--- | ---: |
| 左对齐 | 100 |

- [x] Task done
- [ ] Task pending
  - Nested item

> Blockquote line

---

```rust
fn main() {
    println!("Hello");
}
```

$$
\sum_{i=1}^n i = \frac{n(n+1)}{2}
$$

```math
a^2 + b^2 = c^2
```

```mermaid
flowchart LR
    A[Start] --> B[End]
```
"#;

        let doc = MarkdownDocument::parse(md);
        assert_eq!(doc.outline.len(), 2);
        assert_eq!(doc.outline[0].level, 1);
        assert_eq!(doc.outline[0].title, "SpanMD 文档");
        assert_eq!(doc.outline[0].anchor_id, "spanmd-文档");
        assert_eq!(doc.outline[0].line, 0);
        assert_eq!(&md[doc.outline[0].byte_span.clone()], "# SpanMD 文档\n");

        assert_eq!(doc.outline[1].level, 2);
        assert_eq!(doc.outline[1].title, "Features & Tables");
        assert_eq!(doc.outline[1].anchor_id, "features-tables");

        // Verify paragraph rich inlines including InlineMath.
        let para = doc
            .blocks
            .iter()
            .find_map(|b| match b {
                Block::Paragraph { inlines, .. } => Some(inlines),
                _ => None,
            })
            .expect("expected intro paragraph");
        assert!(para.iter().any(|s| matches!(s, InlineSpan::Strong { .. })));
        assert!(para.iter().any(|s| matches!(s, InlineSpan::Emphasis { .. })));
        assert!(para
            .iter()
            .any(|s| matches!(s, InlineSpan::Strikethrough { .. })));
        assert!(para.iter().any(|s| matches!(s, InlineSpan::Code { code, .. } if code == "code")));
        assert!(para.iter().any(|s| matches!(s, InlineSpan::Link { dest_url, .. } if dest_url == "https://example.com")));
        assert!(para.iter().any(|s| matches!(s, InlineSpan::Image { dest_url, alt, .. } if dest_url == "./a.png" && alt == "img")));
        assert!(para
            .iter()
            .any(|s| matches!(s, InlineSpan::InlineMath { latex, .. } if latex == "E = mc^2")));

        // Verify GFM Table.
        let table = doc
            .blocks
            .iter()
            .find_map(|b| match b {
                Block::Table {
                    headers,
                    alignments,
                    rows,
                    ..
                } => Some((headers, alignments, rows)),
                _ => None,
            })
            .expect("expected table block");
        assert_eq!(table.0.len(), 2);
        assert_eq!(table.1, &vec![TableAlignment::Left, TableAlignment::Right]);
        assert_eq!(table.2.len(), 1);
        assert_eq!(InlineSpan::plain_text(&table.2[0][0]), "左对齐");

        // Verify Task List & nested list.
        let list = doc
            .blocks
            .iter()
            .find_map(|b| match b {
                Block::List { items, ordered, .. } => Some((items, *ordered)),
                _ => None,
            })
            .expect("expected list block");
        assert!(!list.1);
        assert_eq!(list.0.len(), 2);
        assert_eq!(list.0[0].checked, Some(true));
        assert_eq!(list.0[1].checked, Some(false));
        assert!(list.0[1]
            .blocks
            .iter()
            .any(|b| matches!(b, Block::List { .. })));

        // Verify BlockQuote & ThematicBreak.
        assert!(doc
            .blocks
            .iter()
            .any(|b| matches!(b, Block::BlockQuote { .. })));
        assert!(doc
            .blocks
            .iter()
            .any(|b| matches!(b, Block::ThematicBreak { .. })));

        // Verify CodeBlock + syntax highlighting tokens.
        let code_block = doc
            .blocks
            .iter()
            .find_map(|b| match b {
                Block::CodeBlock(cb) => Some(cb),
                _ => None,
            })
            .expect("expected rust code block");
        assert_eq!(code_block.language.as_deref(), Some("rust"));
        assert!(code_block.fenced);
        let highlighted = code_block.highlight_lines(HighlightTheme::Dark);
        assert_eq!(highlighted.len(), 3);
        assert!(!highlighted[0].is_empty());

        // Verify both $$...$$ and ```math display math blocks.
        let math_blocks: Vec<&str> = doc
            .blocks
            .iter()
            .filter_map(|b| match b {
                Block::DisplayMath { latex, .. } => Some(latex.as_str()),
                _ => None,
            })
            .collect();
        assert_eq!(math_blocks.len(), 2);
        assert!(math_blocks[0].contains("\\sum_{i=1}^n"));
        assert_eq!(math_blocks[1], "a^2 + b^2 = c^2");

        // Verify Mermaid block.
        let mermaid = doc
            .blocks
            .iter()
            .find_map(|b| match b {
                Block::Mermaid { source, .. } => Some(source.as_str()),
                _ => None,
            })
            .expect("expected mermaid block");
        assert!(mermaid.starts_with("flowchart LR"));

        // Verify every block's byte_span is valid within `md`.
        for block in &doc.blocks {
            let span = block.byte_span();
            assert!(span.start <= span.end && span.end <= md.len());
            assert!(md.is_char_boundary(span.start));
            assert!(md.is_char_boundary(span.end));
        }
    }

    #[test]
    fn tree_sitter_incremental_ast_and_live_preview_state() {
        let initial = "# Heading One\n\nParagraph with **bold** text.\n";
        let mut buf = DocumentBuffer::new(initial);
        let mut ast = SyntaxTreeState::new();

        assert!(ast.parse(&buf.text()));
        assert!(ast.has_tree());
        assert_eq!(ast.root_kind(), Some("document"));
        assert!(!ast.top_level_blocks().is_empty());

        let bold_byte = buf.text().find("bold").unwrap();
        let inline_node = ast.inline_node_at_byte(bold_byte);
        assert!(inline_node.is_some());
        assert!(inline_node.unwrap().is_inline);

        // Incremental edit and reparse.
        let delta = buf.insert(bold_byte, "very ").unwrap();
        assert!(ast.apply_edit_and_reparse(&buf.text(), &delta));
        assert!(buf.text().contains("**very bold**"));

        // Live preview expands only the active block containing the cursor.
        let doc = MarkdownDocument::parse_buffer(&buf);
        let lp = LivePreviewState::compute(&doc, &buf, bold_byte);
        assert_eq!(lp.active_block_index, Some(1));
        assert!(!lp.is_block_expanded(0));
        assert!(lp.is_block_expanded(1));
        assert!(lp
            .active_raw_source(&buf)
            .unwrap()
            .contains("**very bold**"));
    }

    #[test]
    fn footnote_definitions_are_structured_and_do_not_leak_to_root() {
        let md = "Body with reference[^note1].\n\n[^note1]: First footnote paragraph.\n\n    Second footnote paragraph.\n";
        let doc = MarkdownDocument::parse(md);

        assert_eq!(doc.blocks.len(), 2);
        assert!(matches!(doc.blocks[0], Block::Paragraph { .. }));

        match &doc.blocks[1] {
            Block::FootnoteDefinition {
                label,
                blocks,
                byte_span,
            } => {
                assert_eq!(label, "note1");
                assert_eq!(blocks.len(), 2);
                assert_eq!(doc.blocks[1].kind_name(), "footnote_definition");
                assert!(byte_span.start < byte_span.end && byte_span.end <= md.len());
                assert!(md[byte_span.clone()].contains("[^note1]:"));
            }
            other => panic!("expected FootnoteDefinition block, got {other:?}"),
        }
    }

    #[test]
    fn undo_redo_dirty_watermark_and_cursor_clamp_on_reload() {
        let mut buf = DocumentBuffer::new("Hello 你好世界");
        assert!(!buf.is_dirty());

        // Edit -> dirty -> undo back to initial clean state -> clean!
        buf.insert(0, "Prefix ").unwrap();
        assert!(buf.is_dirty());
        buf.undo().unwrap();
        assert!(!buf.is_dirty(), "undoing back to clean state must clear dirty");

        // Redo -> dirty again -> mark_saved -> clean at depth 1.
        buf.redo().unwrap();
        assert!(buf.is_dirty());
        buf.mark_saved();
        assert!(!buf.is_dirty());

        // Undo past saved point -> dirty; redo back to saved point -> clean again.
        buf.undo().unwrap();
        assert!(buf.is_dirty());
        buf.redo().unwrap();
        assert!(!buf.is_dirty());

        // Diverge history after undoing past saved point: saved state becomes unreachable.
        buf.undo().unwrap();
        assert!(buf.is_dirty());
        buf.insert(0, "Alt ").unwrap();
        assert!(buf.is_dirty());
        buf.undo().unwrap();
        assert!(
            buf.is_dirty(),
            "after diverging past saved state, undoing remains dirty"
        );

        // Safe UTF-8 char-boundary cursor clamping on reload.
        let orig_len = buf.len_bytes();
        // Reload with multi-byte CJK text; pass an interior byte offset and an out-of-bounds offset.
        let clamped_mid = buf.reload_from_disk_clamping_cursor("中文测试", 2);
        assert_eq!(clamped_mid, 0);
        assert!(buf.is_char_boundary(clamped_mid));
        assert!(!buf.is_dirty());

        let clamped_eof = buf.reload_from_disk_clamping_cursor("短", orig_len + 100);
        assert_eq!(clamped_eof, "短".len());
        assert!(buf.is_char_boundary(clamped_eof));
        assert_eq!(buf.clamp_cursor_byte(1), 0);
    }

    #[test]
    fn line_ending_serde_and_lone_cr_preservation_match_fs() {
        assert_eq!(serde_json::to_string(&LineEnding::Lf).unwrap(), "\"LF\"");
        assert_eq!(serde_json::to_string(&LineEnding::Crlf).unwrap(), "\"CRLF\"");
        assert_eq!(
            serde_json::from_str::<LineEnding>("\"LF\"").unwrap(),
            LineEnding::Lf
        );
        assert_eq!(
            serde_json::from_str::<LineEnding>("\"CRLF\"").unwrap(),
            LineEnding::Crlf
        );
        assert_eq!(LineEnding::Lf.to_string(), "LF");
        assert_eq!(LineEnding::Crlf.to_string(), "CRLF");
        assert_eq!(LineEnding::Lf.newline(), "\n");
        assert_eq!(LineEnding::Crlf.newline(), "\r\n");

        // Lone '\r' must be preserved verbatim (not expanded to "\r\n" or stripped).
        let with_lone_cr = "a\rb\nc\r\nd";
        assert_eq!(LineEnding::Lf.apply(with_lone_cr), "a\rb\nc\nd");
        assert_eq!(LineEnding::Crlf.apply(with_lone_cr), "a\rb\r\nc\r\nd");
    }

    #[test]
    fn m3_selection_utf16_ranges_and_word_crlf_deletion() {
        let text = "Hello 你好 🚀!\r\nSecond line";
        let mut buf = DocumentBuffer::new(text);
        assert_eq!(buf.line_ending(), LineEnding::Crlf);

        // Selection API with reversed anchor > head.
        let rocket_start = text.find('🚀').unwrap();
        let rocket_end = rocket_start + '🚀'.len_utf8();
        let rev_sel = Selection::new(rocket_end, rocket_start);
        assert_eq!(rev_sel.start(), rocket_start);
        assert_eq!(rev_sel.end(), rocket_end);
        assert!(!rev_sel.is_empty());
        assert!(rev_sel.is_reversed());
        assert_eq!(rev_sel.selected_text(&buf), "🚀");
        assert_eq!(rev_sel.collapse(), Selection::caret(rocket_start));

        // Bidirectional UTF-16 range <-> UTF-8 byte range across ASCII + 3-byte CJK + 4-byte emoji.
        let cjk_start = text.find('你').unwrap();
        let utf16_range = buf.byte_range_to_utf16_range(cjk_start..rocket_end);
        // "Hello " = 6 UTF-16; "你好 " = 3 UTF-16; "🚀" = 2 UTF-16 -> 6..11
        assert_eq!(utf16_range, 6..11);
        assert_eq!(buf.utf16_range_to_byte_range(utf16_range), cjk_start..rocket_end);

        // line_col_to_byte <-> byte_to_line_col.
        let sec_byte = text.find("Second").unwrap();
        assert_eq!(buf.byte_to_line_col(sec_byte), (1, 0));
        assert_eq!(buf.line_col_to_byte(1, 0), sec_byte);

        // Backspace at start of line 1 deletes the entire `\r\n` as a single logical newline.
        let (after_bs, delta) = buf.delete_backward(Selection::caret(sec_byte)).unwrap();
        assert!(delta.is_some());
        assert_eq!(buf.text(), "Hello 你好 🚀!Second line");
        assert_eq!(after_bs, Selection::caret(sec_byte - 2));

        // Undo restores `\r\n`, then delete_forward at `\r` also deletes `\r\n` atomically.
        buf.undo().unwrap();
        assert_eq!(buf.text(), text);
        let cr_byte = text.find("\r\n").unwrap();
        let (after_del, _) = buf.delete_forward(Selection::caret(cr_byte)).unwrap();
        assert_eq!(buf.text(), "Hello 你好 🚀!Second line");
        assert_eq!(after_del, Selection::caret(cr_byte));

        // Word boundaries.
        assert_eq!(buf.next_word_boundary(0), 5);
        assert_eq!(buf.prev_word_boundary(5), 0);
    }

    #[test]
    fn m3_inline_wrap_toggles_and_ime_preedit_lifecycle() {
        let mut buf = DocumentBuffer::new("Hello world!");
        let world_start = 6;
        let world_end = 11;

        // Bold wrap -> keeps inner text selected -> second toggle unwraps cleanly!
        let (sel, _) = buf.toggle_inline_wrap(world_start..world_end, "**").unwrap();
        assert_eq!(buf.text(), "Hello **world**!");
        assert_eq!(sel.selected_text(&buf), "world");

        // Italic inside bold wraps inner text (does not mistake `**` for `*`).
        let (sel_it, _) = buf.toggle_inline_wrap(sel.range(), "*").unwrap();
        assert_eq!(buf.text(), "Hello ***world***!");
        assert_eq!(sel_it.selected_text(&buf), "world");

        // Toggle italic off, then bold off.
        let (sel_no_it, _) = buf.toggle_inline_wrap(sel_it.range(), "*").unwrap();
        assert_eq!(buf.text(), "Hello **world**!");
        let (sel_plain, _) = buf.toggle_inline_wrap(sel_no_it.range(), "**").unwrap();
        assert_eq!(buf.text(), "Hello world!");
        assert_eq!(sel_plain.selected_text(&buf), "world");

        // Inline code empty selection inserts pair with caret in the middle.
        let (code_caret, _) = buf.toggle_inline_wrap(5..5, "`").unwrap();
        assert_eq!(buf.text(), "Hello`` world!");
        assert_eq!(code_caret, Selection::caret(6));

        // Reset clean for CJK IME preedit test.
        buf.reload_from_disk("Hi ");
        buf.set_cursor(3);
        assert!(!buf.is_dirty());

        // Step 1: start preedit "ni"
        buf.replace_and_mark_text_in_range(None, "ni", None).unwrap();
        assert_eq!(buf.text(), "Hi ni");
        assert_eq!(buf.marked_text().as_deref(), Some("ni"));
        assert_eq!(buf.marked_range_utf16(), Some(3..5));

        // Step 2: update preedit "nihao" with relative selection
        buf.replace_and_mark_text_in_range(None, "nihao", Some(2..5))
            .unwrap();
        assert_eq!(buf.text(), "Hi nihao");
        assert_eq!(buf.marked_text().as_deref(), Some("nihao"));
        assert_eq!(buf.selected_text(), "hao");

        // Step 3: commit CJK text "你好"
        buf.replace_text_in_utf16_range(None, "你好").unwrap();
        assert_eq!(buf.text(), "Hi 你好");
        assert_eq!(buf.marked_range(), None);
        assert!(buf.is_dirty());

        // Single undo reverts entire coalesced IME composition back to clean!
        buf.undo().unwrap();
        assert_eq!(buf.text(), "Hi ");
        assert!(!buf.is_dirty());

        // Cancelled preedit also returns cleanly to unmodified state.
        buf.set_cursor(3);
        buf.replace_and_mark_text_in_range(None, "zhong", None)
            .unwrap();
        buf.replace_and_mark_text_in_range(None, "", None).unwrap();
        assert_eq!(buf.text(), "Hi ");
        assert_eq!(buf.marked_range(), None);
        assert!(!buf.is_dirty());
    }

    #[test]
    fn m3_untouched_line_and_crlf_fidelity_with_mark_saved() {
        let original = "# Keep   Spacing  \r\n\r\nEdit me\r\n\r\n{% custom_tag unrecognized %}\r\n";
        let mut buf = DocumentBuffer::new(original);
        assert_eq!(buf.line_ending(), LineEnding::Crlf);

        let edit_pos = original.find("Edit me").unwrap();
        buf.replace_byte_range(edit_pos..(edit_pos + 7), "Line A\nLine B")
            .unwrap();
        assert!(buf.is_dirty());

        let expected =
            "# Keep   Spacing  \r\n\r\nLine A\r\nLine B\r\n\r\n{% custom_tag unrecognized %}\r\n";
        assert_eq!(buf.to_serialized_string(), expected);

        buf.mark_saved();
        assert!(!buf.is_dirty());
        buf.undo().unwrap();
        assert!(buf.is_dirty());
        assert_eq!(buf.to_serialized_string(), original);
        buf.redo().unwrap();
        assert!(!buf.is_dirty());
        assert_eq!(buf.to_serialized_string(), expected);
    }

    #[test]
    fn m3_split_scroll_sync_live_preview_transitions_and_syntax_tree_state() {
        let md = "# Title\n\nFirst para line 1\nFirst para line 2\n\n```rust\nlet x = 1;\n```\n";
        let mut buf = DocumentBuffer::new(md);
        let doc = MarkdownDocument::parse_buffer(&buf);

        assert_eq!(doc.block_count(), 3);
        assert_eq!(doc.line_for_block_index(0), 0);
        assert_eq!(doc.line_for_block_index(1), 2);
        assert_eq!(doc.line_for_block_index(2), 5);

        assert_eq!(doc.block_line_range(0), Some(0..1));
        assert_eq!(doc.block_line_range(1), Some(2..4));
        assert_eq!(doc.block_line_range(2), Some(5..8));

        // Bidirectional line -> block -> line mapping.
        assert_eq!(doc.block_index_for_line(0), Some(0));
        assert_eq!(doc.block_index_for_line(3), Some(1));
        assert_eq!(doc.block_index_for_line(6), Some(2));
        assert_eq!(
            doc.block_index_for_byte_offset(md.find("let x").unwrap()),
            Some(2)
        );

        // LivePreview block activation & Up/Down stepping across block boundaries.
        let (lp0, caret0) = LivePreviewState::activate_block(&doc, &buf, 0).unwrap();
        assert_eq!(lp0.active_block_index, Some(0));
        assert_eq!(caret0, 0);
        assert!(lp0.is_on_first_line_of_active_block());
        assert!(lp0.is_on_last_line_of_active_block());
        assert!(lp0.step_to_prev_block(&doc, &buf).is_none());

        let (lp1, caret1) = lp0.step_to_next_block(&doc, &buf).unwrap();
        assert_eq!(lp1.active_block_index, Some(1));
        assert_eq!(caret1, md.find("First para").unwrap());
        assert!(lp1.is_on_first_line_of_active_block());
        assert!(!lp1.is_on_last_line_of_active_block());

        let lp1_end = LivePreviewState::compute(&doc, &buf, md.find("line 2").unwrap());
        assert!(lp1_end.is_on_last_line_of_active_block());
        let (lp2, _) = lp1_end.step_to_next_block(&doc, &buf).unwrap();
        assert_eq!(lp2.active_block_index, Some(2));

        let (back_to_1, back_caret) = lp2.step_to_prev_block(&doc, &buf).unwrap();
        assert_eq!(back_to_1.active_block_index, Some(1));
        assert_eq!(back_to_1.active_line, 3);
        assert_eq!(back_caret, buf.line_end_byte(3));

        // SyntaxTreeState incremental edit + undo reparse + overlapping nodes + Markdown line highlights.
        let mut syntax = SyntaxTreeState::new();
        assert!(syntax.sync_with_buffer(&buf, None));
        let delta = buf.insert_text(0, "#").unwrap();
        assert!(syntax.sync_with_buffer(&buf, Some(&delta)));
        let undo_deltas = buf.undo().unwrap();
        assert!(syntax.apply_deltas_and_reparse(&buf.text(), &undo_deltas));
        let nodes = syntax.nodes_overlapping_range(0..7);
        assert!(!nodes.is_empty());

        let hl_lines = syntax.highlight_lines(&buf, 0..3, HighlightTheme::Dark);
        assert_eq!(hl_lines.len(), 3);
        assert!(!hl_lines[0].is_empty());
        assert_eq!(
            hl_lines[0].iter().map(|s| s.text.as_str()).collect::<String>(),
            "# Title"
        );
        assert!(hl_lines[0][0].style.bold, "heading line should be highlighted bold");
    }

    #[test]
    fn m3_ime_commit_after_save_marks_dirty_and_live_preview_includes_blank_line_after_enter() {
        // 1. IME commit after saving mid-preedit must mark buffer dirty (#57).
        let mut buf = DocumentBuffer::new("Hello ");
        buf.set_cursor(6);
        buf.replace_and_mark_text_in_range(None, "ni", None).unwrap();
        assert!(buf.is_dirty());
        buf.mark_saved();
        assert!(!buf.is_dirty());

        // Committing different final CJK text coalesces on the top undo entry, so dirty MUST be true!
        buf.replace_text_in_utf16_range(None, "你好").unwrap();
        assert_eq!(buf.text(), "Hello 你好");
        assert!(
            buf.is_dirty(),
            "committing different IME text after saving mid-preedit must mark dirty"
        );

        // 2. Pressing Enter at the end of a block in LivePreview keeps the new blank line in active_block_line_range (#57).
        let mut lp_buf = DocumentBuffer::new("# Heading\n\nSecond block\n");
        let heading_end = "# Heading".len();
        lp_buf.insert_text(heading_end, "\n").unwrap();
        let caret_on_blank_line = lp_buf.selection().head;
        let doc = MarkdownDocument::parse_buffer(&lp_buf);
        let lp = LivePreviewState::compute(&doc, &lp_buf, caret_on_blank_line);

        assert_eq!(lp.active_line, 1);
        let line_range = lp
            .active_block_line_range
            .clone()
            .expect("active_block_line_range must be Some");
        assert!(
            line_range.contains(&lp.active_line),
            "active_block_line_range {line_range:?} must include cursor blank line {}",
            lp.active_line
        );
        assert!(lp.is_byte_in_active_block(caret_on_blank_line));
        assert!(lp.is_on_last_line_of_active_block());
    }
}
