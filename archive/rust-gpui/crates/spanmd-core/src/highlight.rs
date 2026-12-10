//! Zero-UI syntax highlighting token spans backed by `syntect`.

use serde::{Deserialize, Serialize};
use std::ops::Range;
use std::sync::LazyLock;
use syntect::easy::HighlightLines;
use syntect::highlighting::{FontStyle, Style, Theme, ThemeSet};
use syntect::parsing::{SyntaxReference, SyntaxSet};
use syntect::util::LinesWithEndings;

static SYNTAX_SET: LazyLock<SyntaxSet> = LazyLock::new(SyntaxSet::load_defaults_newlines);
static THEME_SET: LazyLock<ThemeSet> = LazyLock::new(ThemeSet::load_defaults);

/// Platform- and UI-agnostic RGBA color produced by syntax highlighting.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct HighlightColor {
    pub r: u8,
    pub g: u8,
    pub b: u8,
    pub a: u8,
}

impl HighlightColor {
    #[must_use]
    pub const fn new(r: u8, g: u8, b: u8, a: u8) -> Self {
        Self { r, g, b, a }
    }

    /// Pack into `0xRRGGBB` u32 (useful for GPUI `rgb(...)`).
    #[must_use]
    pub const fn to_rgb_u32(self) -> u32 {
        ((self.r as u32) << 16) | ((self.g as u32) << 8) | (self.b as u32)
    }
}

/// Visual token attributes independent of GPUI.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct HighlightStyle {
    pub fg: HighlightColor,
    pub bold: bool,
    pub italic: bool,
    pub underline: bool,
}

impl From<Style> for HighlightStyle {
    fn from(style: Style) -> Self {
        Self {
            fg: HighlightColor::new(
                style.foreground.r,
                style.foreground.g,
                style.foreground.b,
                style.foreground.a,
            ),
            bold: style.font_style.contains(FontStyle::BOLD),
            italic: style.font_style.contains(FontStyle::ITALIC),
            underline: style.font_style.contains(FontStyle::UNDERLINE),
        }
    }
}

/// A highlighted token slice with byte offsets relative to the highlighted code string.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HighlightSpan {
    pub byte_range: Range<usize>,
    pub text: String,
    pub style: HighlightStyle,
}

/// Built-in palette selection matching dark or light editor themes.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
pub enum HighlightTheme {
    #[default]
    Dark,
    Light,
}

impl HighlightTheme {
    fn syntect_theme(self) -> &'static Theme {
        let key = match self {
            HighlightTheme::Dark => "base16-ocean.dark",
            HighlightTheme::Light => "InspiredGitHub",
        };
        THEME_SET
            .themes
            .get(key)
            .or_else(|| THEME_SET.themes.values().next())
            .expect("syntect default ThemeSet always contains at least one theme")
    }

    fn fallback_style(self) -> HighlightStyle {
        let fg = match self {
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
}

/// Stateless code highlighter powered by cached `syntect` grammars and themes.
pub struct CodeHighlighter;

impl CodeHighlighter {
    /// Resolve a Markdown fence info token (e.g. `"rust"`, `"rs"`, `"ts"`, `"bash"`) to a syntect syntax.
    fn resolve_syntax(language: Option<&str>) -> &'static SyntaxReference {
        if let Some(raw) = language {
            let token = raw
                .split(|c: char| c.is_whitespace() || c == ',' || c == '{')
                .next()
                .unwrap_or("")
                .trim();

            if !token.is_empty() {
                let alias = match token.to_ascii_lowercase().as_str() {
                    "rs" => "rust",
                    "py" => "python",
                    "js" | "mjs" | "cjs" => "javascript",
                    "ts" | "mts" | "cts" | "tsx" => "javascript",
                    "sh" | "zsh" | "shell" => "bash",
                    "yml" => "yaml",
                    "md" | "markdown" => "md",
                    "toml" => "toml",
                    "dockerfile" => "Dockerfile",
                    _ => token,
                };

                if let Some(syntax) = SYNTAX_SET
                    .find_syntax_by_token(token)
                    .or_else(|| SYNTAX_SET.find_syntax_by_token(alias))
                    .or_else(|| SYNTAX_SET.find_syntax_by_name(token))
                    .or_else(|| SYNTAX_SET.find_syntax_by_name(alias))
                {
                    return syntax;
                }
            }
        }
        SYNTAX_SET.find_syntax_plain_text()
    }

    /// Highlight `code` line-by-line, returning one `Vec<HighlightSpan>` per visual line.
    ///
    /// Trailing `\r`/`\n` characters are stripped from each line's span text while preserving
    /// accurate byte ranges into `code`.
    #[must_use]
    pub fn highlight_lines(
        code: &str,
        language: Option<&str>,
        theme: HighlightTheme,
    ) -> Vec<Vec<HighlightSpan>> {
        if code.is_empty() {
            return Vec::new();
        }
        let syntax = Self::resolve_syntax(language);
        let syntect_theme = theme.syntect_theme();
        let mut highlighter = HighlightLines::new(syntax, syntect_theme);

        let mut lines_out = Vec::new();
        let mut line_offset = 0usize;

        for raw_line in LinesWithEndings::from(code) {
            let mut spans = Vec::new();
            let mut cursor = line_offset;

            match highlighter.highlight_line(raw_line, &SYNTAX_SET) {
                Ok(ranges) => {
                    for (style, slice) in ranges {
                        let slice_len = slice.len();
                        let trimmed = slice.trim_end_matches(['\r', '\n']);
                        if !trimmed.is_empty() {
                            spans.push(HighlightSpan {
                                byte_range: cursor..(cursor + trimmed.len()),
                                text: trimmed.to_string(),
                                style: HighlightStyle::from(style),
                            });
                        }
                        cursor += slice_len;
                    }
                }
                Err(_) => {
                    let trimmed = raw_line.trim_end_matches(['\r', '\n']);
                    if !trimmed.is_empty() {
                        spans.push(HighlightSpan {
                            byte_range: line_offset..(line_offset + trimmed.len()),
                            text: trimmed.to_string(),
                            style: theme.fallback_style(),
                        });
                    }
                }
            }

            lines_out.push(spans);
            line_offset += raw_line.len();
        }

        lines_out
    }

    /// Highlight `code` into a flat list of non-overlapping byte spans relative to `code`.
    #[must_use]
    pub fn highlight_flat(
        code: &str,
        language: Option<&str>,
        theme: HighlightTheme,
    ) -> Vec<HighlightSpan> {
        if code.is_empty() {
            return Vec::new();
        }
        let syntax = Self::resolve_syntax(language);
        let syntect_theme = theme.syntect_theme();
        let mut highlighter = HighlightLines::new(syntax, syntect_theme);

        let mut out = Vec::new();
        let mut offset = 0usize;

        for raw_line in LinesWithEndings::from(code) {
            match highlighter.highlight_line(raw_line, &SYNTAX_SET) {
                Ok(ranges) => {
                    for (style, slice) in ranges {
                        if !slice.is_empty() {
                            out.push(HighlightSpan {
                                byte_range: offset..(offset + slice.len()),
                                text: slice.to_string(),
                                style: HighlightStyle::from(style),
                            });
                            offset += slice.len();
                        }
                    }
                }
                Err(_) => {
                    if !raw_line.is_empty() {
                        out.push(HighlightSpan {
                            byte_range: offset..(offset + raw_line.len()),
                            text: raw_line.to_string(),
                            style: theme.fallback_style(),
                        });
                        offset += raw_line.len();
                    }
                }
            }
        }

        out
    }
}
