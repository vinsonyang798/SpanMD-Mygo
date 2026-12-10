use std::collections::{HashMap, HashSet};
use std::ops::Range;

use gpui_kit::{
    AnyElement, FontStyle, FontWeight, HighlightStyle, ImageSource, InteractiveElement,
    IntoElement, ObjectFit, ParentElement, ScrollHandle, SharedString, StatefulInteractiveElement,
    StrikethroughStyle, Styled, StyledImage, StyledText, UnderlineStyle, div, img, px, rgb,
};
use spanmd_core::{
    Block, CodeBlockData, DocumentBuffer, EditorMode, HighlightTheme, InlineSpan, ListItem,
    LivePreviewState, MarkdownDocument, TableAlignment,
};

use crate::svg_raster::RasterizedGraphic;
use crate::theme::{ThemePalette, ThemeTypography};

/// Render state of an asynchronously compiled/decoded graphic (math, Mermaid, or local/data image).
#[derive(Clone)]
pub enum GraphicState {
    Pending,
    Ready(RasterizedGraphic),
    Failed(String),
}

/// Shared rendering context passed through Markdown block & inline renderers (eliminates Data Clumps).
pub struct RenderCtx<'a> {
    pub typography: &'a ThemeTypography,
    pub palette: &'a ThemePalette,
    pub assets: &'a HashMap<AssetJob, GraphicState>,
    pub search_query: Option<&'a str>,
}

/// Typed key describing an asynchronous graphic asset required by a parsed [`MarkdownDocument`].
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub enum AssetJob {
    InlineMath(String),
    BlockMath(String),
    Mermaid(String),
    LocalImage(String),
}

/// Collect all math, Mermaid, and image jobs present anywhere in a document (including footnotes).
pub fn collect_asset_jobs(doc: &MarkdownDocument) -> Vec<AssetJob> {
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    collect_blocks_jobs(&doc.blocks, &mut out, &mut seen);
    out
}

fn collect_blocks_jobs(blocks: &[Block], out: &mut Vec<AssetJob>, seen: &mut HashSet<AssetJob>) {
    for block in blocks {
        match block {
            Block::Heading { inlines, .. } | Block::Paragraph { inlines, .. } => {
                collect_inline_jobs(inlines, out, seen);
            }
            Block::List { items, .. } => {
                for item in items {
                    collect_blocks_jobs(&item.blocks, out, seen);
                }
            }
            Block::Table { headers, rows, .. } => {
                for h in headers {
                    collect_inline_jobs(h, out, seen);
                }
                for row in rows {
                    for cell in row {
                        collect_inline_jobs(cell, out, seen);
                    }
                }
            }
            Block::BlockQuote { blocks, .. }
            | Block::FootnoteDefinition { blocks, .. } => {
                collect_blocks_jobs(blocks, out, seen);
            }
            Block::DisplayMath { latex, .. } => {
                let job = AssetJob::BlockMath(latex.clone());
                if seen.insert(job.clone()) {
                    out.push(job);
                }
            }
            Block::Mermaid { source, .. } => {
                let job = AssetJob::Mermaid(source.clone());
                if seen.insert(job.clone()) {
                    out.push(job);
                }
            }
            Block::CodeBlock(_) | Block::ThematicBreak { .. } | Block::HtmlBlock { .. } => {}
        }
    }
}

fn collect_inline_jobs(
    inlines: &[InlineSpan],
    out: &mut Vec<AssetJob>,
    seen: &mut HashSet<AssetJob>,
) {
    for span in inlines {
        match span {
            InlineSpan::Strong { children, .. }
            | InlineSpan::Emphasis { children, .. }
            | InlineSpan::Strikethrough { children, .. }
            | InlineSpan::Link { children, .. } => collect_inline_jobs(children, out, seen),
            InlineSpan::InlineMath { latex, .. } => {
                let job = AssetJob::InlineMath(latex.clone());
                if seen.insert(job.clone()) {
                    out.push(job);
                }
            }
            InlineSpan::Image { dest_url, .. } => {
                let job = AssetJob::LocalImage(dest_url.clone());
                if seen.insert(job.clone()) {
                    out.push(job);
                }
            }
            InlineSpan::Text { .. }
            | InlineSpan::Code { .. }
            | InlineSpan::SoftBreak { .. }
            | InlineSpan::HardBreak { .. }
            | InlineSpan::Html { .. } => {}
        }
    }
}

/// Persistent scroll handles for a document pane (eliminates per-frame `ScrollHandle::new()`).
pub struct PaneScrollHandles<'a> {
    pub source: &'a ScrollHandle,
    pub preview: &'a ScrollHandle,
}

/// Render a document canvas according to the active [`EditorMode`] using persistent `ScrollHandle`s.
pub fn render_editor_surface(
    id_prefix: &str,
    doc: &MarkdownDocument,
    buffer: &DocumentBuffer,
    mode: EditorMode,
    cursor_byte: usize,
    ctx: &RenderCtx<'_>,
    scrolls: PaneScrollHandles<'_>,
) -> AnyElement {
    match mode {
        EditorMode::Read => {
            render_rendered_document(id_prefix, doc, buffer, None, ctx, scrolls.preview)
        }
        EditorMode::LivePreview => {
            let live = LivePreviewState::compute(doc, buffer, cursor_byte);
            render_rendered_document(id_prefix, doc, buffer, Some(&live), ctx, scrolls.preview)
        }
        EditorMode::Source => render_source_view(id_prefix, buffer, ctx, scrolls.source),
        EditorMode::Split => div()
            .flex()
            .flex_row()
            .size_full()
            .overflow_hidden()
            .child(
                div()
                    .w_1_2()
                    .h_full()
                    .border_r_1()
                    .border_color(ctx.palette.border)
                    .overflow_hidden()
                    .child(render_source_view(
                        &format!("{id_prefix}-src"),
                        buffer,
                        ctx,
                        scrolls.source,
                    )),
            )
            .child(
                div()
                    .w_1_2()
                    .h_full()
                    .overflow_hidden()
                    .child(render_rendered_document(
                        &format!("{id_prefix}-preview"),
                        doc,
                        buffer,
                        None,
                        ctx,
                        scrolls.preview,
                    )),
            )
            .into_any_element(),
    }
}

/// Render raw Markdown source lines with line numbers using `ThemeTypography::mono_font`.
fn render_source_view(
    id_prefix: &str,
    buffer: &DocumentBuffer,
    ctx: &RenderCtx<'_>,
    scroll_handle: &ScrollHandle,
) -> AnyElement {
    let text = buffer.text();
    let lines: Vec<&str> = if text.is_empty() {
        vec![""]
    } else {
        text.split('\n').collect()
    };

    let mut container = div()
        .id(SharedString::from(format!("{id_prefix}-source-scroll")))
        .size_full()
        .overflow_y_scroll()
        .track_scroll(scroll_handle)
        .bg(ctx.palette.code_bg)
        .px(px(20.0))
        .py(px(16.0))
        .font_family(ctx.typography.mono_font.clone())
        .text_size(px(ctx.typography.code_font_size));

    for (idx, line) in lines.iter().enumerate() {
        let clean = line.strip_suffix('\r').unwrap_or(line);
        let line_content: AnyElement = if clean.is_empty() {
            div().child(" ").into_any_element()
        } else if let Some(query) = ctx.search_query {
            let match_ranges = find_case_insensitive_ranges(clean, query);
            if match_ranges.is_empty() {
                div().child(clean.to_string()).into_any_element()
            } else {
                let hl: Vec<(Range<usize>, HighlightStyle)> = match_ranges
                    .into_iter()
                    .map(|r| (r, search_highlight_style(ctx.palette)))
                    .collect();
                StyledText::new(clean.to_string())
                    .with_highlights(hl)
                    .into_any_element()
            }
        } else {
            div().child(clean.to_string()).into_any_element()
        };

        container = container.child(
            div()
                .flex()
                .flex_row()
                .gap(px(14.0))
                .py(px(1.5))
                .child(
                    div()
                        .w(px(38.0))
                        .flex_shrink_0()
                        .text_right()
                        .text_color(ctx.palette.text_muted)
                        .child(format!("{}", idx + 1)),
                )
                .child(
                    div()
                        .flex_1()
                        .text_color(ctx.palette.text_primary)
                        .child(line_content),
                ),
        );
    }

    container.into_any_element()
}

/// Render a parsed GFM + Math + Mermaid document with optional LivePreview active-block expansion.
fn render_rendered_document(
    id_prefix: &str,
    doc: &MarkdownDocument,
    buffer: &DocumentBuffer,
    live_preview: Option<&LivePreviewState>,
    ctx: &RenderCtx<'_>,
    scroll_handle: &ScrollHandle,
) -> AnyElement {
    let mut scroll_col = div()
        .id(SharedString::from(format!("{id_prefix}-doc-scroll")))
        .size_full()
        .overflow_y_scroll()
        .track_scroll(scroll_handle)
        .bg(ctx.palette.app_bg)
        .font_family(ctx.typography.prose_font.clone())
        .text_size(px(ctx.typography.base_font_size))
        .text_color(ctx.palette.text_primary)
        .px(px(36.0))
        .py(px(28.0))
        .flex()
        .flex_col()
        .gap(px(14.0));

    if doc.blocks.is_empty() {
        scroll_col = scroll_col.child(
            div()
                .text_color(ctx.palette.text_muted)
                .italic()
                .child("Empty Markdown document."),
        );
    } else {
        for (block_idx, block) in doc.blocks.iter().enumerate() {
            if let Some(live) = live_preview
                && live.is_block_expanded(block_idx)
            {
                let raw = buffer
                    .slice_bytes(block.byte_span())
                    .trim_end_matches(['\r', '\n'])
                    .to_string();
                scroll_col = scroll_col.child(
                    div()
                        .w_full()
                        .max_w(px(880.0))
                        .rounded(px(6.0))
                        .bg(ctx.palette.active_block_bg)
                        .border_1()
                        .border_color(ctx.palette.active_block_border)
                        .px(px(14.0))
                        .py(px(10.0))
                        .flex()
                        .flex_col()
                        .gap(px(4.0))
                        .child(
                            div()
                                .text_size(px(11.0))
                                .font_family(ctx.typography.ui_font.clone())
                                .text_color(ctx.palette.accent)
                                .child(format!(
                                    "LivePreview • Active {} block (raw source)",
                                    block.kind_name()
                                )),
                        )
                        .child(
                            div()
                                .font_family(ctx.typography.mono_font.clone())
                                .text_size(px(ctx.typography.code_font_size))
                                .text_color(ctx.palette.text_primary)
                                .child(raw),
                        ),
                );
                continue;
            }

            scroll_col = scroll_col.child(
                div()
                    .w_full()
                    .max_w(px(880.0))
                    .child(render_block(block, ctx)),
            );
        }
    }

    scroll_col.into_any_element()
}

/// Render a single parsed top-level Markdown block using [`RenderCtx`].
pub fn render_block(block: &Block, ctx: &RenderCtx<'_>) -> AnyElement {
    match block {
        Block::Heading {
            level, inlines, ..
        } => {
            let (font_px, pt, pb, show_rule) = match level {
                1 => (28.0, 8.0, 8.0, true),
                2 => (22.0, 10.0, 6.0, true),
                3 => (18.5, 8.0, 2.0, false),
                4 => (16.5, 6.0, 2.0, false),
                5 => (15.0, 4.0, 2.0, false),
                _ => (14.0, 4.0, 2.0, false),
            };
            let mut h = div()
                .pt(px(pt))
                .pb(px(pb))
                .text_size(px(font_px))
                .font_weight(FontWeight::BOLD)
                .text_color(ctx.palette.heading)
                .child(render_inlines(inlines, ctx));
            if show_rule {
                h = h.border_b_1().border_color(ctx.palette.border_subtle);
            }
            h.into_any_element()
        }
        Block::Paragraph { inlines, .. } => div()
            .line_height(px(ctx.typography.base_font_size * 1.65))
            .child(render_inlines(inlines, ctx))
            .into_any_element(),
        Block::List {
            ordered,
            start_number,
            items,
            ..
        } => render_list(*ordered, *start_number, items, ctx),
        Block::Table {
            headers,
            alignments,
            rows,
            ..
        } => render_table(headers, alignments, rows, ctx),
        Block::BlockQuote { blocks, .. } => {
            let mut q = div()
                .w_full()
                .bg(ctx.palette.quote_bg)
                .border_l_4()
                .border_color(ctx.palette.quote_border)
                .rounded_r(px(6.0))
                .px(px(16.0))
                .py(px(10.0))
                .flex()
                .flex_col()
                .gap(px(8.0))
                .text_color(ctx.palette.text_secondary);
            for inner in blocks {
                q = q.child(render_block(inner, ctx));
            }
            q.into_any_element()
        }
        Block::FootnoteDefinition { label, blocks, .. } => {
            let mut content = div().flex_1().flex().flex_col().gap(px(6.0));
            for inner in blocks {
                content = content.child(render_block(inner, ctx));
            }
            div()
                .w_full()
                .pt(px(8.0))
                .border_t_1()
                .border_color(ctx.palette.border_subtle)
                .flex()
                .flex_row()
                .items_start()
                .gap(px(10.0))
                .text_size(px(ctx.typography.base_font_size - 1.5))
                .text_color(ctx.palette.text_secondary)
                .child(
                    div()
                        .px(px(6.0))
                        .py(px(1.0))
                        .rounded(px(4.0))
                        .bg(ctx.palette.elevated_bg)
                        .font_family(ctx.typography.mono_font.clone())
                        .text_size(px(11.5))
                        .text_color(ctx.palette.accent)
                        .child(format!("[^{label}]")),
                )
                .child(content)
                .into_any_element()
        }
        Block::CodeBlock(code) => render_code_block(code, ctx),
        Block::DisplayMath { latex, .. } => render_display_math(latex, ctx),
        Block::Mermaid { source, .. } => render_mermaid_block(source, ctx),
        Block::ThematicBreak { .. } => div()
            .w_full()
            .h(px(1.0))
            .my(px(6.0))
            .bg(ctx.palette.border)
            .into_any_element(),
        Block::HtmlBlock { html, .. } => div()
            .w_full()
            .rounded(px(6.0))
            .bg(ctx.palette.code_bg)
            .border_1()
            .border_color(ctx.palette.border_subtle)
            .px(px(12.0))
            .py(px(8.0))
            .font_family(ctx.typography.mono_font.clone())
            .text_size(px(ctx.typography.code_font_size))
            .text_color(ctx.palette.text_secondary)
            .child(html.trim().to_string())
            .into_any_element(),
    }
}

fn render_list(
    ordered: bool,
    start_number: Option<u64>,
    items: &[ListItem],
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let mut list = div().flex().flex_col().gap(px(6.0)).pl(px(4.0));
    let start = start_number.unwrap_or(1);

    for (idx, item) in items.iter().enumerate() {
        let marker = if let Some(checked) = item.checked {
            div()
                .w(px(18.0))
                .h(px(18.0))
                .mt(px(3.0))
                .flex_shrink_0()
                .rounded(px(4.0))
                .border_1()
                .border_color(if checked {
                    ctx.palette.success
                } else {
                    ctx.palette.border
                })
                .bg(if checked {
                    ctx.palette.accent_soft
                } else {
                    ctx.palette.code_bg
                })
                .flex()
                .items_center()
                .justify_center()
                .text_size(px(11.0))
                .font_weight(FontWeight::BOLD)
                .text_color(if checked {
                    ctx.palette.success
                } else {
                    ctx.palette.text_muted
                })
                .child(if checked { "✓" } else { "" })
                .into_any_element()
        } else if ordered {
            div()
                .min_w(px(24.0))
                .flex_shrink_0()
                .text_right()
                .text_color(ctx.palette.text_muted)
                .font_family(ctx.typography.mono_font.clone())
                .text_size(px(ctx.typography.ui_font_size))
                .pt(px(2.0))
                .child(format!("{}.", start + idx as u64))
                .into_any_element()
        } else {
            div()
                .w(px(18.0))
                .flex_shrink_0()
                .text_center()
                .text_color(ctx.palette.accent)
                .child("•")
                .into_any_element()
        };

        let mut content = div().flex_1().flex().flex_col().gap(px(6.0));
        for child_block in &item.blocks {
            content = content.child(render_block(child_block, ctx));
        }

        list = list.child(
            div()
                .flex()
                .flex_row()
                .items_start()
                .gap(px(10.0))
                .child(marker)
                .child(content),
        );
    }

    list.into_any_element()
}

fn render_table(
    headers: &[Vec<InlineSpan>],
    alignments: &[TableAlignment],
    rows: &[Vec<Vec<InlineSpan>>],
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let col_count = headers
        .len()
        .max(rows.iter().map(Vec::len).max().unwrap_or(0))
        .max(1);

    let mut table = div()
        .w_full()
        .rounded(px(8.0))
        .border_1()
        .border_color(ctx.palette.border)
        .overflow_hidden()
        .flex()
        .flex_col();

    if !headers.is_empty() {
        let mut header_row = div()
            .flex()
            .flex_row()
            .w_full()
            .bg(ctx.palette.table_header_bg)
            .border_b_1()
            .border_color(ctx.palette.border);
        for col in 0..col_count {
            let align = alignments.get(col).copied().unwrap_or(TableAlignment::None);
            let mut cell = div()
                .flex_1()
                .min_w(px(0.0))
                .px(px(12.0))
                .py(px(8.0))
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(ctx.palette.heading);
            if col > 0 {
                cell = cell.border_l_1().border_color(ctx.palette.border_subtle);
            }
            cell = apply_table_alignment(cell, align);
            if let Some(spans) = headers.get(col) {
                cell = cell.child(render_table_cell_inlines(spans, align, ctx));
            }
            header_row = header_row.child(cell);
        }
        table = table.child(header_row);
    }

    for (row_idx, row) in rows.iter().enumerate() {
        let mut r = div().flex().flex_row().w_full();
        if row_idx % 2 == 1 {
            r = r.bg(ctx.palette.table_stripe_bg);
        }
        if row_idx + 1 < rows.len() {
            r = r.border_b_1().border_color(ctx.palette.border_subtle);
        }
        for col in 0..col_count {
            let align = alignments.get(col).copied().unwrap_or(TableAlignment::None);
            let mut cell = div()
                .flex_1()
                .min_w(px(0.0))
                .px(px(12.0))
                .py(px(7.0))
                .text_color(ctx.palette.text_primary);
            if col > 0 {
                cell = cell.border_l_1().border_color(ctx.palette.border_subtle);
            }
            cell = apply_table_alignment(cell, align);
            if let Some(spans) = row.get(col) {
                cell = cell.child(render_table_cell_inlines(spans, align, ctx));
            }
            r = r.child(cell);
        }
        table = table.child(r);
    }

    table.into_any_element()
}

fn apply_table_alignment(cell: gpui_kit::Div, align: TableAlignment) -> gpui_kit::Div {
    let cell = cell.flex().flex_col().justify_center();
    match align {
        TableAlignment::Center => cell.items_center().text_center(),
        TableAlignment::Right => cell.items_end().text_right(),
        TableAlignment::Left | TableAlignment::None => cell.items_start().text_left(),
    }
}

/// Render table cell inlines using discrete inline-code pill containers so centered/right-aligned
/// cells never suffer from text-background highlight offset drift, while plain text wraps cleanly
/// to the column's width.
fn render_table_cell_inlines(
    inlines: &[InlineSpan],
    align: TableAlignment,
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let has_code = inlines.iter().any(|s| matches!(s, InlineSpan::Code { .. }));
    if !has_code {
        return div()
            .w_full()
            .min_w(px(0.0))
            .child(render_inlines(inlines, ctx))
            .into_any_element();
    }

    let mut row = div()
        .w_full()
        .min_w(px(0.0))
        .flex()
        .flex_row()
        .flex_wrap()
        .items_center()
        .gap(px(4.0));
    row = match align {
        TableAlignment::Center => row.justify_center(),
        TableAlignment::Right => row.justify_end(),
        TableAlignment::Left | TableAlignment::None => row.justify_start(),
    };
    let mut text_buf: Vec<InlineSpan> = Vec::new();

    for span in inlines {
        match span {
            InlineSpan::Code { code, .. } => {
                if !text_buf.is_empty() {
                    row = row.child(render_inlines(&text_buf, ctx));
                    text_buf.clear();
                }
                row = row.child(
                    div()
                        .px(px(6.0))
                        .py(px(1.5))
                        .rounded(px(4.0))
                        .bg(ctx.palette.inline_code_bg)
                        .font_family(ctx.typography.mono_font.clone())
                        .text_size(px(ctx.typography.code_font_size - 1.0))
                        .text_color(ctx.palette.inline_code_fg)
                        .child(code.clone()),
                );
            }
            other => text_buf.push(other.clone()),
        }
    }

    if !text_buf.is_empty() {
        row = row.child(render_inlines(&text_buf, ctx));
    }

    row.into_any_element()
}

fn render_code_block(code: &CodeBlockData, ctx: &RenderCtx<'_>) -> AnyElement {
    let lang_label = code
        .language
        .as_deref()
        .filter(|s| !s.is_empty())
        .unwrap_or("text");

    let highlighted_lines = code.highlight_lines(HighlightTheme::Dark);

    let mut body = div()
        .w_full()
        .px(px(14.0))
        .py(px(12.0))
        .flex()
        .flex_col()
        .gap(px(2.0))
        .font_family(ctx.typography.mono_font.clone())
        .text_size(px(ctx.typography.code_font_size));

    if highlighted_lines.is_empty() {
        body = body.child(div().text_color(ctx.palette.text_muted).child(" "));
    } else {
        for (line_idx, spans) in highlighted_lines.iter().enumerate() {
            let mut line_text = String::new();
            let mut highlights: Vec<(Range<usize>, HighlightStyle)> = Vec::new();

            for span in spans {
                let clean = span.text.trim_end_matches(['\r', '\n']);
                if clean.is_empty() {
                    continue;
                }
                let start = line_text.len();
                line_text.push_str(clean);
                let end = line_text.len();
                let mut style = HighlightStyle {
                    color: Some(rgb(span.style.fg.to_rgb_u32()).into()),
                    ..HighlightStyle::default()
                };
                if span.style.bold {
                    style.font_weight = Some(FontWeight::BOLD);
                }
                if span.style.italic {
                    style.font_style = Some(FontStyle::Italic);
                }
                if span.style.underline {
                    style.underline = Some(UnderlineStyle {
                        thickness: px(1.0),
                        color: style.color,
                        wavy: false,
                    });
                }
                highlights.push((start..end, style));
            }

            let rendered_line = if line_text.is_empty() {
                div().child(" ").into_any_element()
            } else {
                StyledText::new(line_text)
                    .with_highlights(highlights)
                    .into_any_element()
            };

            body = body.child(
                div()
                    .flex()
                    .flex_row()
                    .gap(px(12.0))
                    .child(
                        div()
                            .w(px(28.0))
                            .flex_shrink_0()
                            .text_right()
                            .text_color(ctx.palette.text_muted)
                            .child(format!("{}", line_idx + 1)),
                    )
                    .child(div().flex_1().child(rendered_line)),
            );
        }
    }

    div()
        .w_full()
        .rounded(px(8.0))
        .bg(ctx.palette.code_bg)
        .border_1()
        .border_color(ctx.palette.border)
        .overflow_hidden()
        .flex()
        .flex_col()
        .child(
            div()
                .w_full()
                .px(px(14.0))
                .py(px(6.0))
                .bg(ctx.palette.table_header_bg)
                .border_b_1()
                .border_color(ctx.palette.border_subtle)
                .flex()
                .flex_row()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .font_family(ctx.typography.mono_font.clone())
                        .text_size(px(11.5))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(ctx.palette.text_secondary)
                        .child(lang_label.to_string()),
                ),
        )
        .child(body)
        .into_any_element()
}

fn render_display_math(latex: &str, ctx: &RenderCtx<'_>) -> AnyElement {
    let key = AssetJob::BlockMath(latex.to_string());
    match ctx.assets.get(&key) {
        Some(GraphicState::Ready(graphic)) => div()
            .w_full()
            .rounded(px(8.0))
            .bg(ctx.palette.panel_bg)
            .border_1()
            .border_color(ctx.palette.border_subtle)
            .px(px(18.0))
            .py(px(14.0))
            .flex()
            .items_center()
            .justify_center()
            .child(
                img(ImageSource::Render(graphic.image.clone()))
                    .w(px(graphic.logical_width))
                    .h(px(graphic.logical_height))
                    .object_fit(ObjectFit::Contain),
            )
            .into_any_element(),
        Some(GraphicState::Failed(err)) => {
            render_fallback_box("Math Render Fallback", err, latex, ctx)
        }
        _ => div()
            .w_full()
            .rounded(px(8.0))
            .bg(ctx.palette.panel_bg)
            .border_1()
            .border_color(ctx.palette.border_subtle)
            .px(px(16.0))
            .py(px(12.0))
            .font_family(ctx.typography.mono_font.clone())
            .text_size(px(ctx.typography.code_font_size))
            .text_color(ctx.palette.text_muted)
            .child(format!("Rendering math: {}", latex.trim()))
            .into_any_element(),
    }
}

fn render_mermaid_block(source: &str, ctx: &RenderCtx<'_>) -> AnyElement {
    let key = AssetJob::Mermaid(source.to_string());
    match ctx.assets.get(&key) {
        Some(GraphicState::Ready(graphic)) => div()
            .w_full()
            .rounded(px(8.0))
            .bg(ctx.palette.panel_bg)
            .border_1()
            .border_color(ctx.palette.border)
            .overflow_hidden()
            .flex()
            .flex_col()
            .child(
                div()
                    .px(px(12.0))
                    .py(px(5.0))
                    .bg(ctx.palette.table_header_bg)
                    .border_b_1()
                    .border_color(ctx.palette.border_subtle)
                    .font_family(ctx.typography.mono_font.clone())
                    .text_size(px(11.0))
                    .text_color(ctx.palette.text_secondary)
                    .child("mermaid"),
            )
            .child(
                div()
                    .w_full()
                    .p(px(16.0))
                    .flex()
                    .items_center()
                    .justify_center()
                    .child(
                        img(ImageSource::Render(graphic.image.clone()))
                            .w(px(graphic.logical_width))
                            .h(px(graphic.logical_height))
                            .object_fit(ObjectFit::Contain),
                    ),
            )
            .into_any_element(),
        Some(GraphicState::Failed(err)) => {
            render_fallback_box("Mermaid Diagram Fallback", err, source, ctx)
        }
        _ => div()
            .w_full()
            .rounded(px(8.0))
            .bg(ctx.palette.panel_bg)
            .border_1()
            .border_color(ctx.palette.border_subtle)
            .px(px(16.0))
            .py(px(12.0))
            .font_family(ctx.typography.mono_font.clone())
            .text_size(px(ctx.typography.code_font_size))
            .text_color(ctx.palette.text_muted)
            .child("Rendering Mermaid diagram...")
            .into_any_element(),
    }
}

fn render_fallback_box(title: &str, error: &str, raw: &str, ctx: &RenderCtx<'_>) -> AnyElement {
    div()
        .w_full()
        .rounded(px(8.0))
        .bg(ctx.palette.error_bg)
        .border_1()
        .border_color(ctx.palette.error)
        .px(px(14.0))
        .py(px(10.0))
        .flex()
        .flex_col()
        .gap(px(6.0))
        .child(
            div()
                .font_family(ctx.typography.ui_font.clone())
                .text_size(px(12.0))
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(ctx.palette.error)
                .child(format!("{title}: {error}")),
        )
        .child(
            div()
                .font_family(ctx.typography.mono_font.clone())
                .text_size(px(ctx.typography.code_font_size))
                .text_color(ctx.palette.text_secondary)
                .child(raw.trim().to_string()),
        )
        .into_any_element()
}

/// Render inline spans: uses rich `StyledText` runs for pure-text segments, and recursively
/// interleaves inline math graphics or local/data images even when nested inside
/// `Link` / `Strong` / `Emphasis` / `Strikethrough`.
fn render_inlines(inlines: &[InlineSpan], ctx: &RenderCtx<'_>) -> AnyElement {
    if !contains_embedded_graphic(inlines) {
        return render_styled_text_segment(inlines, &ActiveInlineStyle::default(), ctx);
    }

    let mut elements = Vec::new();
    let mut text_buf: Vec<(InlineSpan, ActiveInlineStyle)> = Vec::new();
    collect_mixed_inline_elements(
        inlines,
        &ActiveInlineStyle::default(),
        ctx,
        &mut text_buf,
        &mut elements,
    );
    flush_styled_text_buf(&mut text_buf, ctx, &mut elements);

    let mut row = div()
        .flex()
        .flex_row()
        .flex_wrap()
        .items_center()
        .gap(px(4.0));
    for el in elements {
        row = row.child(el);
    }
    row.into_any_element()
}

fn collect_mixed_inline_elements(
    inlines: &[InlineSpan],
    active: &ActiveInlineStyle,
    ctx: &RenderCtx<'_>,
    text_buf: &mut Vec<(InlineSpan, ActiveInlineStyle)>,
    elements: &mut Vec<AnyElement>,
) {
    for span in inlines {
        match span {
            InlineSpan::InlineMath { latex, .. } => {
                flush_styled_text_buf(text_buf, ctx, elements);
                elements.push(render_inline_math(latex, active, ctx));
            }
            InlineSpan::Image { dest_url, alt, .. } => {
                flush_styled_text_buf(text_buf, ctx, elements);
                elements.push(render_inline_image(dest_url, alt, active, ctx));
            }
            InlineSpan::Strong { children, .. } if contains_embedded_graphic(children) => {
                let mut next = active.clone();
                next.bold = true;
                collect_mixed_inline_elements(children, &next, ctx, text_buf, elements);
            }
            InlineSpan::Emphasis { children, .. } if contains_embedded_graphic(children) => {
                let mut next = active.clone();
                next.italic = true;
                collect_mixed_inline_elements(children, &next, ctx, text_buf, elements);
            }
            InlineSpan::Strikethrough { children, .. } if contains_embedded_graphic(children) => {
                let mut next = active.clone();
                next.strikethrough = true;
                collect_mixed_inline_elements(children, &next, ctx, text_buf, elements);
            }
            InlineSpan::Link { children, .. } if contains_embedded_graphic(children) => {
                let mut next = active.clone();
                next.link = true;
                collect_mixed_inline_elements(children, &next, ctx, text_buf, elements);
            }
            other => text_buf.push((other.clone(), active.clone())),
        }
    }
}

fn flush_styled_text_buf(
    text_buf: &mut Vec<(InlineSpan, ActiveInlineStyle)>,
    ctx: &RenderCtx<'_>,
    elements: &mut Vec<AnyElement>,
) {
    if text_buf.is_empty() {
        return;
    }
    let mut text = String::new();
    let mut highlights: Vec<(Range<usize>, HighlightStyle)> = Vec::new();
    for (span, active) in text_buf.drain(..) {
        flatten_inlines(&[span], &active, ctx, &mut text, &mut highlights);
    }
    if !text.is_empty() {
        if highlights.is_empty() {
            elements.push(div().child(text).into_any_element());
        } else {
            elements.push(
                StyledText::new(text)
                    .with_highlights(highlights)
                    .into_any_element(),
            );
        }
    }
}

fn contains_embedded_graphic(inlines: &[InlineSpan]) -> bool {
    inlines.iter().any(|s| match s {
        InlineSpan::InlineMath { .. } | InlineSpan::Image { .. } => true,
        InlineSpan::Strong { children, .. }
        | InlineSpan::Emphasis { children, .. }
        | InlineSpan::Strikethrough { children, .. }
        | InlineSpan::Link { children, .. } => contains_embedded_graphic(children),
        _ => false,
    })
}

fn render_inline_math(
    latex: &str,
    active: &ActiveInlineStyle,
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let key = AssetJob::InlineMath(latex.to_string());
    let mut wrapper = div().flex().items_center().px(px(3.0));
    if active.link {
        wrapper = wrapper.border_b_1().border_color(ctx.palette.link);
    }
    match ctx.assets.get(&key) {
        Some(GraphicState::Ready(graphic)) => wrapper
            .child(
                img(ImageSource::Render(graphic.image.clone()))
                    .w(px(graphic.logical_width))
                    .h(px(graphic.logical_height))
                    .object_fit(ObjectFit::Contain),
            )
            .into_any_element(),
        _ => div()
            .px(px(5.0))
            .py(px(1.0))
            .rounded(px(4.0))
            .bg(ctx.palette.inline_code_bg)
            .font_family(ctx.typography.mono_font.clone())
            .text_size(px(ctx.typography.code_font_size))
            .text_color(if active.link {
                ctx.palette.link
            } else {
                ctx.palette.inline_code_fg
            })
            .child(format!("${latex}$"))
            .into_any_element(),
    }
}

fn render_inline_image(
    dest_url: &str,
    alt: &str,
    active: &ActiveInlineStyle,
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let key = AssetJob::LocalImage(dest_url.to_string());
    match ctx.assets.get(&key) {
        Some(GraphicState::Ready(graphic)) => div()
            .my(px(4.0))
            .rounded(px(6.0))
            .overflow_hidden()
            .border_1()
            .border_color(if active.link {
                ctx.palette.link
            } else {
                ctx.palette.border_subtle
            })
            .child(
                img(ImageSource::Render(graphic.image.clone()))
                    .w(px(graphic.logical_width))
                    .h(px(graphic.logical_height))
                    .object_fit(ObjectFit::Contain),
            )
            .into_any_element(),
        Some(GraphicState::Failed(err)) => div()
            .px(px(8.0))
            .py(px(4.0))
            .rounded(px(4.0))
            .bg(ctx.palette.error_bg)
            .border_1()
            .border_color(ctx.palette.error)
            .font_family(ctx.typography.ui_font.clone())
            .text_size(px(12.0))
            .text_color(ctx.palette.error)
            .child(format!(
                "[Image: {} ({})]",
                if alt.is_empty() { dest_url } else { alt },
                err
            ))
            .into_any_element(),
        _ => div()
            .px(px(8.0))
            .py(px(4.0))
            .rounded(px(4.0))
            .bg(ctx.palette.elevated_bg)
            .font_family(ctx.typography.ui_font.clone())
            .text_size(px(12.0))
            .text_color(ctx.palette.text_muted)
            .child(format!(
                "[Loading image: {}]",
                if alt.is_empty() { dest_url } else { alt }
            ))
            .into_any_element(),
    }
}

#[derive(Default, Clone)]
struct ActiveInlineStyle {
    bold: bool,
    italic: bool,
    strikethrough: bool,
    link: bool,
}

fn render_styled_text_segment(
    inlines: &[InlineSpan],
    active: &ActiveInlineStyle,
    ctx: &RenderCtx<'_>,
) -> AnyElement {
    let mut text = String::new();
    let mut highlights: Vec<(Range<usize>, HighlightStyle)> = Vec::new();
    flatten_inlines(inlines, active, ctx, &mut text, &mut highlights);

    if text.is_empty() {
        return div().into_any_element();
    }

    if highlights.is_empty() {
        div().child(text).into_any_element()
    } else {
        StyledText::new(text)
            .with_highlights(highlights)
            .into_any_element()
    }
}

fn flatten_inlines(
    inlines: &[InlineSpan],
    active: &ActiveInlineStyle,
    ctx: &RenderCtx<'_>,
    out: &mut String,
    highlights: &mut Vec<(Range<usize>, HighlightStyle)>,
) {
    for span in inlines {
        match span {
            InlineSpan::Text { text, .. } => {
                if text.is_empty() {
                    continue;
                }
                let base_start = out.len();
                out.push_str(text);
                let base_style = build_highlight(active, ctx.palette);
                if let Some(query) = ctx.search_query {
                    let matches = find_case_insensitive_ranges(text, query);
                    if !matches.is_empty() {
                        let mut cursor = 0usize;
                        for m in matches {
                            if m.start > cursor
                                && let Some(st) = base_style
                            {
                                highlights.push((base_start + cursor..base_start + m.start, st));
                            }
                            let mut merged = base_style.unwrap_or_default();
                            merged.background_color = Some(ctx.palette.search_match_bg);
                            merged.color = Some(ctx.palette.heading);
                            highlights.push((base_start + m.start..base_start + m.end, merged));
                            cursor = m.end;
                        }
                        if cursor < text.len()
                            && let Some(st) = base_style
                        {
                            highlights.push((base_start + cursor..base_start + text.len(), st));
                        }
                        continue;
                    }
                }
                if let Some(style) = base_style {
                    highlights.push((base_start..base_start + text.len(), style));
                }
            }
            InlineSpan::Strong { children, .. } => {
                let mut next = active.clone();
                next.bold = true;
                flatten_inlines(children, &next, ctx, out, highlights);
            }
            InlineSpan::Emphasis { children, .. } => {
                let mut next = active.clone();
                next.italic = true;
                flatten_inlines(children, &next, ctx, out, highlights);
            }
            InlineSpan::Strikethrough { children, .. } => {
                let mut next = active.clone();
                next.strikethrough = true;
                flatten_inlines(children, &next, ctx, out, highlights);
            }
            InlineSpan::Link { children, .. } => {
                let mut next = active.clone();
                next.link = true;
                flatten_inlines(children, &next, ctx, out, highlights);
            }
            InlineSpan::Code { code, .. } => {
                let start = out.len();
                out.push(' ');
                out.push_str(code);
                out.push(' ');
                let end = out.len();
                highlights.push((
                    start..end,
                    HighlightStyle {
                        color: Some(ctx.palette.inline_code_fg),
                        background_color: Some(ctx.palette.inline_code_bg),
                        ..HighlightStyle::default()
                    },
                ));
            }
            InlineSpan::InlineMath { latex, .. } => {
                let start = out.len();
                out.push('$');
                out.push_str(latex);
                out.push('$');
                let end = out.len();
                highlights.push((
                    start..end,
                    HighlightStyle {
                        color: Some(ctx.palette.inline_code_fg),
                        background_color: Some(ctx.palette.inline_code_bg),
                        ..HighlightStyle::default()
                    },
                ));
            }
            InlineSpan::Image { alt, dest_url, .. } => {
                let label = if alt.is_empty() { dest_url } else { alt };
                let start = out.len();
                out.push('[');
                out.push_str(label);
                out.push(']');
                let end = out.len();
                highlights.push((
                    start..end,
                    HighlightStyle {
                        color: Some(ctx.palette.link),
                        ..HighlightStyle::default()
                    },
                ));
            }
            InlineSpan::SoftBreak { .. } => out.push(' '),
            InlineSpan::HardBreak { .. } => out.push('\n'),
            InlineSpan::Html { html, .. } => {
                let start = out.len();
                out.push_str(html);
                let end = out.len();
                highlights.push((
                    start..end,
                    HighlightStyle {
                        color: Some(ctx.palette.text_muted),
                        ..HighlightStyle::default()
                    },
                ));
            }
        }
    }
}

fn build_highlight(active: &ActiveInlineStyle, palette: &ThemePalette) -> Option<HighlightStyle> {
    if !active.bold && !active.italic && !active.strikethrough && !active.link {
        return None;
    }
    let mut style = HighlightStyle::default();
    if active.bold {
        style.font_weight = Some(FontWeight::BOLD);
    }
    if active.italic {
        style.font_style = Some(FontStyle::Italic);
    }
    if active.strikethrough {
        style.strikethrough = Some(StrikethroughStyle {
            thickness: px(1.0),
            color: Some(palette.text_muted),
        });
    }
    if active.link {
        style.color = Some(palette.link);
        style.underline = Some(UnderlineStyle {
            thickness: px(1.0),
            color: Some(palette.link),
            wavy: false,
        });
    }
    Some(style)
}

fn search_highlight_style(palette: &ThemePalette) -> HighlightStyle {
    HighlightStyle {
        background_color: Some(palette.search_match_bg),
        color: Some(palette.heading),
        font_weight: Some(FontWeight::BOLD),
        ..HighlightStyle::default()
    }
}

/// Find non-overlapping ASCII/UTF-8 case-insensitive byte ranges of `query` in `haystack`.
pub fn find_case_insensitive_ranges(haystack: &str, query: &str) -> Vec<Range<usize>> {
    if query.is_empty() || haystack.is_empty() {
        return Vec::new();
    }
    let lower_q = query.to_lowercase();
    let lower_h = haystack.to_lowercase();
    if lower_h.len() != haystack.len() {
        // Fallback for rare Unicode characters whose lowercase changes UTF-8 byte length.
        return haystack
            .match_indices(query)
            .map(|(start, m)| start..start + m.len())
            .collect();
    }
    let mut ranges = Vec::new();
    let mut start = 0;
    while let Some(pos) = lower_h[start..].find(&lower_q) {
        let abs = start + pos;
        let end = abs + lower_q.len();
        if haystack.is_char_boundary(abs) && haystack.is_char_boundary(end) {
            ranges.push(abs..end);
        }
        start = end.max(start + 1);
    }
    ranges
}
