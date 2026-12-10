//! Browserless Mermaid diagram SVG renderer powered by `mermaid-rs-renderer`.

use crate::error::{RenderError, RenderedSvg};
use mermaid_rs_renderer::{LayoutConfig, RenderOptions, Theme, render_with_options};
use serde::{Deserialize, Serialize};

/// Visual theme preset for Mermaid diagrams.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum MermaidTheme {
    /// Clean modern light palette (mermaid-rs-renderer default).
    #[default]
    Modern,
    /// Classic Mermaid yellow/purple palette.
    Classic,
    /// High-contrast dark palette suited for dark editor themes.
    Dark,
}

impl MermaidTheme {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            MermaidTheme::Modern => "modern",
            MermaidTheme::Classic => "classic",
            MermaidTheme::Dark => "dark",
        }
    }

    fn to_render_options(self) -> RenderOptions {
        match self {
            MermaidTheme::Modern => RenderOptions::modern(),
            MermaidTheme::Classic => RenderOptions::mermaid_default(),
            MermaidTheme::Dark => {
                let mut theme = Theme::modern();
                theme.background = "#161b22".to_string();
                theme.primary_color = "#1f2937".to_string();
                theme.primary_text_color = "#e6edf3".to_string();
                theme.primary_border_color = "#58a6ff".to_string();
                theme.secondary_color = "#263042".to_string();
                theme.tertiary_color = "#1c2330".to_string();
                theme.line_color = "#8b949e".to_string();
                theme.text_color = "#e6edf3".to_string();
                theme.edge_label_background = "#161b22".to_string();
                theme.cluster_background = "#1c2128".to_string();
                theme.cluster_border = "#30363d".to_string();
                theme.sequence_actor_fill = "#1f2937".to_string();
                theme.sequence_actor_border = "#58a6ff".to_string();
                theme.sequence_actor_line = "#6e7681".to_string();
                theme.sequence_note_fill = "#2d333b".to_string();
                theme.sequence_note_border = "#8b949e".to_string();
                theme.sequence_activation_fill = "#263042".to_string();
                theme.sequence_activation_border = "#58a6ff".to_string();
                RenderOptions {
                    theme,
                    layout: LayoutConfig::default(),
                }
            }
        }
    }
}

/// Known Mermaid diagram header prefixes for early validation of obviously invalid input.
const KNOWN_DIAGRAM_HEADERS: &[&str] = &[
    "flowchart",
    "graph",
    "sequencediagram",
    "classdiagram",
    "statediagram",
    "erdiagram",
    "gantt",
    "pie",
    "gitgraph",
    "journey",
    "mindmap",
    "timeline",
    "quadrantchart",
    "xychart",
    "requirementdiagram",
    "c4context",
    "c4container",
    "c4component",
    "c4dynamic",
    "c4deployment",
    "sankey",
    "block-beta",
    "packet-beta",
    "kanban",
    "architecture-beta",
];

fn validate_mermaid_header(trimmed: &str) -> Result<(), RenderError> {
    let mut lines = trimmed.lines().map(str::trim).peekable();

    // Skip leading blank lines and `%%` comment lines before any YAML frontmatter.
    while let Some(&line) = lines.peek() {
        if line.is_empty() || line.starts_with("%%") {
            lines.next();
        } else {
            break;
        }
    }

    // If a Mermaid YAML frontmatter block (`--- ... ---`) is present, skip through its closing `---`.
    if matches!(lines.peek(), Some(&"---")) {
        lines.next();
        let mut closed = false;
        for line in lines.by_ref() {
            if line == "---" {
                closed = true;
                break;
            }
        }
        if !closed {
            return Err(RenderError::MermaidRenderFailed {
                message: "unclosed YAML frontmatter block (`---`) in Mermaid diagram".to_string(),
            });
        }
    }

    let first_diagram_line = lines
        .find(|line| !line.is_empty() && !line.starts_with("%%"))
        .unwrap_or("");

    if first_diagram_line.is_empty() {
        return Err(RenderError::EmptyInput);
    }

    let first_token = first_diagram_line
        .split(|c: char| c.is_whitespace() || c == ':' || c == ';' || c == '{')
        .next()
        .unwrap_or("")
        .to_ascii_lowercase();

    if !KNOWN_DIAGRAM_HEADERS
        .iter()
        .any(|prefix| first_token.starts_with(prefix))
    {
        return Err(RenderError::MermaidRenderFailed {
            message: format!("unrecognized Mermaid diagram header `{first_token}`"),
        });
    }

    Ok(())
}

/// Compile a Mermaid diagram string directly into SVG without any browser runtime.
pub fn render_mermaid_svg(
    source: &str,
    theme: MermaidTheme,
    content_hash: String,
) -> Result<RenderedSvg, RenderError> {
    let trimmed = source.trim();
    if trimmed.is_empty() {
        return Err(RenderError::EmptyInput);
    }
    validate_mermaid_header(trimmed)?;

    let options = theme.to_render_options();
    let owned_source = trimmed.to_string();

    let rendered = std::panic::catch_unwind(std::panic::AssertUnwindSafe(move || {
        render_with_options(&owned_source, options)
    }))
    .map_err(|_| RenderError::MermaidRenderFailed {
        message: "mermaid renderer panicked on malformed diagram input".to_string(),
    })?
    .map_err(|err| RenderError::MermaidRenderFailed {
        message: err.to_string(),
    })?;

    if !rendered.contains("<svg") || !rendered.contains("</svg>") {
        return Err(RenderError::MermaidRenderFailed {
            message: "mermaid renderer produced invalid SVG output".to_string(),
        });
    }

    let (width, height) = extract_svg_dimensions(&rendered).unwrap_or((640.0, 360.0));

    Ok(RenderedSvg {
        svg: rendered,
        width: width.max(1.0),
        height: height.max(1.0),
        content_hash,
        from_cache: false,
    })
}

/// Extract `(width, height)` from an SVG root tag's `viewBox` or `width`/`height` attributes.
pub(crate) fn extract_svg_dimensions(svg: &str) -> Option<(f32, f32)> {
    let open_start = svg.find("<svg")?;
    let open_end = svg[open_start..].find('>')? + open_start;
    let tag = &svg[open_start..open_end];

    if let Some(vb) = extract_xml_attr(tag, "viewBox") {
        let nums: Vec<f32> = vb
            .split(|c: char| c.is_whitespace() || c == ',')
            .filter(|s| !s.is_empty())
            .filter_map(|s| s.parse::<f32>().ok())
            .collect();
        if nums.len() == 4 && nums[2] > 0.0 && nums[3] > 0.0 {
            return Some((nums[2], nums[3]));
        }
    }

    let w = extract_xml_attr(tag, "width").and_then(parse_svg_length)?;
    let h = extract_xml_attr(tag, "height").and_then(parse_svg_length)?;
    if w > 0.0 && h > 0.0 {
        Some((w, h))
    } else {
        None
    }
}

fn extract_xml_attr<'a>(tag: &'a str, attr: &str) -> Option<&'a str> {
    let double_pat = format!("{attr}=\"");
    if let Some(pos) = tag.find(&double_pat) {
        let rest = &tag[(pos + double_pat.len())..];
        let end = rest.find('"')?;
        return Some(&rest[..end]);
    }
    let single_pat = format!("{attr}='");
    if let Some(pos) = tag.find(&single_pat) {
        let rest = &tag[(pos + single_pat.len())..];
        let end = rest.find('\'')?;
        return Some(&rest[..end]);
    }
    None
}

fn parse_svg_length(raw: &str) -> Option<f32> {
    let trimmed = raw.trim();
    if trimmed.ends_with('%') {
        return None;
    }
    let numeric = trimmed
        .trim_end_matches("px")
        .trim_end_matches("pt")
        .trim();
    let val = numeric.parse::<f32>().ok()?;
    if trimmed.ends_with("pt") {
        Some(val * (96.0 / 72.0))
    } else {
        Some(val)
    }
}
