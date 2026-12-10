//! Browserless pure-Rust LaTeX/Typst math SVG renderer powered by `mitex` + `typst` + `typst-svg`.

use crate::error::{RenderError, RenderedSvg};
use serde::{Deserialize, Serialize};
use std::sync::LazyLock;
use typst::diag::{FileError, FileResult};
use typst::foundations::{Bytes, Datetime, Duration};
use typst::syntax::{FileId, RootedPath, Source, VirtualPath, VirtualRoot};
use typst::text::{Font, FontBook};
use typst::utils::LazyHash;
use typst::{Library, LibraryExt, World};
use typst_layout::PagedDocument;
use typst_svg::SvgOptions;

/// Whether the math expression is rendered inline (`$...$`) or as a display block (`$$...$$`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum MathDisplayMode {
    Inline,
    #[default]
    Block,
}

impl MathDisplayMode {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            MathDisplayMode::Inline => "inline",
            MathDisplayMode::Block => "block",
        }
    }
}

/// Visual styling options for math SVG compilation.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct MathStyle {
    /// Text font size in Typst points (`pt`).
    pub font_size_pt: f32,
    /// Hex foreground color string (e.g. `"#e6edf3"` for dark themes or `"#1f2328"` for light themes).
    pub color_hex: String,
    /// Outer margin padding around the compiled formula in Typst points (`pt`).
    pub padding_pt: f32,
}

impl Default for MathStyle {
    fn default() -> Self {
        Self::dark_block()
    }
}

impl MathStyle {
    #[must_use]
    pub fn dark_inline() -> Self {
        Self {
            font_size_pt: 13.5,
            color_hex: "#e6edf3".to_string(),
            padding_pt: 1.5,
        }
    }

    #[must_use]
    pub fn dark_block() -> Self {
        Self {
            font_size_pt: 16.0,
            color_hex: "#e6edf3".to_string(),
            padding_pt: 6.0,
        }
    }

    #[must_use]
    pub fn light_inline() -> Self {
        Self {
            font_size_pt: 13.5,
            color_hex: "#1f2328".to_string(),
            padding_pt: 1.5,
        }
    }

    #[must_use]
    pub fn light_block() -> Self {
        Self {
            font_size_pt: 16.0,
            color_hex: "#1f2328".to_string(),
            padding_pt: 6.0,
        }
    }
}

/// Shared, immutable Typst standard library + embedded math fonts loaded once per process.
struct SharedTypstEnv {
    library: LazyHash<Library>,
    book: LazyHash<FontBook>,
    fonts: Vec<Font>,
    main_id: FileId,
}

static TYPST_ENV: LazyLock<SharedTypstEnv> = LazyLock::new(|| {
    let mut book = FontBook::new();
    let mut fonts = Vec::new();
    for raw in typst_assets::fonts() {
        let bytes = Bytes::new(raw);
        for font in Font::iter(bytes) {
            book.push(font.info().clone());
            fonts.push(font);
        }
    }

    let vpath = VirtualPath::new("spanmd_math.typ").expect("valid virtual path");
    let main_id = FileId::new(RootedPath::new(VirtualRoot::Project, vpath));

    SharedTypstEnv {
        library: LazyHash::new(Library::default()),
        book: LazyHash::new(book),
        fonts,
        main_id,
    }
});

/// Ephemeral in-memory `typst::World` for compiling a single math expression with zero disk I/O.
struct MathWorld {
    source: Source,
}

impl MathWorld {
    fn new(typst_source: String) -> Self {
        let env = &*TYPST_ENV;
        Self {
            source: Source::new(env.main_id, typst_source),
        }
    }
}

impl World for MathWorld {
    fn library(&self) -> &LazyHash<Library> {
        &TYPST_ENV.library
    }

    fn book(&self) -> &LazyHash<FontBook> {
        &TYPST_ENV.book
    }

    fn main(&self) -> FileId {
        TYPST_ENV.main_id
    }

    fn source(&self, id: FileId) -> FileResult<Source> {
        if id == TYPST_ENV.main_id {
            Ok(self.source.clone())
        } else {
            Err(FileError::NotFound(id.vpath().get_with_slash().into()))
        }
    }

    fn file(&self, id: FileId) -> FileResult<Bytes> {
        if id == TYPST_ENV.main_id {
            Ok(Bytes::from_string(self.source.text().to_owned()))
        } else {
            Err(FileError::NotFound(id.vpath().get_with_slash().into()))
        }
    }

    fn font(&self, index: usize) -> Option<Font> {
        TYPST_ENV.fonts.get(index).cloned()
    }

    fn today(&self, _offset: Option<Duration>) -> Option<Datetime> {
        None
    }
}

/// Minimal Typst prelude defining compatibility wrappers emitted by `mitex`.
const MITEX_TYPST_PRELUDE: &str = r#"
#let mitexsqrt(..args) = {
  let pos = args.pos()
  if pos.len() == 1 { math.sqrt(pos.at(0)) } else if pos.len() >= 2 { math.root(pos.at(0), pos.at(1)) } else { math.sqrt[] }
}
#let mitexdisplay(body) = math.display(body)
#let mitexinline(body) = math.inline(body)
#let mitexscript(body) = math.script(body)
#let mitexsscript(body) = math.sscript(body)
#let mitexbold(body) = math.bold(body)
#let mitexmathbf(body) = math.bold(math.upright(body))
#let mitexmathit(body) = math.italic(body)
#let mitexmathrm(body) = math.upright(body)
#let mitexmathcal(body) = math.cal(body)
#let mitexmathbb(body) = math.bb(body)
#let mitexmathfrak(body) = math.frak(body)
#let mitexmathsf(body) = math.sans(body)
#let mitexmathtt(body) = math.mono(body)
#let mitexpmatrix(..args) = math.mat(delim: "(", ..args)
#let mitexbmatrix(..args) = math.mat(delim: "[", ..args)
#let mitexBmatrix(..args) = math.mat(delim: "{", ..args)
#let mitexvmatrix(..args) = math.mat(delim: "|", ..args)
#let mitexVmatrix(..args) = math.mat(delim: "||", ..args)
#let mitexmatrix(..args) = math.mat(delim: none, ..args)
#let mitexcases(..args) = math.cases(..args)
#let mitexaligned(..args) = args.pos().join()
#let mitexalign(..args) = args.pos().join()
#let mitexgather(..args) = args.pos().join()
#let mitexoverset(a, b) = math.attach(math.limits(b), t: a)
#let mitexunderset(a, b) = math.attach(math.limits(b), b: a)
#let mitexxrightarrow(..args) = {
  let pos = args.pos()
  if pos.len() >= 1 { math.attach(math.stretch(sym.arrow.r), t: pos.at(0)) } else { sym.arrow.r }
}
"#;

/// Convert a LaTeX math expression into Typst math syntax using `mitex`.
pub fn latex_to_typst_math(latex: &str) -> Result<String, RenderError> {
    let trimmed = latex.trim();
    if trimmed.is_empty() {
        return Err(RenderError::EmptyInput);
    }

    // Reject obviously unbalanced curly braces early so malformed LaTeX surfaces a clean error.
    if !has_balanced_braces(trimmed) {
        return Err(RenderError::MathTranslationFailed {
            source_expr: trimmed.to_string(),
            message: "unbalanced curly braces `{` / `}` in LaTeX expression".to_string(),
        });
    }

    let owned = trimmed.to_string();
    let converted = std::panic::catch_unwind(std::panic::AssertUnwindSafe(move || {
        mitex::convert_math(&owned, None)
    }))
    .map_err(|_| RenderError::MathTranslationFailed {
        source_expr: trimmed.to_string(),
        message: "mitex converter panicked on malformed LaTeX input".to_string(),
    })?
    .map_err(|message| RenderError::MathTranslationFailed {
        source_expr: trimmed.to_string(),
        message,
    })?;

    let cleaned = converted.trim().to_string();
    if cleaned.is_empty() {
        return Err(RenderError::MathTranslationFailed {
            source_expr: trimmed.to_string(),
            message: "empty Typst math output".to_string(),
        });
    }
    Ok(cleaned)
}

fn has_balanced_braces(input: &str) -> bool {
    let mut depth = 0i32;
    let mut escaped = false;
    for ch in input.chars() {
        if escaped {
            escaped = false;
            continue;
        }
        match ch {
            '\\' => escaped = true,
            '{' => depth += 1,
            '}' => {
                depth -= 1;
                if depth < 0 {
                    return false;
                }
            }
            _ => {}
        }
    }
    depth == 0
}

fn sanitize_hex_color(color: &str) -> &str {
    let trimmed = color.trim();
    let hex = trimmed.strip_prefix('#').unwrap_or(trimmed);
    if matches!(hex.len(), 3 | 6 | 8) && hex.bytes().all(|b| b.is_ascii_hexdigit()) {
        trimmed
    } else {
        "#e6edf3"
    }
}

/// Compile a LaTeX math expression into a pure-Rust SVG via `mitex` + `typst` + `typst-svg`.
pub fn render_math_svg(
    latex: &str,
    mode: MathDisplayMode,
    style: &MathStyle,
    content_hash: String,
) -> Result<RenderedSvg, RenderError> {
    let typst_math = latex_to_typst_math(latex)?;
    render_typst_math_svg(&typst_math, latex.trim(), mode, style, content_hash)
}

/// Compile raw Typst math expression into SVG via `typst` + `typst-svg`.
pub fn render_typst_math_svg(
    typst_math: &str,
    original_expr: &str,
    mode: MathDisplayMode,
    style: &MathStyle,
    content_hash: String,
) -> Result<RenderedSvg, RenderError> {
    let trimmed = typst_math.trim();
    if trimmed.is_empty() {
        return Err(RenderError::EmptyInput);
    }

    let font_size = style.font_size_pt.clamp(6.0, 96.0);
    let padding = style.padding_pt.clamp(0.0, 48.0);
    let color = sanitize_hex_color(&style.color_hex);

    let equation = match mode {
        MathDisplayMode::Inline => format!("${trimmed}$"),
        MathDisplayMode::Block => format!("$ {trimmed} $"),
    };

    let typst_doc = format!(
        "#set page(width: auto, height: auto, margin: {padding}pt, fill: none)\n\
         #set text(size: {font_size}pt, fill: rgb(\"{color}\"))\n\
         {MITEX_TYPST_PRELUDE}\n\
         {equation}\n"
    );

    let world = MathWorld::new(typst_doc);
    let warned = typst::compile::<PagedDocument>(&world);
    let document = warned.output.map_err(|errors| {
        let diagnostics = errors
            .into_iter()
            .map(|diag| diag.message.to_string())
            .collect();
        RenderError::TypstCompileFailed {
            source_expr: original_expr.to_string(),
            diagnostics,
        }
    })?;

    let page = document.pages().first().ok_or(RenderError::TypstEmptyDocument)?;
    let frame_size = page.frame.size();
    // Convert Typst points (72pt/in) to CSS logical pixels (96px/in).
    let width_px = (frame_size.x.to_pt() as f32 * (96.0 / 72.0)).max(1.0);
    let height_px = (frame_size.y.to_pt() as f32 * (96.0 / 72.0)).max(1.0);

    let svg = typst_svg::svg(
        page,
        &SvgOptions {
            render_bleed: false,
            pretty: false,
        },
    );

    if !svg.contains("<svg") || !svg.contains("</svg>") {
        return Err(RenderError::TypstCompileFailed {
            source_expr: original_expr.to_string(),
            diagnostics: vec!["typst-svg returned malformed SVG".to_string()],
        });
    }

    Ok(RenderedSvg {
        svg,
        width: width_px,
        height: height_px,
        content_hash,
        from_cache: false,
    })
}
