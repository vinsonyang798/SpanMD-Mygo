//! Error types and graceful fallback payloads for browserless vector rendering.

use serde::{Deserialize, Serialize};

/// Category of vector render artifact.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RenderKind {
    MathInline,
    MathBlock,
    Mermaid,
}

/// Non-panicking structured error returned by math, Mermaid, or rasterization pipelines.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum RenderError {
    #[error("render input is empty")]
    EmptyInput,
    #[error("LaTeX-to-Typst translation failed for `{source_expr}`: {message}")]
    MathTranslationFailed {
        source_expr: String,
        message: String,
    },
    #[error("Typst compilation failed for `{source_expr}`: {}", diagnostics.join("; "))]
    TypstCompileFailed {
        source_expr: String,
        diagnostics: Vec<String>,
    },
    #[error("Typst compilation produced no pages")]
    TypstEmptyDocument,
    #[error("Mermaid rendering failed: {message}")]
    MermaidRenderFailed { message: String },
    #[error("SVG rasterization failed: {message}")]
    SvgRasterizeFailed { message: String },
}

/// Structured graceful fallback representation when rendering invalid math or diagram syntax.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RenderFallback {
    pub kind: RenderKind,
    pub source: String,
    pub error_message: String,
}

/// Successful SVG vector artifact with intrinsic logical dimensions and content hash.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct RenderedSvg {
    pub svg: String,
    pub width: f32,
    pub height: f32,
    pub content_hash: String,
    pub from_cache: bool,
}

/// Successful rasterized PNG artifact with logical + pixel dimensions and content hash.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct RenderedPng {
    pub png_bytes: Vec<u8>,
    pub pixel_width: u32,
    pub pixel_height: u32,
    pub logical_width: f32,
    pub logical_height: f32,
    pub content_hash: String,
    pub from_cache: bool,
}

/// Unified non-failing render outcome for UI views (either valid SVG or structured error fallback).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub enum RenderOutput {
    Svg(RenderedSvg),
    Fallback(RenderFallback),
}

impl RenderOutput {
    #[must_use]
    pub fn is_ok(&self) -> bool {
        matches!(self, RenderOutput::Svg(_))
    }

    #[must_use]
    pub fn as_svg(&self) -> Option<&RenderedSvg> {
        match self {
            RenderOutput::Svg(svg) => Some(svg),
            RenderOutput::Fallback(_) => None,
        }
    }

    #[must_use]
    pub fn as_fallback(&self) -> Option<&RenderFallback> {
        match self {
            RenderOutput::Fallback(fb) => Some(fb),
            RenderOutput::Svg(_) => None,
        }
    }
}
