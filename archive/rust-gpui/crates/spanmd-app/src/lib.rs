//! SpanMD GPUI application shell, views, typography, actions, and automation wiring.
//!
//! Architectural Guardrail I3: This crate MUST NOT call `std::fs` directly; all file,
//! directory, asset, and watch operations flow asynchronously through `spanmd_fs::WorkspaceFs`.

pub mod actions;
pub mod app_view;
pub mod bounds;
pub mod clipboard;
pub mod editor_input;
pub mod markdown_view;
pub mod svg_raster;
pub mod theme;
