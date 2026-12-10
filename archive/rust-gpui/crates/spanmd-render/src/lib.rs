//! Browserless pure-Rust math (`typst` + `typst-svg` + `mitex`) and Mermaid diagram
//! (`mermaid-rs-renderer`) rendering pipeline with thread-safe content-hash LRU caching.
//!
//! Zero GPUI dependency.

pub mod cache;
pub mod error;
pub mod math;
pub mod mermaid;
pub mod raster;

pub use cache::{CacheStats, DEFAULT_CACHE_CAPACITY, RenderService};
pub use error::{RenderError, RenderFallback, RenderKind, RenderOutput, RenderedPng, RenderedSvg};
pub use math::{MathDisplayMode, MathStyle, latex_to_typst_math};
pub use mermaid::MermaidTheme;
pub use raster::{RasterizedImage, rasterize_svg_png, rasterize_svg_rgba};

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn renders_inline_and_block_latex_math_to_valid_svg() {
        let service = RenderService::default();

        let inline = service
            .render_math("E = mc^2", MathDisplayMode::Inline, &MathStyle::dark_inline())
            .expect("inline math should render");
        assert!(inline.svg.contains("<svg"));
        assert!(inline.svg.contains("</svg>"));
        assert!(inline.width > 0.0 && inline.height > 0.0);
        assert!(!inline.from_cache);

        let block = service
            .render_math(
                r"\sum_{i=1}^n i = \frac{n(n+1)}{2}",
                MathDisplayMode::Block,
                &MathStyle::dark_block(),
            )
            .expect("block display math should render");
        assert!(block.svg.contains("<svg"));
        assert!(block.svg.contains("</svg>"));
        assert!(block.width > 0.0 && block.height > 0.0);
        assert!(!block.from_cache);

        // Repeated render must hit the LRU cache.
        let cached = service
            .render_math("E = mc^2", MathDisplayMode::Inline, &MathStyle::dark_inline())
            .expect("cached inline math should succeed");
        assert!(cached.from_cache);
        assert_eq!(cached.svg, inline.svg);
        assert_eq!(cached.content_hash, inline.content_hash);

        let stats = service.stats();
        assert_eq!(stats.hits, 1);
        assert_eq!(stats.misses, 2);
        assert_eq!(stats.entries, 2);
    }

    #[test]
    fn renders_mermaid_flowchart_and_sequence_to_valid_svg_and_caches() {
        let service = RenderService::default();

        let flowchart = r#"
flowchart LR
    A[Start] --> B{Decision}
    B -->|Yes| C[Done]
    B -->|No| D[Retry]
"#;
        let first = service
            .render_mermaid(flowchart, MermaidTheme::Dark)
            .expect("flowchart should render");
        assert!(first.svg.contains("<svg"));
        assert!(first.svg.contains("</svg>"));
        assert!(first.width > 0.0 && first.height > 0.0);
        assert!(!first.from_cache);

        let second = service
            .render_mermaid(flowchart, MermaidTheme::Dark)
            .expect("cached flowchart should succeed");
        assert!(second.from_cache);
        assert_eq!(second.svg, first.svg);

        let sequence = r#"
sequenceDiagram
    Alice->>Bob: Hello Bob
    Bob-->>Alice: Hi Alice
"#;
        let seq_svg = service
            .render_mermaid(sequence, MermaidTheme::Modern)
            .expect("sequence diagram should render");
        assert!(seq_svg.svg.contains("<svg"));
        assert!(seq_svg.svg.contains("</svg>"));
        assert!(seq_svg.width > 0.0 && seq_svg.height > 0.0);
    }

    #[test]
    fn invalid_inputs_return_structured_error_and_graceful_fallback() {
        let service = RenderService::default();

        // Empty inputs.
        assert!(matches!(
            service.render_math("   ", MathDisplayMode::Inline, &MathStyle::dark_inline()),
            Err(RenderError::EmptyInput)
        ));
        assert!(matches!(
            service.render_mermaid("   ", MermaidTheme::Modern),
            Err(RenderError::EmptyInput)
        ));

        // Malformed LaTeX (unbalanced braces).
        let bad_math = service.render_math_or_fallback(
            r"\frac{1{2",
            MathDisplayMode::Block,
            &MathStyle::dark_block(),
        );
        assert!(!bad_math.is_ok());
        let fb = bad_math.as_fallback().expect("expected fallback");
        assert_eq!(fb.kind, RenderKind::MathBlock);
        assert!(!fb.error_message.is_empty());

        // Malformed Mermaid diagram.
        let bad_mermaid = service.render_mermaid_or_fallback(
            "this is definitely not a mermaid diagram @@@",
            MermaidTheme::Modern,
        );
        assert!(!bad_mermaid.is_ok());
        let mfb = bad_mermaid.as_fallback().expect("expected mermaid fallback");
        assert_eq!(mfb.kind, RenderKind::Mermaid);
        assert!(!mfb.error_message.is_empty());
    }

    #[test]
    fn rasterizes_math_and_mermaid_to_valid_png() {
        let service = RenderService::default();

        let math_png = service
            .render_math_png("a^2 + b^2 = c^2", MathDisplayMode::Block, &MathStyle::dark_block(), 2.0)
            .expect("math PNG rasterization should succeed");
        assert!(math_png.png_bytes.starts_with(&[0x89, b'P', b'N', b'G']));
        assert!(math_png.pixel_width > 0 && math_png.pixel_height > 0);
        assert!(!math_png.from_cache);

        let math_png_cached = service
            .render_math_png("a^2 + b^2 = c^2", MathDisplayMode::Block, &MathStyle::dark_block(), 2.0)
            .expect("cached math PNG should succeed");
        assert!(math_png_cached.from_cache);
        assert_eq!(math_png_cached.png_bytes, math_png.png_bytes);

        let mermaid_png = service
            .render_mermaid_png("flowchart LR; A[输入] --> B[输出]", MermaidTheme::Dark, 2.0)
            .expect("mermaid PNG rasterization should succeed");
        assert!(mermaid_png.png_bytes.starts_with(&[0x89, b'P', b'N', b'G']));
        assert!(mermaid_png.pixel_width > 0 && mermaid_png.pixel_height > 0);
        assert!(!mermaid_png.from_cache);

        let mermaid_png_cached = service
            .render_mermaid_png("flowchart LR; A[输入] --> B[输出]", MermaidTheme::Dark, 2.0)
            .expect("cached mermaid PNG should succeed");
        assert!(mermaid_png_cached.from_cache);
        assert_eq!(mermaid_png_cached.png_bytes, mermaid_png.png_bytes);
    }

    #[test]
    fn renders_mermaid_with_yaml_frontmatter_and_rejects_unclosed_frontmatter() {
        let service = RenderService::default();

        let with_frontmatter = r#"
%% leading comment
---
title: Architecture Overview
config:
  theme: dark
---
%% comment before header
flowchart TD
    A[Client] --> B[Engine]
"#;
        let svg = service
            .render_mermaid(with_frontmatter, MermaidTheme::Dark)
            .expect("Mermaid diagram with YAML frontmatter should render");
        assert!(svg.svg.contains("<svg"));
        assert!(svg.svg.contains("</svg>"));
        assert!(svg.width > 0.0 && svg.height > 0.0);

        let unclosed_frontmatter = r#"
---
title: Broken
flowchart LR
    A --> B
"#;
        let fallback = service.render_mermaid_or_fallback(unclosed_frontmatter, MermaidTheme::Modern);
        assert!(!fallback.is_ok());
        let fb = fallback.as_fallback().expect("expected fallback on unclosed frontmatter");
        assert!(fb.error_message.contains("unclosed YAML frontmatter"));
    }
}
