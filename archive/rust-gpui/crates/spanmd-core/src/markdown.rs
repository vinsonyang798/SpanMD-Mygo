//! Structured GFM + Math + Mermaid document model built with exact source byte spans
//! via `pulldown-cmark` (`into_offset_iter()`).

use crate::buffer::DocumentBuffer;
use crate::highlight::{CodeHighlighter, HighlightSpan, HighlightTheme};
use pulldown_cmark::{Alignment, CodeBlockKind, Event, HeadingLevel, Options, Parser, Tag, TagEnd};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::ops::Range;

/// GFM table column alignment.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub enum TableAlignment {
    #[default]
    None,
    Left,
    Center,
    Right,
}

impl From<Alignment> for TableAlignment {
    fn from(value: Alignment) -> Self {
        match value {
            Alignment::None => TableAlignment::None,
            Alignment::Left => TableAlignment::Left,
            Alignment::Center => TableAlignment::Center,
            Alignment::Right => TableAlignment::Right,
        }
    }
}

/// Rich inline run inside headings, paragraphs, blockquotes, list items, and table cells.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum InlineSpan {
    Text {
        text: String,
        byte_span: Range<usize>,
    },
    Strong {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Emphasis {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Strikethrough {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Code {
        code: String,
        byte_span: Range<usize>,
    },
    Link {
        dest_url: String,
        title: String,
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Image {
        dest_url: String,
        title: String,
        alt: String,
        byte_span: Range<usize>,
    },
    InlineMath {
        latex: String,
        byte_span: Range<usize>,
    },
    SoftBreak {
        byte_span: Range<usize>,
    },
    HardBreak {
        byte_span: Range<usize>,
    },
    Html {
        html: String,
        byte_span: Range<usize>,
    },
}

impl InlineSpan {
    /// Exact source byte span for this inline node.
    #[must_use]
    pub fn byte_span(&self) -> Range<usize> {
        match self {
            InlineSpan::Text { byte_span, .. }
            | InlineSpan::Strong { byte_span, .. }
            | InlineSpan::Emphasis { byte_span, .. }
            | InlineSpan::Strikethrough { byte_span, .. }
            | InlineSpan::Code { byte_span, .. }
            | InlineSpan::Link { byte_span, .. }
            | InlineSpan::Image { byte_span, .. }
            | InlineSpan::InlineMath { byte_span, .. }
            | InlineSpan::SoftBreak { byte_span }
            | InlineSpan::HardBreak { byte_span }
            | InlineSpan::Html { byte_span, .. } => byte_span.clone(),
        }
    }

    /// Flatten a slice of inline runs into plain readable text.
    #[must_use]
    pub fn plain_text(inlines: &[InlineSpan]) -> String {
        let mut out = String::new();
        collect_plain_text(inlines, &mut out);
        out
    }
}

fn collect_plain_text(inlines: &[InlineSpan], out: &mut String) {
    for span in inlines {
        match span {
            InlineSpan::Text { text, .. } => out.push_str(text),
            InlineSpan::Strong { children, .. }
            | InlineSpan::Emphasis { children, .. }
            | InlineSpan::Strikethrough { children, .. }
            | InlineSpan::Link { children, .. } => collect_plain_text(children, out),
            InlineSpan::Code { code, .. } => out.push_str(code),
            InlineSpan::Image { alt, .. } => out.push_str(alt),
            InlineSpan::InlineMath { latex, .. } => out.push_str(latex),
            InlineSpan::SoftBreak { .. } => out.push(' '),
            InlineSpan::HardBreak { .. } => out.push('\n'),
            InlineSpan::Html { html, .. } => out.push_str(html),
        }
    }
}

/// A list item (ordered, unordered, or GFM task list item) supporting nested blocks.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ListItem {
    /// `Some(true)` for `[x]`, `Some(false)` for `[ ]`, `None` for normal list items.
    pub checked: Option<bool>,
    pub blocks: Vec<Block>,
    pub byte_span: Range<usize>,
}

/// Fenced or indented code block metadata and source.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct CodeBlockData {
    pub language: Option<String>,
    pub code: String,
    pub fenced: bool,
    pub byte_span: Range<usize>,
}

impl CodeBlockData {
    /// Syntax-highlight this code block line-by-line via `syntect`.
    #[must_use]
    pub fn highlight_lines(&self, theme: HighlightTheme) -> Vec<Vec<HighlightSpan>> {
        CodeHighlighter::highlight_lines(&self.code, self.language.as_deref(), theme)
    }

    /// Syntax-highlight this code block into flat byte spans relative to `self.code`.
    #[must_use]
    pub fn highlight_flat(&self, theme: HighlightTheme) -> Vec<HighlightSpan> {
        CodeHighlighter::highlight_flat(&self.code, self.language.as_deref(), theme)
    }
}

/// Top-level or nested Markdown block paired with its exact source byte span.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum Block {
    Heading {
        level: u8,
        text: String,
        inlines: Vec<InlineSpan>,
        anchor_id: String,
        byte_span: Range<usize>,
    },
    Paragraph {
        inlines: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    List {
        ordered: bool,
        start_number: Option<u64>,
        items: Vec<ListItem>,
        byte_span: Range<usize>,
    },
    Table {
        headers: Vec<Vec<InlineSpan>>,
        alignments: Vec<TableAlignment>,
        rows: Vec<Vec<Vec<InlineSpan>>>,
        byte_span: Range<usize>,
    },
    BlockQuote {
        blocks: Vec<Block>,
        byte_span: Range<usize>,
    },
    CodeBlock(CodeBlockData),
    DisplayMath {
        latex: String,
        byte_span: Range<usize>,
    },
    Mermaid {
        source: String,
        byte_span: Range<usize>,
    },
    ThematicBreak {
        byte_span: Range<usize>,
    },
    HtmlBlock {
        html: String,
        byte_span: Range<usize>,
    },
    FootnoteDefinition {
        label: String,
        blocks: Vec<Block>,
        byte_span: Range<usize>,
    },
}

impl Block {
    /// Exact byte span of this block in the original Markdown source.
    #[must_use]
    pub fn byte_span(&self) -> Range<usize> {
        match self {
            Block::Heading { byte_span, .. }
            | Block::Paragraph { byte_span, .. }
            | Block::List { byte_span, .. }
            | Block::Table { byte_span, .. }
            | Block::BlockQuote { byte_span, .. }
            | Block::DisplayMath { byte_span, .. }
            | Block::Mermaid { byte_span, .. }
            | Block::ThematicBreak { byte_span }
            | Block::HtmlBlock { byte_span, .. }
            | Block::FootnoteDefinition { byte_span, .. } => byte_span.clone(),
            Block::CodeBlock(data) => data.byte_span.clone(),
        }
    }

    /// Short discriminant name useful for diagnostics and UI test assertions.
    #[must_use]
    pub const fn kind_name(&self) -> &'static str {
        match self {
            Block::Heading { .. } => "heading",
            Block::Paragraph { .. } => "paragraph",
            Block::List { .. } => "list",
            Block::Table { .. } => "table",
            Block::BlockQuote { .. } => "blockquote",
            Block::CodeBlock(_) => "code_block",
            Block::DisplayMath { .. } => "display_math",
            Block::Mermaid { .. } => "mermaid",
            Block::ThematicBreak { .. } => "thematic_break",
            Block::HtmlBlock { .. } => "html_block",
            Block::FootnoteDefinition { .. } => "footnote_definition",
        }
    }
}

/// Extracted heading entry for the document outline navigator (`workspace.outline`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OutlineItem {
    pub level: u8,
    pub title: String,
    pub anchor_id: String,
    pub byte_span: Range<usize>,
    /// 0-indexed line number where the heading begins.
    pub line: usize,
    /// Index of the corresponding top-level block in [`MarkdownDocument::blocks`].
    pub block_index: usize,
}

/// Parsed Markdown document with exact byte spans and extracted heading outline.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct MarkdownDocument {
    pub blocks: Vec<Block>,
    pub outline: Vec<OutlineItem>,
    /// 0-indexed line start byte offsets cached during parsing for O(log N) Split scroll sync.
    #[serde(default)]
    line_starts: Vec<usize>,
}

impl MarkdownDocument {
    /// Parse Markdown text into structured blocks and outline items.
    #[must_use]
    pub fn parse(source: &str) -> Self {
        let mut options = Options::empty();
        options.insert(Options::ENABLE_TABLES);
        options.insert(Options::ENABLE_STRIKETHROUGH);
        options.insert(Options::ENABLE_TASKLISTS);
        options.insert(Options::ENABLE_FOOTNOTES);
        options.insert(Options::ENABLE_MATH);
        options.insert(Options::ENABLE_HEADING_ATTRIBUTES);

        let events: Vec<(Event<'_>, Range<usize>)> =
            Parser::new_ext(source, options).into_offset_iter().collect();

        let line_starts = compute_line_starts(source);
        let mut doc = {
            let mut builder = DocBuilder::new(&line_starts);
            builder.process_events(&events);
            builder.finish()
        };
        doc.line_starts = line_starts;
        doc
    }

    /// Parse directly from a [`DocumentBuffer`].
    #[must_use]
    pub fn parse_buffer(buffer: &DocumentBuffer) -> Self {
        Self::parse(&buffer.text())
    }

    /// Total number of top-level blocks (reported in `AppStateSnapshot.block_count`).
    #[must_use]
    pub fn block_count(&self) -> usize {
        self.blocks.len()
    }

    /// Find the top-level block index containing `byte_offset` (or the nearest preceding block on boundary).
    #[must_use]
    pub fn block_index_for_byte_offset(&self, byte_offset: usize) -> Option<usize> {
        if self.blocks.is_empty() {
            return None;
        }
        // Prefer exact containment first (`start <= byte_offset < end`).
        for (idx, block) in self.blocks.iter().enumerate() {
            let span = block.byte_span();
            if byte_offset >= span.start && byte_offset < span.end {
                return Some(idx);
            }
        }
        // Handle cursor sitting exactly at the end of a block (common at EOF or end-of-line).
        for (idx, block) in self.blocks.iter().enumerate() {
            let span = block.byte_span();
            if byte_offset == span.end {
                return Some(idx);
            }
        }
        // Fallback to the closest preceding block when cursor sits on blank separator lines.
        let mut last_before = None;
        for (idx, block) in self.blocks.iter().enumerate() {
            if block.byte_span().start <= byte_offset {
                last_before = Some(idx);
            } else {
                break;
            }
        }
        last_before.or(Some(0))
    }

    /// Map a 0-indexed source line number to the corresponding top-level block index.
    #[must_use]
    pub fn block_index_for_line(&self, line: usize) -> Option<usize> {
        if self.blocks.is_empty() {
            return None;
        }
        let byte_offset = if self.line_starts.is_empty() {
            0
        } else {
            let idx = line.min(self.line_starts.len() - 1);
            self.line_starts[idx]
        };
        self.block_index_for_byte_offset(byte_offset)
    }

    /// Map a top-level block index back to its 0-indexed starting source line number.
    ///
    /// Returns `0` if `block_idx` is out of bounds or the document is empty.
    #[must_use]
    pub fn line_for_block_index(&self, block_idx: usize) -> usize {
        let Some(block) = self.blocks.get(block_idx) else {
            return 0;
        };
        if self.line_starts.is_empty() {
            return 0;
        }
        byte_to_line_index(&self.line_starts, block.byte_span().start)
    }

    /// Return the exact source byte span `Range<usize>` of top-level block `block_idx`.
    #[must_use]
    pub fn block_byte_span(&self, block_idx: usize) -> Option<Range<usize>> {
        self.blocks.get(block_idx).map(Block::byte_span)
    }

    /// Return all top-level block byte spans in document order.
    #[must_use]
    pub fn block_byte_spans(&self) -> Vec<Range<usize>> {
        self.blocks.iter().map(Block::byte_span).collect()
    }

    /// Return the 0-indexed half-open line range `start_line..end_line_exclusive` for `block_idx`.
    #[must_use]
    pub fn block_line_range(&self, block_idx: usize) -> Option<Range<usize>> {
        let span = self.block_byte_span(block_idx)?;
        if self.line_starts.is_empty() {
            return Some(0..1);
        }
        let start_line = byte_to_line_index(&self.line_starts, span.start);
        // If span.end sits right at the start of the next line (because of a trailing `\n`),
        // pull back by 1 byte so the block's last line does not include the following blank line.
        let end_probe = if span.end > span.start {
            span.end - 1
        } else {
            span.start
        };
        let end_line_inclusive = byte_to_line_index(&self.line_starts, end_probe);
        Some(start_line..(end_line_inclusive + 1))
    }

    /// Return the top-level block containing `byte_offset`.
    #[must_use]
    pub fn block_at_byte(&self, byte_offset: usize) -> Option<&Block> {
        self.block_index_for_byte_offset(byte_offset)
            .and_then(|idx| self.blocks.get(idx))
    }

    /// Find the active outline heading index at or before `byte_offset`.
    #[must_use]
    pub fn outline_index_at_byte(&self, byte_offset: usize) -> Option<usize> {
        let mut active = None;
        for (idx, item) in self.outline.iter().enumerate() {
            if item.byte_span.start <= byte_offset {
                active = Some(idx);
            } else {
                break;
            }
        }
        active
    }

    /// Look up an outline entry by its slugified `anchor_id`.
    #[must_use]
    pub fn find_heading_by_anchor(&self, anchor_id: &str) -> Option<&OutlineItem> {
        self.outline.iter().find(|item| item.anchor_id == anchor_id)
    }
}

/// Compute 0-indexed line start byte offsets for fast O(log N) byte -> line lookup.
fn compute_line_starts(source: &str) -> Vec<usize> {
    let mut starts = vec![0usize];
    for (idx, byte) in source.bytes().enumerate() {
        if byte == b'\n' {
            starts.push(idx + 1);
        }
    }
    starts
}

fn byte_to_line_index(line_starts: &[usize], byte_offset: usize) -> usize {
    match line_starts.binary_search(&byte_offset) {
        Ok(line) => line,
        Err(next) => next.saturating_sub(1),
    }
}

fn heading_level_to_u8(level: HeadingLevel) -> u8 {
    match level {
        HeadingLevel::H1 => 1,
        HeadingLevel::H2 => 2,
        HeadingLevel::H3 => 3,
        HeadingLevel::H4 => 4,
        HeadingLevel::H5 => 5,
        HeadingLevel::H6 => 6,
    }
}

/// Generate a GFM-compatible anchor slug supporting both Latin and CJK headings.
pub fn slugify_heading(text: &str) -> String {
    let mut slug = String::new();
    let mut prev_dash = false;
    for ch in text.trim().chars() {
        if ch.is_alphanumeric() {
            for lower in ch.to_lowercase() {
                slug.push(lower);
            }
            prev_dash = false;
        } else if (ch.is_whitespace() || ch == '-' || ch == '_') && !prev_dash && !slug.is_empty() {
            slug.push('-');
            prev_dash = true;
        }
    }
    while slug.ends_with('-') {
        slug.pop();
    }
    if slug.is_empty() {
        "section".to_string()
    } else {
        slug
    }
}

enum Container {
    Root {
        blocks: Vec<Block>,
    },
    Heading {
        level: u8,
        inlines: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Paragraph {
        inlines: Vec<InlineSpan>,
        /// Segments flushed if a standalone `DisplayMath` appeared inside a paragraph.
        emitted_blocks: Vec<Block>,
        byte_span: Range<usize>,
    },
    BlockQuote {
        blocks: Vec<Block>,
        byte_span: Range<usize>,
    },
    List {
        ordered: bool,
        start_number: Option<u64>,
        items: Vec<ListItem>,
        byte_span: Range<usize>,
    },
    ListItem {
        checked: Option<bool>,
        blocks: Vec<Block>,
        pending_inlines: Vec<InlineSpan>,
        pending_span: Option<Range<usize>>,
        byte_span: Range<usize>,
    },
    CodeBlock {
        language: Option<String>,
        fenced: bool,
        code: String,
        byte_span: Range<usize>,
    },
    HtmlBlock {
        html: String,
        byte_span: Range<usize>,
    },
    FootnoteDefinition {
        label: String,
        blocks: Vec<Block>,
        byte_span: Range<usize>,
    },
    Table {
        alignments: Vec<TableAlignment>,
        headers: Vec<Vec<InlineSpan>>,
        rows: Vec<Vec<Vec<InlineSpan>>>,
        in_head: bool,
        byte_span: Range<usize>,
    },
    TableRow {
        cells: Vec<Vec<InlineSpan>>,
    },
    TableCell {
        inlines: Vec<InlineSpan>,
    },
    Strong {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Emphasis {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Strikethrough {
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Link {
        dest_url: String,
        title: String,
        children: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
    Image {
        dest_url: String,
        title: String,
        alt_inlines: Vec<InlineSpan>,
        byte_span: Range<usize>,
    },
}

struct DocBuilder<'a> {
    line_starts: &'a [usize],
    stack: Vec<Container>,
    outline: Vec<OutlineItem>,
    slug_counts: HashMap<String, usize>,
}

impl<'a> DocBuilder<'a> {
    fn new(line_starts: &'a [usize]) -> Self {
        Self {
            line_starts,
            stack: vec![Container::Root { blocks: Vec::new() }],
            outline: Vec::new(),
            slug_counts: HashMap::new(),
        }
    }

    fn unique_slug(&mut self, text: &str) -> String {
        let base = slugify_heading(text);
        let count = self.slug_counts.entry(base.clone()).or_insert(0);
        let slug = if *count == 0 {
            base
        } else {
            format!("{base}-{}", *count)
        };
        *count += 1;
        slug
    }

    fn process_events(&mut self, events: &[(Event<'_>, Range<usize>)]) {
        for (event, span) in events {
            match event {
                Event::Start(tag) => self.handle_start(tag, span.clone()),
                Event::End(tag_end) => self.handle_end(*tag_end, span.clone()),
                Event::Text(text) => self.handle_text(text, span.clone()),
                Event::Code(code) => self.push_inline(InlineSpan::Code {
                    code: code.to_string(),
                    byte_span: span.clone(),
                }),
                Event::InlineMath(latex) => self.push_inline(InlineSpan::InlineMath {
                    latex: latex.trim().to_string(),
                    byte_span: span.clone(),
                }),
                Event::DisplayMath(latex) => self.handle_display_math(latex, span.clone()),
                Event::SoftBreak => self.push_inline(InlineSpan::SoftBreak {
                    byte_span: span.clone(),
                }),
                Event::HardBreak => self.push_inline(InlineSpan::HardBreak {
                    byte_span: span.clone(),
                }),
                Event::Rule => self.push_block(Block::ThematicBreak {
                    byte_span: span.clone(),
                }),
                Event::TaskListMarker(checked) => {
                    if let Some(Container::ListItem {
                        checked: slot, ..
                    }) = self.stack.iter_mut().rev().find(|c| matches!(c, Container::ListItem { .. }))
                    {
                        *slot = Some(*checked);
                    }
                }
                Event::Html(html) => {
                    if let Some(Container::HtmlBlock { html: buf, .. }) = self.stack.last_mut() {
                        buf.push_str(html);
                    } else {
                        self.push_block(Block::HtmlBlock {
                            html: html.to_string(),
                            byte_span: span.clone(),
                        });
                    }
                }
                Event::InlineHtml(html) => self.push_inline(InlineSpan::Html {
                    html: html.to_string(),
                    byte_span: span.clone(),
                }),
                Event::FootnoteReference(label) => self.push_inline(InlineSpan::Text {
                    text: format!("[^{label}]"),
                    byte_span: span.clone(),
                }),
            }
        }
    }

    fn handle_start(&mut self, tag: &Tag<'_>, span: Range<usize>) {
        match tag {
            Tag::Heading { level, .. } => self.stack.push(Container::Heading {
                level: heading_level_to_u8(*level),
                inlines: Vec::new(),
                byte_span: span,
            }),
            Tag::Paragraph => {
                // Flush loose inlines inside a ListItem before starting a paragraph.
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::Paragraph {
                    inlines: Vec::new(),
                    emitted_blocks: Vec::new(),
                    byte_span: span,
                });
            }
            Tag::BlockQuote(_) => {
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::BlockQuote {
                    blocks: Vec::new(),
                    byte_span: span,
                });
            }
            Tag::List(start_number) => {
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::List {
                    ordered: start_number.is_some(),
                    start_number: *start_number,
                    items: Vec::new(),
                    byte_span: span,
                });
            }
            Tag::Item => self.stack.push(Container::ListItem {
                checked: None,
                blocks: Vec::new(),
                pending_inlines: Vec::new(),
                pending_span: None,
                byte_span: span,
            }),
            Tag::CodeBlock(kind) => {
                self.flush_list_item_pending_inlines();
                let (language, fenced) = match kind {
                    CodeBlockKind::Fenced(info) => {
                        let lang = info
                            .split_whitespace()
                            .next()
                            .map(str::trim)
                            .filter(|s| !s.is_empty())
                            .map(ToString::to_string);
                        (lang, true)
                    }
                    CodeBlockKind::Indented => (None, false),
                };
                self.stack.push(Container::CodeBlock {
                    language,
                    fenced,
                    code: String::new(),
                    byte_span: span,
                });
            }
            Tag::HtmlBlock => {
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::HtmlBlock {
                    html: String::new(),
                    byte_span: span,
                });
            }
            Tag::Table(alignments) => {
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::Table {
                    alignments: alignments.iter().copied().map(TableAlignment::from).collect(),
                    headers: Vec::new(),
                    rows: Vec::new(),
                    in_head: false,
                    byte_span: span,
                });
            }
            Tag::TableHead => {
                if let Some(Container::Table { in_head, .. }) = self.stack.last_mut() {
                    *in_head = true;
                }
            }
            Tag::TableRow => self.stack.push(Container::TableRow { cells: Vec::new() }),
            Tag::TableCell => self.stack.push(Container::TableCell {
                inlines: Vec::new(),
            }),
            Tag::Strong => self.stack.push(Container::Strong {
                children: Vec::new(),
                byte_span: span,
            }),
            Tag::Emphasis => self.stack.push(Container::Emphasis {
                children: Vec::new(),
                byte_span: span,
            }),
            Tag::Strikethrough => self.stack.push(Container::Strikethrough {
                children: Vec::new(),
                byte_span: span,
            }),
            Tag::Link {
                dest_url, title, ..
            } => self.stack.push(Container::Link {
                dest_url: dest_url.to_string(),
                title: title.to_string(),
                children: Vec::new(),
                byte_span: span,
            }),
            Tag::Image {
                dest_url, title, ..
            } => self.stack.push(Container::Image {
                dest_url: dest_url.to_string(),
                title: title.to_string(),
                alt_inlines: Vec::new(),
                byte_span: span,
            }),
            Tag::FootnoteDefinition(label) => {
                self.flush_list_item_pending_inlines();
                self.stack.push(Container::FootnoteDefinition {
                    label: label.to_string(),
                    blocks: Vec::new(),
                    byte_span: span,
                });
            }
            Tag::MetadataBlock(_)
            | Tag::DefinitionList
            | Tag::DefinitionListTitle
            | Tag::DefinitionListDefinition
            | Tag::Superscript
            | Tag::Subscript => {}
        }
    }

    fn handle_end(&mut self, tag_end: TagEnd, end_span: Range<usize>) {
        match tag_end {
            TagEnd::Heading(_) => {
                if let Some(Container::Heading {
                    level,
                    inlines,
                    byte_span,
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    let text = InlineSpan::plain_text(&inlines);
                    let anchor_id = self.unique_slug(&text);
                    let is_top_level =
                        self.stack.len() == 1 && matches!(self.stack[0], Container::Root { .. });
                    let block_index = if let Some(Container::Root { blocks }) = self.stack.first() {
                        blocks.len()
                    } else {
                        0
                    };
                    if is_top_level {
                        self.outline.push(OutlineItem {
                            level,
                            title: text.clone(),
                            anchor_id: anchor_id.clone(),
                            byte_span: span.clone(),
                            line: byte_to_line_index(self.line_starts, span.start),
                            block_index,
                        });
                    }
                    self.push_block(Block::Heading {
                        level,
                        text,
                        inlines,
                        anchor_id,
                        byte_span: span,
                    });
                }
            }
            TagEnd::Paragraph => {
                if let Some(Container::Paragraph {
                    inlines,
                    mut emitted_blocks,
                    byte_span,
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    if emitted_blocks.is_empty() {
                        self.push_block(Block::Paragraph {
                            inlines,
                            byte_span: span,
                        });
                    } else {
                        if has_visible_inlines(&inlines) {
                            let tail_span = inline_list_span(&inlines).unwrap_or(span);
                            emitted_blocks.push(Block::Paragraph {
                                inlines,
                                byte_span: tail_span,
                            });
                        }
                        for blk in emitted_blocks {
                            self.push_block(blk);
                        }
                    }
                }
            }
            TagEnd::BlockQuote(_) => {
                if let Some(Container::BlockQuote { blocks, byte_span }) = self.stack.pop() {
                    let span = merge_spans(byte_span, end_span);
                    self.push_block(Block::BlockQuote {
                        blocks,
                        byte_span: span,
                    });
                }
            }
            TagEnd::List(_) => {
                if let Some(Container::List {
                    ordered,
                    start_number,
                    items,
                    byte_span,
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    self.push_block(Block::List {
                        ordered,
                        start_number,
                        items,
                        byte_span: span,
                    });
                }
            }
            TagEnd::Item => {
                self.flush_list_item_pending_inlines();
                if let Some(Container::ListItem {
                    checked,
                    blocks,
                    byte_span,
                    ..
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    if let Some(Container::List { items, .. }) = self.stack.last_mut() {
                        items.push(ListItem {
                            checked,
                            blocks,
                            byte_span: span,
                        });
                    }
                }
            }
            TagEnd::CodeBlock => {
                if let Some(Container::CodeBlock {
                    language,
                    fenced,
                    code,
                    byte_span,
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    let lang_lower = language.as_deref().map(str::to_ascii_lowercase);
                    let block = match lang_lower.as_deref() {
                        Some("mermaid") if fenced => Block::Mermaid {
                            source: code.trim().to_string(),
                            byte_span: span,
                        },
                        Some("math" | "latex" | "tex") if fenced => Block::DisplayMath {
                            latex: code.trim().to_string(),
                            byte_span: span,
                        },
                        _ => Block::CodeBlock(CodeBlockData {
                            language,
                            code,
                            fenced,
                            byte_span: span,
                        }),
                    };
                    self.push_block(block);
                }
            }
            TagEnd::HtmlBlock => {
                if let Some(Container::HtmlBlock { html, byte_span }) = self.stack.pop() {
                    let span = merge_spans(byte_span, end_span);
                    self.push_block(Block::HtmlBlock {
                        html,
                        byte_span: span,
                    });
                }
            }
            TagEnd::TableHead => {
                if let Some(Container::Table { in_head, .. }) = self.stack.last_mut() {
                    *in_head = false;
                }
            }
            TagEnd::TableRow => {
                if let Some(Container::TableRow { cells }) = self.stack.pop()
                    && let Some(Container::Table { rows, .. }) = self.stack.last_mut()
                {
                    rows.push(cells);
                }
            }
            TagEnd::TableCell => {
                if let Some(Container::TableCell { inlines }) = self.stack.pop() {
                    match self.stack.last_mut() {
                        Some(Container::TableRow { cells }) => cells.push(inlines),
                        Some(Container::Table {
                            headers, in_head, ..
                        }) if *in_head => headers.push(inlines),
                        _ => {}
                    }
                }
            }
            TagEnd::Table => {
                if let Some(Container::Table {
                    alignments,
                    headers,
                    rows,
                    byte_span,
                    ..
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    self.push_block(Block::Table {
                        headers,
                        alignments,
                        rows,
                        byte_span: span,
                    });
                }
            }
            TagEnd::Strong => {
                if let Some(Container::Strong {
                    children,
                    byte_span,
                }) = self.stack.pop()
                {
                    self.push_inline(InlineSpan::Strong {
                        children,
                        byte_span: merge_spans(byte_span, end_span),
                    });
                }
            }
            TagEnd::Emphasis => {
                if let Some(Container::Emphasis {
                    children,
                    byte_span,
                }) = self.stack.pop()
                {
                    self.push_inline(InlineSpan::Emphasis {
                        children,
                        byte_span: merge_spans(byte_span, end_span),
                    });
                }
            }
            TagEnd::Strikethrough => {
                if let Some(Container::Strikethrough {
                    children,
                    byte_span,
                }) = self.stack.pop()
                {
                    self.push_inline(InlineSpan::Strikethrough {
                        children,
                        byte_span: merge_spans(byte_span, end_span),
                    });
                }
            }
            TagEnd::Link => {
                if let Some(Container::Link {
                    dest_url,
                    title,
                    children,
                    byte_span,
                }) = self.stack.pop()
                {
                    self.push_inline(InlineSpan::Link {
                        dest_url,
                        title,
                        children,
                        byte_span: merge_spans(byte_span, end_span),
                    });
                }
            }
            TagEnd::Image => {
                if let Some(Container::Image {
                    dest_url,
                    title,
                    alt_inlines,
                    byte_span,
                }) = self.stack.pop()
                {
                    let alt = InlineSpan::plain_text(&alt_inlines);
                    self.push_inline(InlineSpan::Image {
                        dest_url,
                        title,
                        alt,
                        byte_span: merge_spans(byte_span, end_span),
                    });
                }
            }
            TagEnd::FootnoteDefinition => {
                if let Some(Container::FootnoteDefinition {
                    label,
                    blocks,
                    byte_span,
                }) = self.stack.pop()
                {
                    let span = merge_spans(byte_span, end_span);
                    self.push_block(Block::FootnoteDefinition {
                        label,
                        blocks,
                        byte_span: span,
                    });
                }
            }
            TagEnd::MetadataBlock(_)
            | TagEnd::DefinitionList
            | TagEnd::DefinitionListTitle
            | TagEnd::DefinitionListDefinition
            | TagEnd::Superscript
            | TagEnd::Subscript => {}
        }
    }

    fn handle_text(&mut self, text: &str, span: Range<usize>) {
        if let Some(Container::CodeBlock { code, .. }) = self.stack.last_mut() {
            code.push_str(text);
            return;
        }
        if let Some(Container::HtmlBlock { html, .. }) = self.stack.last_mut() {
            html.push_str(text);
            return;
        }
        self.push_inline(InlineSpan::Text {
            text: text.to_string(),
            byte_span: span,
        });
    }

    fn handle_display_math(&mut self, latex: &str, span: Range<usize>) {
        let trimmed = latex.trim().to_string();
        if let Some(Container::Paragraph {
            inlines,
            emitted_blocks,
            ..
        }) = self.stack.last_mut()
        {
            if has_visible_inlines(inlines) {
                let flushed = std::mem::take(inlines);
                let para_span = inline_list_span(&flushed).unwrap_or_else(|| span.clone());
                emitted_blocks.push(Block::Paragraph {
                    inlines: flushed,
                    byte_span: para_span,
                });
            } else {
                inlines.clear();
            }
            emitted_blocks.push(Block::DisplayMath {
                latex: trimmed,
                byte_span: span,
            });
            return;
        }

        self.flush_list_item_pending_inlines();
        self.push_block(Block::DisplayMath {
            latex: trimmed,
            byte_span: span,
        });
    }

    fn flush_list_item_pending_inlines(&mut self) {
        if let Some(Container::ListItem {
            blocks,
            pending_inlines,
            pending_span,
            ..
        }) = self.stack.last_mut()
            && !pending_inlines.is_empty()
        {
            let inlines = std::mem::take(pending_inlines);
            let span = pending_span
                .take()
                .or_else(|| inline_list_span(&inlines))
                .unwrap_or(0..0);
            blocks.push(Block::Paragraph {
                inlines,
                byte_span: span,
            });
        }
    }

    fn push_inline(&mut self, span: InlineSpan) {
        let item_span = span.byte_span();
        match self.stack.last_mut() {
            Some(Container::Heading { inlines, .. })
            | Some(Container::Paragraph { inlines, .. })
            | Some(Container::TableCell { inlines }) => inlines.push(span),
            Some(Container::Strong { children, .. })
            | Some(Container::Emphasis { children, .. })
            | Some(Container::Strikethrough { children, .. })
            | Some(Container::Link { children, .. }) => children.push(span),
            Some(Container::Image { alt_inlines, .. }) => alt_inlines.push(span),
            Some(Container::ListItem {
                pending_inlines,
                pending_span,
                ..
            }) => {
                *pending_span = Some(match pending_span.take() {
                    Some(prev) => merge_spans(prev, item_span),
                    None => item_span,
                });
                pending_inlines.push(span);
            }
            _ => {}
        }
    }

    fn push_block(&mut self, block: Block) {
        match self.stack.last_mut() {
            Some(Container::Root { blocks })
            | Some(Container::BlockQuote { blocks, .. })
            | Some(Container::ListItem { blocks, .. })
            | Some(Container::FootnoteDefinition { blocks, .. }) => blocks.push(block),
            _ => {
                if let Some(Container::Root { blocks }) = self.stack.first_mut() {
                    blocks.push(block);
                }
            }
        }
    }

    fn finish(mut self) -> MarkdownDocument {
        let blocks = match self.stack.pop() {
            Some(Container::Root { blocks }) => blocks,
            _ => Vec::new(),
        };
        MarkdownDocument {
            blocks,
            outline: self.outline,
            line_starts: Vec::new(),
        }
    }
}

fn merge_spans(a: Range<usize>, b: Range<usize>) -> Range<usize> {
    a.start.min(b.start)..a.end.max(b.end)
}

fn has_visible_inlines(inlines: &[InlineSpan]) -> bool {
    inlines.iter().any(|span| match span {
        InlineSpan::Text { text, .. } => !text.trim().is_empty(),
        InlineSpan::SoftBreak { .. } | InlineSpan::HardBreak { .. } => false,
        _ => true,
    })
}

fn inline_list_span(inlines: &[InlineSpan]) -> Option<Range<usize>> {
    let first = inlines.first()?.byte_span();
    let last = inlines.last()?.byte_span();
    Some(first.start.min(last.start)..first.end.max(last.end))
}
