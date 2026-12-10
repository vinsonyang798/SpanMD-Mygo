//! Pure-Rust SVG-to-RGBA/PNG rasterizer powered by `usvg` + `resvg` + `image`.
//!
//! Useful for rendering complex SVGs (e.g. Mermaid diagrams containing `<text>` elements
//! or Typst math SVGs) directly into GPUI image buffers at crisp HiDPI resolution.

use crate::error::RenderError;
use image::ImageEncoder;
use resvg::tiny_skia::Pixmap;
use std::sync::{Arc, LazyLock};

static FONT_DB: LazyLock<Arc<usvg::fontdb::Database>> = LazyLock::new(|| {
    let mut db = usvg::fontdb::Database::new();
    // Always load Typst's bundled fonts first for deterministic offline math/serif/mono coverage.
    for font_bytes in typst_assets::fonts() {
        db.load_font_data(font_bytes.to_vec());
    }
    // Load OS fonts so Mermaid diagram labels (including CJK) resolve cleanly on Linux & Windows.
    db.load_system_fonts();
    Arc::new(db)
});

/// Rasterized RGBA8 pixel buffer ready for GPU texture upload.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RasterizedImage {
    pub width: u32,
    pub height: u32,
    /// Premultiplied-unpacked RGBA8 pixels (`width * height * 4` bytes).
    pub rgba: Vec<u8>,
}

/// Rasterize an SVG document into an RGBA8 pixel buffer at `scale` (clamped to `0.5..=4.0`).
pub fn rasterize_svg_rgba(svg: &str, scale: f32) -> Result<RasterizedImage, RenderError> {
    if svg.trim().is_empty() {
        return Err(RenderError::EmptyInput);
    }
    let scale = scale.clamp(0.5, 4.0);
    let options = usvg::Options {
        fontdb: Arc::clone(&FONT_DB),
        ..usvg::Options::default()
    };

    let tree = usvg::Tree::from_str(svg, &options).map_err(|err| RenderError::SvgRasterizeFailed {
        message: format!("usvg parse error: {err}"),
    })?;

    let size = tree.size();
    let width = ((size.width() * scale).ceil() as u32).clamp(1, 4096);
    let height = ((size.height() * scale).ceil() as u32).clamp(1, 4096);

    let mut pixmap = Pixmap::new(width, height).ok_or_else(|| RenderError::SvgRasterizeFailed {
        message: format!("failed to allocate {width}x{height} pixmap"),
    })?;

    let sx = width as f32 / size.width().max(1.0);
    let sy = height as f32 / size.height().max(1.0);
    let transform = resvg::tiny_skia::Transform::from_scale(sx, sy);

    resvg::render(&tree, transform, &mut pixmap.as_mut());

    // Convert premultiplied RGBA from tiny-skia to straight RGBA8.
    let mut rgba = Vec::with_capacity((width * height * 4) as usize);
    for px in pixmap.pixels() {
        let c = px.demultiply();
        rgba.push(c.red());
        rgba.push(c.green());
        rgba.push(c.blue());
        rgba.push(c.alpha());
    }

    Ok(RasterizedImage {
        width,
        height,
        rgba,
    })
}

/// Rasterize an SVG document directly into PNG-encoded bytes at `scale`.
pub fn rasterize_svg_png(svg: &str, scale: f32) -> Result<(Vec<u8>, u32, u32), RenderError> {
    let img = rasterize_svg_rgba(svg, scale)?;
    let mut png_bytes = Vec::new();
    let encoder = image::codecs::png::PngEncoder::new(&mut png_bytes);
    encoder
        .write_image(
            &img.rgba,
            img.width,
            img.height,
            image::ExtendedColorType::Rgba8,
        )
        .map_err(|err| RenderError::SvgRasterizeFailed {
            message: format!("PNG encode error: {err}"),
        })?;
    Ok((png_bytes, img.width, img.height))
}
