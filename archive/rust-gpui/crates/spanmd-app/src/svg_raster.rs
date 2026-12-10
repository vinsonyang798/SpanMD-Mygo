use anyhow::{Context, Result, anyhow};
use gpui_kit::RenderImage;
use image::{Frame, RgbaImage};
use parking_lot::Mutex;
use std::collections::HashMap;
use std::sync::Arc;

/// Rasterized image together with its logical display dimensions (in logical pixels).
#[derive(Clone)]
pub struct RasterizedGraphic {
    pub image: Arc<RenderImage>,
    pub logical_width: f32,
    pub logical_height: f32,
}

/// Thread-safe cache of decoded `RenderImage`s keyed by content hash.
#[derive(Default)]
pub struct GraphicCache {
    cache: Mutex<HashMap<[u8; 32], RasterizedGraphic>>,
}

impl GraphicCache {
    pub fn new() -> Arc<Self> {
        Arc::new(Self::default())
    }

    /// Decode a HiDPI PNG produced by `spanmd-render` into a GPUI BGRA `RenderImage`,
    /// preserving the logical display dimensions computed by the renderer.
    pub fn decode_rendered_png(
        &self,
        png_bytes: &[u8],
        logical_width: f32,
        logical_height: f32,
        max_logical_width: f32,
    ) -> Result<RasterizedGraphic> {
        let key = *blake3::hash(png_bytes).as_bytes();
        if let Some(cached) = self.cache.lock().get(&key).cloned() {
            return Ok(cached);
        }

        let decoded = image::load_from_memory_with_format(png_bytes, image::ImageFormat::Png)
            .context("decoding rendered PNG")?;
        let rgba = decoded.into_rgba8();
        let (pw, ph) = rgba.dimensions();
        let graphic = rgba_to_bgra_render_graphic(
            rgba.into_raw(),
            pw,
            ph,
            logical_width,
            logical_height,
            max_logical_width,
        )?;

        self.insert(key, graphic.clone());
        Ok(graphic)
    }

    /// Decode image asset bytes (PNG, JPEG, WebP, GIF, BMP, SVG) from local disk or `data:` URIs.
    pub fn decode_asset_bytes(
        &self,
        bytes: &[u8],
        ext_or_mime_hint: Option<&str>,
        max_logical_width: f32,
    ) -> Result<RasterizedGraphic> {
        let key = *blake3::hash(bytes).as_bytes();
        if let Some(cached) = self.cache.lock().get(&key).cloned() {
            return Ok(cached);
        }

        let is_svg = ext_or_mime_hint
            .map(|hint| {
                let lower = hint.to_ascii_lowercase();
                lower == "svg" || lower.contains("svg")
            })
            .unwrap_or(false)
            || bytes
                .get(..bytes.len().min(512))
                .and_then(|head| std::str::from_utf8(head).ok())
                .map(|s| s.contains("<svg"))
                .unwrap_or(false);

        let graphic = if is_svg {
            let xml = std::str::from_utf8(bytes).context("SVG asset is not valid UTF-8")?;
            let raster = spanmd_render::rasterize_svg_rgba(xml, 2.0)
                .map_err(|e| anyhow!("SVG rasterization failed: {e}"))?;
            rgba_to_bgra_render_graphic(
                raster.rgba,
                raster.width,
                raster.height,
                raster.width as f32 / 2.0,
                raster.height as f32 / 2.0,
                max_logical_width,
            )?
        } else {
            let decoded = image::load_from_memory(bytes).context("decoding local image asset")?;
            let rgba = decoded.into_rgba8();
            let (w, h) = rgba.dimensions();
            rgba_to_bgra_render_graphic(
                rgba.into_raw(),
                w,
                h,
                w as f32,
                h as f32,
                max_logical_width,
            )?
        };

        self.insert(key, graphic.clone());
        Ok(graphic)
    }

    /// Evict cached entry for specific bytes (used when refreshing modified local images).
    pub fn invalidate_bytes(&self, bytes: &[u8]) {
        let key = *blake3::hash(bytes).as_bytes();
        self.cache.lock().remove(&key);
    }

    /// Decode an RFC 2397 `data:[<mediatype>][;base64],<data>` image URI into a BGRA `RenderImage`.
    pub fn decode_data_uri(&self, uri: &str, max_logical_width: f32) -> Result<RasterizedGraphic> {
        let (mime, bytes) = parse_data_uri(uri)?;
        self.decode_asset_bytes(&bytes, mime.as_deref(), max_logical_width)
    }

    fn insert(&self, key: [u8; 32], graphic: RasterizedGraphic) {
        let mut cache = self.cache.lock();
        if cache.len() >= 256 {
            cache.clear();
        }
        cache.insert(key, graphic);
    }
}

/// Parse an RFC 2397 `data:[<mediatype>][;base64],<data>` URI into `(mime_type, decoded_bytes)`.
pub fn parse_data_uri(uri: &str) -> Result<(Option<String>, Vec<u8>)> {
    let trimmed = uri.trim();
    let rest = trimmed
        .strip_prefix("data:")
        .or_else(|| trimmed.strip_prefix("DATA:"))
        .or_else(|| {
            if trimmed.len() >= 5 && trimmed[..5].eq_ignore_ascii_case("data:") {
                Some(&trimmed[5..])
            } else {
                None
            }
        })
        .ok_or_else(|| anyhow!("invalid data URI (missing 'data:' scheme)"))?;

    let (meta, payload) = rest
        .split_once(',')
        .ok_or_else(|| anyhow!("invalid data URI (missing ',' separator)"))?;

    let mut is_base64 = false;
    let mut mime: Option<String> = None;
    for (idx, part) in meta.split(';').enumerate() {
        let part = part.trim();
        if part.eq_ignore_ascii_case("base64") {
            is_base64 = true;
        } else if idx == 0 && !part.is_empty() {
            mime = Some(part.to_string());
        }
    }

    let bytes = if is_base64 {
        decode_base64(payload)?
    } else {
        percent_decode(payload)
    };

    Ok((mime, bytes))
}

pub fn decode_base64(input: &str) -> Result<Vec<u8>> {
    let mut out = Vec::with_capacity((input.len() * 3) / 4);
    let mut buf: u32 = 0;
    let mut bits: u8 = 0;

    for b in input.bytes() {
        if b.is_ascii_whitespace() {
            continue;
        }
        if b == b'=' {
            break;
        }
        let val = match b {
            b'A'..=b'Z' => b - b'A',
            b'a'..=b'z' => b - b'a' + 26,
            b'0'..=b'9' => b - b'0' + 52,
            b'+' | b'-' => 62,
            b'/' | b'_' => 63,
            _ => return Err(anyhow!("invalid base64 byte: 0x{b:02x}")),
        };
        buf = (buf << 6) | u32::from(val);
        bits += 6;
        if bits >= 8 {
            bits -= 8;
            out.push(((buf >> bits) & 0xff) as u8);
        }
    }
    Ok(out)
}

fn percent_decode(input: &str) -> Vec<u8> {
    let bytes = input.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%'
            && i + 2 < bytes.len()
            && let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2]))
        {
            out.push((hi << 4) | lo);
            i += 3;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }
    out
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

/// Shared RGBA -> BGRA swizzle, max-width fit-ratio computation, and GPUI `RenderImage` wrapping.
fn rgba_to_bgra_render_graphic(
    mut rgba_bytes: Vec<u8>,
    pixel_width: u32,
    pixel_height: u32,
    logical_width: f32,
    logical_height: f32,
    max_logical_width: f32,
) -> Result<RasterizedGraphic> {
    // GPUI RenderImage expects BGRA pixel layout.
    for px in rgba_bytes.as_chunks_mut::<4>().0 {
        px.swap(0, 2);
    }

    let img_buf = RgbaImage::from_raw(pixel_width, pixel_height, rgba_bytes)
        .ok_or_else(|| anyhow!("invalid image buffer dimensions ({pixel_width}x{pixel_height})"))?;

    let raw_w = logical_width.max(1.0);
    let raw_h = logical_height.max(1.0);
    let fit_ratio = if max_logical_width > 0.0 && raw_w > max_logical_width {
        max_logical_width / raw_w
    } else {
        1.0
    };

    Ok(RasterizedGraphic {
        image: Arc::new(RenderImage::new(vec![Frame::new(img_buf)])),
        logical_width: (raw_w * fit_ratio).max(1.0),
        logical_height: (raw_h * fit_ratio).max(1.0),
    })
}
