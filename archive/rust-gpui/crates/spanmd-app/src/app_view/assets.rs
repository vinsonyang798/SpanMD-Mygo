use std::sync::Arc;

use gpui_kit::{Context, Window};
use spanmd_fs::ResolvedAsset;
use spanmd_render::{MathDisplayMode, MathStyle, MermaidTheme};

use crate::markdown_view::{AssetJob, GraphicState, collect_asset_jobs};

use super::SpanMdApp;

impl SpanMdApp {
    /// Schedule off-thread math, Mermaid, and image rendering/decoding jobs for `tab_idx`.
    ///
    /// When `force_reload_local_images` is `true` (e.g. during external disk hot-reload),
    /// any previously `Ready` `AssetJob::LocalImage` entries are invalidated and re-read from
    /// disk via `WorkspaceFs` so updated local images refresh immediately.
    pub(super) fn schedule_assets_for_tab(
        &mut self,
        tab_idx: usize,
        force_reload_local_images: bool,
        _window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some(tab) = self.tabs.get_mut(tab_idx) else {
            return;
        };

        let jobs = collect_asset_jobs(&tab.doc);
        if jobs.is_empty() {
            return;
        }

        tab.asset_generation += 1;
        let generation = tab.asset_generation;
        let tab_id = tab.id;
        let doc_path = tab.path.clone();

        let mut pending_jobs = Vec::new();
        for job in jobs {
            let is_local_image = matches!(job, AssetJob::LocalImage(_));
            let already_ready = matches!(tab.assets.get(&job), Some(GraphicState::Ready(_)));
            if !already_ready || (force_reload_local_images && is_local_image) {
                tab.assets.insert(job.clone(), GraphicState::Pending);
                pending_jobs.push(job);
            }
        }

        if pending_jobs.is_empty() {
            return;
        }

        let fs = Arc::clone(&self.fs);
        let render_service = self.render_service.clone();
        let graphic_cache = Arc::clone(&self.graphic_cache);

        let task = cx.spawn(async move |this, cx| {
            let results: Vec<(AssetJob, GraphicState)> = cx
                .background_executor()
                .spawn(async move {
                    let mut out = Vec::with_capacity(pending_jobs.len());
                    for job in pending_jobs {
                        let state = match &job {
                            AssetJob::InlineMath(latex) => match render_service.render_math_png(
                                latex,
                                MathDisplayMode::Inline,
                                &MathStyle::dark_inline(),
                                2.0,
                            ) {
                                Ok(png) => match graphic_cache.decode_rendered_png(
                                    &png.png_bytes,
                                    png.logical_width,
                                    png.logical_height,
                                    640.0,
                                ) {
                                    Ok(g) => GraphicState::Ready(g),
                                    Err(e) => GraphicState::Failed(e.to_string()),
                                },
                                Err(e) => GraphicState::Failed(e.to_string()),
                            },
                            AssetJob::BlockMath(latex) => match render_service.render_math_png(
                                latex,
                                MathDisplayMode::Block,
                                &MathStyle::dark_block(),
                                2.0,
                            ) {
                                Ok(png) => match graphic_cache.decode_rendered_png(
                                    &png.png_bytes,
                                    png.logical_width,
                                    png.logical_height,
                                    760.0,
                                ) {
                                    Ok(g) => GraphicState::Ready(g),
                                    Err(e) => GraphicState::Failed(e.to_string()),
                                },
                                Err(e) => GraphicState::Failed(e.to_string()),
                            },
                            AssetJob::Mermaid(source) => match render_service.render_mermaid_png(
                                source,
                                MermaidTheme::Dark,
                                2.0,
                            ) {
                                Ok(png) => match graphic_cache.decode_rendered_png(
                                    &png.png_bytes,
                                    png.logical_width,
                                    png.logical_height,
                                    800.0,
                                ) {
                                    Ok(g) => GraphicState::Ready(g),
                                    Err(e) => GraphicState::Failed(e.to_string()),
                                },
                                Err(e) => GraphicState::Failed(e.to_string()),
                            },
                            AssetJob::LocalImage(raw_url) => {
                                // Handle `data:` image URIs directly even on unsaved/Welcome tabs.
                                let trimmed = raw_url.trim();
                                let trimmed_unwrapped = trimmed
                                    .strip_prefix('<')
                                    .and_then(|s| s.strip_suffix('>'))
                                    .unwrap_or(trimmed);
                                if trimmed_unwrapped.len() >= 5
                                    && trimmed_unwrapped[..5].eq_ignore_ascii_case("data:")
                                {
                                    match graphic_cache.decode_data_uri(trimmed_unwrapped, 760.0) {
                                        Ok(g) => GraphicState::Ready(g),
                                        Err(e) => GraphicState::Failed(e.to_string()),
                                    }
                                } else {
                                    let Some(ref doc_file) = doc_path else {
                                        out.push((
                                            job,
                                            GraphicState::Failed(
                                                "no backing document path for relative image"
                                                    .to_string(),
                                            ),
                                        ));
                                        continue;
                                    };
                                    match fs.resolve_asset(doc_file, raw_url).await {
                                        Ok(ResolvedAsset::DataUri(uri)) => {
                                            match graphic_cache.decode_data_uri(&uri, 760.0) {
                                                Ok(g) => GraphicState::Ready(g),
                                                Err(e) => GraphicState::Failed(e.to_string()),
                                            }
                                        }
                                        Ok(ResolvedAsset::Local(local_path)) => {
                                            let ext = local_path
                                                .extension()
                                                .and_then(|s| s.to_str())
                                                .map(str::to_string);
                                            match fs.read_bytes(&local_path).await {
                                                Ok(bytes) => {
                                                    if force_reload_local_images {
                                                        graphic_cache.invalidate_bytes(&bytes);
                                                    }
                                                    match graphic_cache.decode_asset_bytes(
                                                        &bytes,
                                                        ext.as_deref(),
                                                        760.0,
                                                    ) {
                                                        Ok(g) => GraphicState::Ready(g),
                                                        Err(e) => {
                                                            GraphicState::Failed(e.to_string())
                                                        }
                                                    }
                                                }
                                                Err(e) => GraphicState::Failed(e.to_string()),
                                            }
                                        }
                                        Ok(ResolvedAsset::External(uri)) => GraphicState::Failed(
                                            format!("external image skipped offline: {uri}"),
                                        ),
                                        Err(e) => GraphicState::Failed(e.to_string()),
                                    }
                                }
                            }
                        };
                        out.push((job, state));
                    }
                    out
                })
                .await;

            let _ = this.update(cx, |view, cx| {
                if let Some(tab) = view.tabs.iter_mut().find(|t| t.id == tab_id)
                    && tab.asset_generation == generation
                {
                    for (k, st) in results {
                        tab.assets.insert(k, st);
                    }
                    cx.notify();
                }
            });
        });

        self.tabs[tab_idx]._asset_task = Some(task);
    }
}
