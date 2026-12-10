use std::borrow::Cow;

use anyhow::{Context, Result, anyhow};
use image::ImageEncoder;
use image::codecs::png::PngEncoder;

/// Result of reading the OS clipboard on a background thread.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ClipboardPayload {
    /// PNG-encoded bytes captured from clipboard pixel data.
    ImagePng(Vec<u8>),
    /// Plain UTF-8 text from the clipboard.
    Text(String),
    /// Clipboard genuinely contains no supported image or text data.
    Empty,
}

/// Read image pixels (encoded as PNG) or plain text from the OS clipboard.
///
/// Distinguishes genuinely empty clipboard (`Ok(ClipboardPayload::Empty)`) from real
/// clipboard backend failures (`Err(...)`) so the UI can surface errors instead of silently
/// swallowing them.
///
/// MUST be invoked on a background thread (e.g. via `smol::unblock` / `cx.background_executor()`),
/// never on the GPUI UI thread.
pub fn read_system_clipboard_blocking() -> Result<ClipboardPayload> {
    let mut clipboard =
        arboard::Clipboard::new().map_err(|e| anyhow!("clipboard unavailable: {e}"))?;

    let mut last_backend_err: Option<arboard::Error> = None;

    match clipboard.get_image() {
        Ok(img) if img.width > 0 && img.height > 0 => {
            let png = encode_rgba_to_png(img.width as u32, img.height as u32, &img.bytes)?;
            return Ok(ClipboardPayload::ImagePng(png));
        }
        Ok(_) | Err(arboard::Error::ContentNotAvailable) => {}
        Err(err) => last_backend_err = Some(err),
    }

    match clipboard.get_text() {
        Ok(text) if !text.is_empty() => Ok(ClipboardPayload::Text(text)),
        Ok(_) | Err(arboard::Error::ContentNotAvailable) => Ok(ClipboardPayload::Empty),
        Err(err) => {
            let reported = last_backend_err.unwrap_or(err);
            Err(anyhow!("clipboard read failed: {reported}"))
        }
    }
}

/// Write plain UTF-8 text to the OS clipboard (blocking — run on background executor).
pub fn write_system_clipboard_text_blocking(text: &str) -> Result<()> {
    let mut clipboard =
        arboard::Clipboard::new().map_err(|e| anyhow!("clipboard unavailable: {e}"))?;
    clipboard
        .set_text(Cow::Borrowed(text))
        .map_err(|e| anyhow!("failed to write clipboard text: {e}"))
}

/// Encode raw RGBA8 pixel data into PNG bytes.
pub fn encode_rgba_to_png(width: u32, height: u32, rgba: &[u8]) -> Result<Vec<u8>> {
    let expected = (width as usize)
        .checked_mul(height as usize)
        .and_then(|px| px.checked_mul(4))
        .ok_or_else(|| anyhow!("clipboard image dimensions overflow ({width}x{height})"))?;
    if rgba.len() != expected {
        return Err(anyhow!(
            "clipboard RGBA length mismatch: got {}, expected {expected}",
            rgba.len()
        ));
    }

    let mut out = Vec::new();
    let encoder = PngEncoder::new(&mut out);
    encoder
        .write_image(rgba, width, height, image::ExtendedColorType::Rgba8)
        .context("encoding clipboard RGBA pixels as PNG")?;
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn encodes_rgba_pixels_to_valid_png() {
        let rgba = [
            255, 0, 0, 255, // red
            0, 255, 0, 255, // green
            0, 0, 255, 255, // blue
            255, 255, 0, 255, // yellow
        ];
        let png = encode_rgba_to_png(2, 2, &rgba).expect("PNG encoding should succeed");
        assert!(png.starts_with(&[0x89, b'P', b'N', b'G', 0x0d, 0x0a, 0x1a, 0x0a]));

        let decoded = image::load_from_memory(&png).expect("PNG should decode cleanly");
        assert_eq!(decoded.width(), 2);
        assert_eq!(decoded.height(), 2);
    }
}
