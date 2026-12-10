//! Thread-safe content-hash LRU cache (`RenderService`) for off-thread background rendering.

use crate::error::{RenderError, RenderFallback, RenderKind, RenderOutput, RenderedPng, RenderedSvg};
use crate::math::{MathDisplayMode, MathStyle, render_math_svg};
use crate::mermaid::{MermaidTheme, render_mermaid_svg};
use crate::raster::rasterize_svg_png;
use lru::LruCache;
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use std::num::NonZeroUsize;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};

/// Default maximum number of cached SVG / PNG artifacts in [`RenderService`].
pub const DEFAULT_CACHE_CAPACITY: usize = 256;

/// Observable cache counters for diagnostics and tests.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default, Serialize, Deserialize)]
pub struct CacheStats {
    pub hits: u64,
    pub misses: u64,
    pub entries: usize,
    pub capacity: usize,
}

#[derive(Debug, Clone)]
struct CachedSvgEntry {
    svg: String,
    width: f32,
    height: f32,
    content_hash: String,
}

#[derive(Debug, Clone)]
struct CachedPngEntry {
    png_bytes: Vec<u8>,
    pixel_width: u32,
    pixel_height: u32,
    logical_width: f32,
    logical_height: f32,
    content_hash: String,
}

struct RenderServiceInner {
    svg_cache: Mutex<LruCache<[u8; 32], CachedSvgEntry>>,
    png_cache: Mutex<LruCache<[u8; 32], CachedPngEntry>>,
    capacity: usize,
    hits: AtomicU64,
    misses: AtomicU64,
}

/// Thread-safe, cheaply cloneable browserless vector rendering service with content-hash LRU caching.
///
/// Designed to be cloned into GPUI `cx.background_executor()` tasks so scrolling or unrelated edits
/// never re-compile unchanged formulas or Mermaid diagrams.
#[derive(Clone)]
pub struct RenderService {
    inner: Arc<RenderServiceInner>,
}

impl Default for RenderService {
    fn default() -> Self {
        Self::new(DEFAULT_CACHE_CAPACITY)
    }
}

impl RenderService {
    /// Create a new `RenderService` with the given LRU entry capacity (clamped to `>= 1`).
    #[must_use]
    pub fn new(capacity: usize) -> Self {
        let cap = NonZeroUsize::new(capacity.max(1)).expect("capacity >= 1");
        Self {
            inner: Arc::new(RenderServiceInner {
                svg_cache: Mutex::new(LruCache::new(cap)),
                png_cache: Mutex::new(LruCache::new(cap)),
                capacity: cap.get(),
                hits: AtomicU64::new(0),
                misses: AtomicU64::new(0),
            }),
        }
    }

    /// Compute the deterministic Blake3 cache key for a math formula request.
    #[must_use]
    pub fn math_cache_key(latex: &str, mode: MathDisplayMode, style: &MathStyle) -> [u8; 32] {
        let mut hasher = blake3::Hasher::new();
        hasher.update(b"spanmd:math:v1:");
        hasher.update(mode.as_str().as_bytes());
        hasher.update(b":");
        hasher.update(&style.font_size_pt.to_bits().to_le_bytes());
        hasher.update(&style.padding_pt.to_bits().to_le_bytes());
        hasher.update(style.color_hex.trim().as_bytes());
        hasher.update(b":");
        hasher.update(latex.trim().as_bytes());
        *hasher.finalize().as_bytes()
    }

    /// Compute the deterministic Blake3 cache key for a Mermaid diagram request.
    #[must_use]
    pub fn mermaid_cache_key(source: &str, theme: MermaidTheme) -> [u8; 32] {
        let mut hasher = blake3::Hasher::new();
        hasher.update(b"spanmd:mermaid:v1:");
        hasher.update(theme.as_str().as_bytes());
        hasher.update(b":");
        hasher.update(source.trim().as_bytes());
        *hasher.finalize().as_bytes()
    }

    /// Render a LaTeX math expression to SVG, returning a cached copy on repeated identical requests.
    pub fn render_math(
        &self,
        latex: &str,
        mode: MathDisplayMode,
        style: &MathStyle,
    ) -> Result<RenderedSvg, RenderError> {
        let key = Self::math_cache_key(latex, mode, style);
        if let Some(hit) = self.get_svg_cached(&key) {
            return Ok(hit);
        }

        self.inner.misses.fetch_add(1, Ordering::Relaxed);
        let hash_hex = blake3::Hash::from_bytes(key).to_hex().to_string();
        let rendered = render_math_svg(latex, mode, style, hash_hex)?;
        self.insert_svg_cached(key, &rendered);
        Ok(rendered)
    }

    /// Render a LaTeX math expression, converting errors into a structured [`RenderFallback`]
    /// instead of failing.
    #[must_use]
    pub fn render_math_or_fallback(
        &self,
        latex: &str,
        mode: MathDisplayMode,
        style: &MathStyle,
    ) -> RenderOutput {
        match self.render_math(latex, mode, style) {
            Ok(svg) => RenderOutput::Svg(svg),
            Err(err) => RenderOutput::Fallback(RenderFallback {
                kind: match mode {
                    MathDisplayMode::Inline => RenderKind::MathInline,
                    MathDisplayMode::Block => RenderKind::MathBlock,
                },
                source: latex.to_string(),
                error_message: err.to_string(),
            }),
        }
    }

    /// Render a Mermaid diagram to SVG, returning a cached copy on repeated identical requests.
    pub fn render_mermaid(
        &self,
        source: &str,
        theme: MermaidTheme,
    ) -> Result<RenderedSvg, RenderError> {
        let key = Self::mermaid_cache_key(source, theme);
        if let Some(hit) = self.get_svg_cached(&key) {
            return Ok(hit);
        }

        self.inner.misses.fetch_add(1, Ordering::Relaxed);
        let hash_hex = blake3::Hash::from_bytes(key).to_hex().to_string();
        let rendered = render_mermaid_svg(source, theme, hash_hex)?;
        self.insert_svg_cached(key, &rendered);
        Ok(rendered)
    }

    /// Render a Mermaid diagram, converting errors into a structured [`RenderFallback`]
    /// instead of failing.
    #[must_use]
    pub fn render_mermaid_or_fallback(
        &self,
        source: &str,
        theme: MermaidTheme,
    ) -> RenderOutput {
        match self.render_mermaid(source, theme) {
            Ok(svg) => RenderOutput::Svg(svg),
            Err(err) => RenderOutput::Fallback(RenderFallback {
                kind: RenderKind::Mermaid,
                source: source.to_string(),
                error_message: err.to_string(),
            }),
        }
    }

    /// Render a LaTeX math expression and rasterize to a cached PNG buffer at `scale` (e.g. `2.0`).
    pub fn render_math_png(
        &self,
        latex: &str,
        mode: MathDisplayMode,
        style: &MathStyle,
        scale: f32,
    ) -> Result<RenderedPng, RenderError> {
        let svg_key = Self::math_cache_key(latex, mode, style);
        self.render_cached_png(&svg_key, scale, || self.render_math(latex, mode, style))
    }

    /// Render a Mermaid diagram and rasterize to a cached PNG buffer at `scale` (e.g. `2.0`).
    pub fn render_mermaid_png(
        &self,
        source: &str,
        theme: MermaidTheme,
        scale: f32,
    ) -> Result<RenderedPng, RenderError> {
        let svg_key = Self::mermaid_cache_key(source, theme);
        self.render_cached_png(&svg_key, scale, || self.render_mermaid(source, theme))
    }

    fn render_cached_png<F>(
        &self,
        svg_key: &[u8; 32],
        scale: f32,
        render_svg: F,
    ) -> Result<RenderedPng, RenderError>
    where
        F: FnOnce() -> Result<RenderedSvg, RenderError>,
    {
        let png_key = derive_png_key(svg_key, scale);
        if let Some(hit) = self.get_png_cached(&png_key) {
            return Ok(hit);
        }

        let svg = render_svg()?;
        let (png_bytes, pixel_width, pixel_height) = rasterize_svg_png(&svg.svg, scale)?;
        let result = RenderedPng {
            png_bytes,
            pixel_width,
            pixel_height,
            logical_width: svg.width,
            logical_height: svg.height,
            content_hash: blake3::Hash::from_bytes(png_key).to_hex().to_string(),
            from_cache: false,
        };
        self.insert_png_cached(png_key, &result);
        Ok(result)
    }

    /// Current SVG cache statistics.
    #[must_use]
    pub fn stats(&self) -> CacheStats {
        let entries = self.inner.svg_cache.lock().len();
        CacheStats {
            hits: self.inner.hits.load(Ordering::Relaxed),
            misses: self.inner.misses.load(Ordering::Relaxed),
            entries,
            capacity: self.inner.capacity,
        }
    }

    /// Clear all cached SVG and PNG entries and reset hit/miss counters.
    pub fn clear(&self) {
        self.inner.svg_cache.lock().clear();
        self.inner.png_cache.lock().clear();
        self.inner.hits.store(0, Ordering::Relaxed);
        self.inner.misses.store(0, Ordering::Relaxed);
    }

    fn get_svg_cached(&self, key: &[u8; 32]) -> Option<RenderedSvg> {
        let mut cache = self.inner.svg_cache.lock();
        let entry = cache.get(key)?;
        self.inner.hits.fetch_add(1, Ordering::Relaxed);
        Some(RenderedSvg {
            svg: entry.svg.clone(),
            width: entry.width,
            height: entry.height,
            content_hash: entry.content_hash.clone(),
            from_cache: true,
        })
    }

    fn insert_svg_cached(&self, key: [u8; 32], item: &RenderedSvg) {
        let mut cache = self.inner.svg_cache.lock();
        cache.put(
            key,
            CachedSvgEntry {
                svg: item.svg.clone(),
                width: item.width,
                height: item.height,
                content_hash: item.content_hash.clone(),
            },
        );
    }

    fn get_png_cached(&self, key: &[u8; 32]) -> Option<RenderedPng> {
        let mut cache = self.inner.png_cache.lock();
        let entry = cache.get(key)?;
        self.inner.hits.fetch_add(1, Ordering::Relaxed);
        Some(RenderedPng {
            png_bytes: entry.png_bytes.clone(),
            pixel_width: entry.pixel_width,
            pixel_height: entry.pixel_height,
            logical_width: entry.logical_width,
            logical_height: entry.logical_height,
            content_hash: entry.content_hash.clone(),
            from_cache: true,
        })
    }

    fn insert_png_cached(&self, key: [u8; 32], item: &RenderedPng) {
        let mut cache = self.inner.png_cache.lock();
        cache.put(
            key,
            CachedPngEntry {
                png_bytes: item.png_bytes.clone(),
                pixel_width: item.pixel_width,
                pixel_height: item.pixel_height,
                logical_width: item.logical_width,
                logical_height: item.logical_height,
                content_hash: item.content_hash.clone(),
            },
        );
    }
}

fn derive_png_key(svg_key: &[u8; 32], scale: f32) -> [u8; 32] {
    let mut hasher = blake3::Hasher::new();
    hasher.update(b"spanmd:png:v1:");
    hasher.update(svg_key);
    hasher.update(&scale.clamp(0.5, 4.0).to_bits().to_le_bytes());
    *hasher.finalize().as_bytes()
}
