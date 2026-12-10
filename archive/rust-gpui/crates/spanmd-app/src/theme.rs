use gpui_kit::{Hsla, SharedString, rgb, rgba};

/// Platform-decoupled typography configuration (Invariant I5).
///
/// Views MUST resolve all UI, prose, and monospace font families exclusively
/// through `ThemeTypography` and NEVER hardcode OS-specific font names.
#[derive(Debug, Clone)]
pub struct ThemeTypography {
    pub ui_font: SharedString,
    pub prose_font: SharedString,
    pub mono_font: SharedString,
    pub base_font_size: f32,
    pub code_font_size: f32,
    pub ui_font_size: f32,
}

impl ThemeTypography {
    pub fn platform_default() -> Self {
        #[cfg(target_os = "windows")]
        {
            Self {
                ui_font: SharedString::from("Microsoft YaHei UI"),
                prose_font: SharedString::from("Microsoft YaHei UI"),
                mono_font: SharedString::from("Cascadia Mono"),
                base_font_size: 15.5,
                code_font_size: 13.5,
                ui_font_size: 13.0,
            }
        }
        #[cfg(target_os = "macos")]
        {
            Self {
                ui_font: SharedString::from(".AppleSystemUIFont"),
                prose_font: SharedString::from(".AppleSystemUIFont"),
                mono_font: SharedString::from("Menlo"),
                base_font_size: 15.5,
                code_font_size: 13.5,
                ui_font_size: 13.0,
            }
        }
        #[cfg(not(any(target_os = "windows", target_os = "macos")))]
        {
            Self {
                ui_font: SharedString::from("Noto Sans CJK SC"),
                prose_font: SharedString::from("Noto Sans CJK SC"),
                mono_font: SharedString::from("JetBrains Mono"),
                base_font_size: 15.5,
                code_font_size: 13.5,
                ui_font_size: 13.0,
            }
        }
    }
}

/// Editorial slate-ink dark color palette for high-contrast Markdown reading.
#[derive(Debug, Clone, Copy)]
pub struct ThemePalette {
    pub app_bg: Hsla,
    pub sidebar_bg: Hsla,
    pub panel_bg: Hsla,
    pub elevated_bg: Hsla,
    pub tab_bar_bg: Hsla,
    pub tab_active_bg: Hsla,
    pub statusbar_bg: Hsla,
    pub border: Hsla,
    pub border_subtle: Hsla,
    pub text_primary: Hsla,
    pub text_secondary: Hsla,
    pub text_muted: Hsla,
    pub heading: Hsla,
    pub accent: Hsla,
    pub accent_soft: Hsla,
    pub link: Hsla,
    pub code_bg: Hsla,
    pub inline_code_bg: Hsla,
    pub inline_code_fg: Hsla,
    pub quote_bg: Hsla,
    pub quote_border: Hsla,
    pub table_header_bg: Hsla,
    pub table_stripe_bg: Hsla,
    pub success: Hsla,
    pub warning: Hsla,
    pub error: Hsla,
    pub error_bg: Hsla,
    pub mode_badge_bg: Hsla,
    pub mode_badge_fg: Hsla,
    pub active_block_bg: Hsla,
    pub active_block_border: Hsla,
    pub diagram_bg: Hsla,
    pub editor_selection_bg: Hsla,
    pub editor_active_line_bg: Hsla,
    pub search_match_bg: Hsla,
    pub ime_preedit_bg: Hsla,
}

impl ThemePalette {
    pub fn dark() -> Self {
        Self {
            app_bg: rgb(0x13161c).into(),
            sidebar_bg: rgb(0x181c24).into(),
            panel_bg: rgb(0x1a1f28).into(),
            elevated_bg: rgb(0x212734).into(),
            tab_bar_bg: rgb(0x161a21).into(),
            tab_active_bg: rgb(0x1f2531).into(),
            statusbar_bg: rgb(0x11141a).into(),
            border: rgb(0x2a3140).into(),
            border_subtle: rgb(0x222836).into(),
            text_primary: rgb(0xe4e8f0).into(),
            text_secondary: rgb(0xa7b1c4).into(),
            text_muted: rgb(0x6e788c).into(),
            heading: rgb(0xf4f7fc).into(),
            accent: rgb(0x5b9cf6).into(),
            accent_soft: rgba(0x5b9cf626).into(),
            link: rgb(0x73b3ff).into(),
            code_bg: rgb(0x0f1218).into(),
            inline_code_bg: rgb(0x232938).into(),
            inline_code_fg: rgb(0xf0b67f).into(),
            quote_bg: rgba(0x5b9cf612).into(),
            quote_border: rgb(0x4a7ec7).into(),
            table_header_bg: rgb(0x1e2430).into(),
            table_stripe_bg: rgba(0xffffff06).into(),
            success: rgb(0x56c58a).into(),
            warning: rgb(0xe6b450).into(),
            error: rgb(0xf07178).into(),
            error_bg: rgba(0xf071781e).into(),
            mode_badge_bg: rgba(0x5b9cf630).into(),
            mode_badge_fg: rgb(0x9ac6ff).into(),
            active_block_bg: rgba(0x5b9cf616).into(),
            active_block_border: rgb(0x5b9cf6).into(),
            diagram_bg: rgb(0xf7f9fc).into(),
            editor_selection_bg: rgba(0x5b9cf644).into(),
            editor_active_line_bg: rgba(0xffffff08).into(),
            search_match_bg: rgba(0xe6b45055).into(),
            ime_preedit_bg: rgba(0x5b9cf62e).into(),
        }
    }
}
