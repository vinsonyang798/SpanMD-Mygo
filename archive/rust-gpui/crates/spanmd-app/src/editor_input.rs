use std::ops::Range;
use std::panic::Location;
use std::sync::Arc;

use gpui_kit::{
    App, Bounds, Element, ElementId, ElementInputHandler, Entity, EntityInputHandler, FocusHandle,
    Font, FontStyle, FontWeight, GlobalElementId, InspectorElementId, LayoutId, Pixels, Point,
    ShapedLine, SharedString, Style, TextAlign, TextRun, UnderlineStyle, Window, fill, point, px,
    rgb, size,
};
use parking_lot::Mutex;
use spanmd_core::{DocumentBuffer, HighlightTheme, Selection, SyntaxTreeState};

use crate::theme::{ThemePalette, ThemeTypography};

/// Canonical vertical padding of the `Source` / `Split` editor canvas (in logical pixels).
pub const SOURCE_PADDING_Y: f32 = 14.0;

/// Canonical line height for the monospace editor surface (single source of truth shared by
/// painting, caret auto-scroll, and bidirectional `Split` scroll sync).
pub fn editor_line_height(typography: &ThemeTypography) -> f32 {
    (typography.code_font_size * 1.62).ceil()
}

/// A single shaped editor line with its canonical document byte range and window-local Y origin.
pub struct ShapedEditorLine {
    pub line_idx: usize,
    /// Document UTF-8 byte offset of the start of this line.
    pub byte_start: usize,
    /// Document UTF-8 byte offset of the end of this line (excluding trailing `\r`/`\n`).
    pub byte_end: usize,
    pub origin_y: Pixels,
    pub shaped: ShapedLine,
}

/// Snapshot of the last painted editor geometry, shared between `EditorCanvasElement` and
/// `EntityInputHandler` for pixel-accurate CJK IME popup alignment and pointer hit-testing.
pub struct EditorLayoutSnapshot {
    pub element_bounds: Bounds<Pixels>,
    pub text_origin_x: Pixels,
    pub line_height: Pixels,
    pub lines: Vec<ShapedEditorLine>,
}

impl Default for EditorLayoutSnapshot {
    fn default() -> Self {
        Self {
            element_bounds: Bounds::default(),
            text_origin_x: px(0.0),
            line_height: px(22.0),
            lines: Vec::new(),
        }
    }
}

impl EditorLayoutSnapshot {
    /// Compute the window-local `Bounds<Pixels>` for a UTF-8 byte range in the document.
    /// Used by `EntityInputHandler::bounds_for_range` so the OS CJK IME candidate popup
    /// aligns precisely with the active caret / preedit text (including blank lines after `Enter`).
    pub fn bounds_for_byte_range(&self, range: Range<usize>) -> Option<Bounds<Pixels>> {
        let line = self
            .lines
            .iter()
            .find(|l| range.start >= l.byte_start && range.start <= l.byte_end)
            .or_else(|| self.lines.last())?;

        let local_start = range
            .start
            .saturating_sub(line.byte_start)
            .min(line.byte_end.saturating_sub(line.byte_start));
        let local_end = range
            .end
            .saturating_sub(line.byte_start)
            .min(line.byte_end.saturating_sub(line.byte_start))
            .max(local_start);

        let x_start = self.text_origin_x + line.shaped.x_for_index(local_start);
        let x_end = self.text_origin_x + line.shaped.x_for_index(local_end);
        let width = (x_end - x_start).max(px(2.0));

        Some(Bounds {
            origin: point(x_start, line.origin_y),
            size: size(width, self.line_height),
        })
    }

    /// Map a window-local pointer coordinate to the closest UTF-8 byte offset in the document.
    pub fn byte_offset_for_point(&self, pt: Point<Pixels>) -> Option<usize> {
        if self.lines.is_empty() {
            return None;
        }
        let line = self
            .lines
            .iter()
            .find(|l| pt.y >= l.origin_y && pt.y < l.origin_y + self.line_height)
            .unwrap_or_else(|| {
                if pt.y < self.lines[0].origin_y {
                    &self.lines[0]
                } else {
                    self.lines.last().expect("non-empty lines")
                }
            });

        let local_x = (pt.x - self.text_origin_x).max(px(0.0));
        let local_byte = line.shaped.closest_index_for_x(local_x);
        let max_local = line.byte_end.saturating_sub(line.byte_start);
        Some(line.byte_start + local_byte.min(max_local))
    }
}

/// Configuration for painting an interactive `EditorCanvasElement` (full Source view or
/// inline LivePreview active block).
pub struct EditorCanvasConfig<V: EntityInputHandler + 'static> {
    pub entity: Entity<V>,
    pub focus_handle: FocusHandle,
    pub layout_snapshot: Arc<Mutex<EditorLayoutSnapshot>>,
    pub line_range: Range<usize>,
    pub selection: Selection,
    pub marked_range: Option<Range<usize>>,
    pub show_gutter: bool,
    pub register_input_handler: bool,
    pub is_focused: bool,
    pub typography: ThemeTypography,
    pub palette: ThemePalette,
    pub search_query: Option<String>,
}

struct PreparedLine {
    line_idx: usize,
    byte_start: usize,
    byte_end: usize,
    text: String,
    runs: Vec<TextRun>,
}

/// Custom GPUI `Element` that shapes and paints incremental `tree-sitter-md` syntax-highlighted
/// Markdown editor lines, selection rectangles, CJK IME preedit underline, and caret, and
/// registers GPUI's `ElementInputHandler` during `paint`.
pub struct EditorCanvasElement<V: EntityInputHandler + 'static> {
    config: EditorCanvasConfig<V>,
    lines: Vec<PreparedLine>,
    line_height: Pixels,
    gutter_width: Pixels,
    padding_x: Pixels,
    padding_y: Pixels,
}

impl<V: EntityInputHandler + 'static> EditorCanvasElement<V> {
    pub fn new(
        buffer: &DocumentBuffer,
        syntax_tree: &SyntaxTreeState,
        config: EditorCanvasConfig<V>,
    ) -> Self {
        let total_lines = buffer.len_lines().max(1);
        let start_line = config.line_range.start.min(total_lines.saturating_sub(1));
        let end_line = config.line_range.end.clamp(start_line + 1, total_lines);

        let line_height = px(editor_line_height(&config.typography));
        let gutter_width = if config.show_gutter {
            px(46.0)
        } else {
            px(0.0)
        };
        let padding_x = if config.show_gutter {
            px(16.0)
        } else {
            px(12.0)
        };
        let padding_y = if config.show_gutter {
            px(SOURCE_PADDING_Y)
        } else {
            px(8.0)
        };

        let base_font = Font {
            family: config.typography.mono_font.clone(),
            ..Font::default()
        };

        let hl_lines =
            syntax_tree.highlight_lines(buffer, start_line..end_line, HighlightTheme::Dark);

        let mut prepared = Vec::with_capacity(end_line - start_line);
        for (rel_idx, line_idx) in (start_line..end_line).enumerate() {
            let byte_start = buffer.line_start_byte(line_idx);
            let byte_end = buffer.line_end_byte(line_idx);
            let line_text = buffer.slice_bytes(byte_start..byte_end);

            let runs = build_line_runs(
                &line_text,
                byte_start,
                hl_lines.get(rel_idx).map(Vec::as_slice),
                &base_font,
                config.marked_range.as_ref(),
                config.search_query.as_deref(),
                &config.palette,
            );

            prepared.push(PreparedLine {
                line_idx,
                byte_start,
                byte_end,
                text: line_text,
                runs,
            });
        }

        Self {
            config,
            lines: prepared,
            line_height,
            gutter_width,
            padding_x,
            padding_y,
        }
    }
}

pub struct EditorPrepaintState {
    shaped_lines: Vec<ShapedEditorLine>,
    gutter_lines: Vec<(Pixels, ShapedLine)>,
    text_origin_x: Pixels,
}

impl<V: EntityInputHandler + 'static> Element for EditorCanvasElement<V> {
    type RequestLayoutState = ();
    type PrepaintState = EditorPrepaintState;

    fn id(&self) -> Option<ElementId> {
        None
    }

    fn source_location(&self) -> Option<&'static Location<'static>> {
        None
    }

    fn request_layout(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        window: &mut Window,
        cx: &mut App,
    ) -> (LayoutId, Self::RequestLayoutState) {
        let total_height =
            self.padding_y * 2.0 + self.line_height * (self.lines.len().max(1) as f32);
        let mut style = Style::default();
        style.size.width = gpui_kit::relative(1.0).into();
        style.size.height = total_height.into();
        style.min_size.height = total_height.into();
        let layout_id = window.request_layout(style, [], cx);
        (layout_id, ())
    }

    fn prepaint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        window: &mut Window,
        _cx: &mut App,
    ) -> Self::PrepaintState {
        let font_size = px(self.config.typography.code_font_size);
        let text_origin_x = bounds.origin.x + self.padding_x + self.gutter_width;
        let gutter_font = Font {
            family: self.config.typography.mono_font.clone(),
            ..Font::default()
        };

        let mut shaped_lines = Vec::with_capacity(self.lines.len());
        let mut gutter_lines = Vec::new();

        for (i, line) in self.lines.iter().enumerate() {
            let origin_y = bounds.origin.y + self.padding_y + self.line_height * (i as f32);

            let display_text = if line.text.is_empty() {
                SharedString::from(" ")
            } else {
                SharedString::from(line.text.clone())
            };
            let runs = if line.text.is_empty() {
                vec![TextRun {
                    len: 1,
                    font: gutter_font.clone(),
                    color: self.config.palette.text_primary,
                    background_color: None,
                    underline: None,
                    strikethrough: None,
                }]
            } else {
                line.runs.clone()
            };

            let shaped = window
                .text_system()
                .shape_line(display_text, font_size, &runs, None);

            shaped_lines.push(ShapedEditorLine {
                line_idx: line.line_idx,
                byte_start: line.byte_start,
                byte_end: line.byte_end,
                origin_y,
                shaped,
            });

            if self.config.show_gutter {
                let num_str = format!("{:>4}", line.line_idx + 1);
                let num_run = TextRun {
                    len: num_str.len(),
                    font: gutter_font.clone(),
                    color: self.config.palette.text_muted,
                    background_color: None,
                    underline: None,
                    strikethrough: None,
                };
                let shaped_num = window.text_system().shape_line(
                    SharedString::from(num_str),
                    font_size,
                    &[num_run],
                    None,
                );
                gutter_lines.push((origin_y, shaped_num));
            }
        }

        EditorPrepaintState {
            shaped_lines,
            gutter_lines,
            text_origin_x,
        }
    }

    fn paint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        prepaint: &mut Self::PrepaintState,
        window: &mut Window,
        cx: &mut App,
    ) {
        if self.config.register_input_handler {
            window.handle_input(
                &self.config.focus_handle,
                ElementInputHandler::new(bounds, self.config.entity.clone()),
                cx,
            );
        }

        let sel_range = self.config.selection.range();
        let caret_byte = self.config.selection.head;
        let sel_bg = self.config.palette.editor_selection_bg;
        let active_line_bg = self.config.palette.editor_active_line_bg;

        // 1. Paint active line highlight & selection quads behind text.
        for line in &prepaint.shaped_lines {
            let line_len = line.byte_end.saturating_sub(line.byte_start);
            if caret_byte >= line.byte_start && caret_byte <= line.byte_end {
                window.paint_quad(fill(
                    Bounds {
                        origin: point(bounds.origin.x, line.origin_y),
                        size: size(bounds.size.width, self.line_height),
                    },
                    active_line_bg,
                ));
            }

            if !sel_range.is_empty()
                && sel_range.end > line.byte_start
                && sel_range.start <= line.byte_end
            {
                let local_start = sel_range
                    .start
                    .saturating_sub(line.byte_start)
                    .min(line_len);
                let local_end = sel_range.end.saturating_sub(line.byte_start).min(line_len);
                let x0 = prepaint.text_origin_x + line.shaped.x_for_index(local_start);
                let mut x1 = prepaint.text_origin_x + line.shaped.x_for_index(local_end);
                if sel_range.end > line.byte_end {
                    x1 = (x1 + px(8.0)).max(x0 + px(8.0));
                }
                if x1 > x0 {
                    window.paint_quad(fill(
                        Bounds {
                            origin: point(x0, line.origin_y),
                            size: size(x1 - x0, self.line_height),
                        },
                        sel_bg,
                    ));
                }
            }
        }

        // 2. Paint gutter line numbers.
        if self.config.show_gutter {
            let gutter_x = bounds.origin.x + px(8.0);
            for (origin_y, shaped_num) in &prepaint.gutter_lines {
                let _ = shaped_num.paint(
                    point(gutter_x, *origin_y),
                    self.line_height,
                    TextAlign::Left,
                    None,
                    window,
                    cx,
                );
            }
        }

        // 3. Paint shaped syntax-highlighted lines (including IME preedit underlines).
        for line in &prepaint.shaped_lines {
            let _ = line.shaped.paint(
                point(prepaint.text_origin_x, line.origin_y),
                self.line_height,
                TextAlign::Left,
                None,
                window,
                cx,
            );
        }

        // 4. Paint cursor caret.
        if self.config.is_focused
            && let Some(caret_line) = prepaint
                .shaped_lines
                .iter()
                .find(|l| caret_byte >= l.byte_start && caret_byte <= l.byte_end)
        {
            let local_caret = caret_byte
                .saturating_sub(caret_line.byte_start)
                .min(caret_line.byte_end.saturating_sub(caret_line.byte_start));
            let caret_x = prepaint.text_origin_x + caret_line.shaped.x_for_index(local_caret);
            window.paint_quad(fill(
                Bounds {
                    origin: point(caret_x, caret_line.origin_y + px(2.0)),
                    size: size(px(2.0), (self.line_height - px(4.0)).max(px(12.0))),
                },
                self.config.palette.accent,
            ));
        }

        // 5. Commit shaped geometry to shared snapshot for IME `bounds_for_range` & pointer hit-testing.
        let mut snap = self.config.layout_snapshot.lock();
        snap.element_bounds = bounds;
        snap.text_origin_x = prepaint.text_origin_x;
        snap.line_height = self.line_height;
        snap.lines = std::mem::take(&mut prepaint.shaped_lines);
    }
}

/// Build GPUI `TextRun`s for a single editor line, layering incremental `tree-sitter-md` syntax
/// highlighting, search-match highlights, and CJK IME preedit underline.
fn build_line_runs(
    line_text: &str,
    line_byte_start: usize,
    hl_spans: Option<&[spanmd_core::HighlightSpan]>,
    base_font: &Font,
    marked_range: Option<&Range<usize>>,
    search_query: Option<&str>,
    palette: &ThemePalette,
) -> Vec<TextRun> {
    if line_text.is_empty() {
        return Vec::new();
    }
    let line_len = line_text.len();

    let mut segments: Vec<(Range<usize>, TextRun)> = Vec::new();
    if let Some(spans) = hl_spans {
        let mut offset = 0usize;
        for span in spans {
            let clean = span.text.trim_end_matches(['\r', '\n']);
            if clean.is_empty() || offset >= line_len {
                continue;
            }
            let len = clean.len().min(line_len - offset);
            if len == 0 || !line_text.is_char_boundary(offset + len) {
                continue;
            }
            let mut font = base_font.clone();
            if span.style.bold {
                font.weight = FontWeight::BOLD;
            }
            if span.style.italic {
                font.style = FontStyle::Italic;
            }
            segments.push((
                offset..offset + len,
                TextRun {
                    len,
                    font,
                    color: rgb(span.style.fg.to_rgb_u32()).into(),
                    background_color: None,
                    underline: None,
                    strikethrough: None,
                },
            ));
            offset += len;
        }
        if offset < line_len {
            segments.push((
                offset..line_len,
                TextRun {
                    len: line_len - offset,
                    font: base_font.clone(),
                    color: palette.text_primary,
                    background_color: None,
                    underline: None,
                    strikethrough: None,
                },
            ));
        }
    } else {
        segments.push((
            0..line_len,
            TextRun {
                len: line_len,
                font: base_font.clone(),
                color: palette.text_primary,
                background_color: None,
                underline: None,
                strikethrough: None,
            },
        ));
    }

    let mut split_points = vec![0usize, line_len];
    for (r, _) in &segments {
        split_points.push(r.start);
        split_points.push(r.end);
    }

    let local_marked = marked_range.and_then(|mr| {
        let line_end = line_byte_start + line_len;
        if mr.end > line_byte_start && mr.start < line_end {
            let s = mr.start.saturating_sub(line_byte_start).min(line_len);
            let e = mr.end.saturating_sub(line_byte_start).min(line_len);
            if s < e && line_text.is_char_boundary(s) && line_text.is_char_boundary(e) {
                split_points.push(s);
                split_points.push(e);
                return Some(s..e);
            }
        }
        None
    });

    let search_ranges = search_query
        .map(|q| crate::markdown_view::find_case_insensitive_ranges(line_text, q))
        .unwrap_or_default();
    for r in &search_ranges {
        split_points.push(r.start);
        split_points.push(r.end);
    }

    split_points.sort_unstable();
    split_points.dedup();

    let mut final_runs = Vec::with_capacity(split_points.len());
    for pair in split_points.windows(2) {
        let s = pair[0];
        let e = pair[1];
        if s >= e {
            continue;
        }
        let mut run = segments
            .iter()
            .find(|(r, _)| r.start <= s && e <= r.end)
            .map(|(_, run)| run.clone())
            .unwrap_or_else(|| TextRun {
                len: e - s,
                font: base_font.clone(),
                color: palette.text_primary,
                background_color: None,
                underline: None,
                strikethrough: None,
            });
        run.len = e - s;

        if search_ranges.iter().any(|r| r.start <= s && e <= r.end) {
            run.background_color = Some(palette.search_match_bg);
            run.color = palette.heading;
        }

        if let Some(ref mr) = local_marked
            && mr.start <= s
            && e <= mr.end
        {
            run.background_color = Some(palette.ime_preedit_bg);
            run.underline = Some(UnderlineStyle {
                thickness: px(1.5),
                color: Some(palette.accent),
                wavy: false,
            });
        }

        final_runs.push(run);
    }

    final_runs
}
