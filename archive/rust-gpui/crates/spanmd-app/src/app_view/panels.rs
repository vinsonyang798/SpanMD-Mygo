use std::path::Path;

use gpui_kit::{
    AnyElement, Context, FontWeight, InteractiveElement, IntoElement, MouseButton, ParentElement,
    SharedString, StatefulInteractiveElement, Styled, Window, div, px,
};
use spanmd_automation::semantic_ids;
use spanmd_core::{EditorMode, LivePreviewState};
use spanmd_fs::DirEntry;

use crate::actions::{
    CloseSearch, FindInDocument, FindNextMatch, FindPrevMatch, OpenFile, ToggleOutline,
    ToggleSidebar, ToggleSplitPane,
};
use crate::bounds::track_bounds;
use crate::editor_input::{EditorCanvasConfig, EditorCanvasElement};
use crate::markdown_view::{PaneScrollHandles, RenderCtx, render_block, render_editor_surface};

use super::SpanMdApp;

impl SpanMdApp {
    pub(super) fn render_tabs_bar(&self, cx: &mut Context<Self>) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;

        let mut tab_strip = div()
            .flex()
            .flex_row()
            .items_center()
            .gap(px(4.0))
            .flex_1()
            .overflow_hidden();

        for (idx, tab) in self.tabs.iter().enumerate() {
            let is_active = idx == self.active_tab;
            let label = if tab.buffer.is_dirty() {
                format!("{}*", tab.title)
            } else {
                tab.title.clone()
            };
            let tab_el = div()
                .id(SharedString::from(format!("tab-item-{idx}")))
                .px(px(12.0))
                .py(px(6.0))
                .rounded(px(5.0))
                .cursor_pointer()
                .bg(if is_active {
                    palette.tab_active_bg
                } else {
                    palette.tab_bar_bg
                })
                .border_1()
                .border_color(if is_active {
                    palette.border
                } else {
                    palette.tab_bar_bg
                })
                .text_color(if is_active {
                    palette.heading
                } else {
                    palette.text_secondary
                })
                .text_size(px(typography.ui_font_size))
                .on_click(cx.listener(move |this, _, window, cx| {
                    this.active_tab = idx;
                    this.recompute_search_matches();
                    this.sync_window_title_and_snapshot(window);
                    cx.notify();
                }))
                .child(label);

            tab_strip = tab_strip.child(track_bounds(
                format!("tabs.item.{idx}"),
                "tab",
                &self.automation,
                tab_el,
            ));
        }

        let mode_badge = track_bounds(
            semantic_ids::EDITOR_MODE_BADGE,
            "button",
            &self.automation,
            div()
                .id("editor-mode-badge")
                .px(px(10.0))
                .py(px(4.0))
                .rounded(px(5.0))
                .cursor_pointer()
                .bg(palette.mode_badge_bg)
                .border_1()
                .border_color(palette.accent)
                .text_color(palette.mode_badge_fg)
                .text_size(px(12.0))
                .font_family(typography.mono_font.clone())
                .on_click(cx.listener(|this, _, window, cx| {
                    let next = this.editor_mode.next_mode();
                    this.set_mode(next, window, cx);
                }))
                .child(self.editor_mode.display_label()),
        );

        let sidebar_btn = track_bounds(
            "toolbar.toggle_sidebar",
            "button",
            &self.automation,
            div()
                .id("toggle-sidebar-btn")
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(if self.sidebar_visible {
                    palette.accent_soft
                } else {
                    palette.elevated_bg
                })
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_toggle_sidebar(&ToggleSidebar, window, cx);
                }))
                .child("Files"),
        );

        let open_btn = track_bounds(
            "toolbar.open_file",
            "button",
            &self.automation,
            div()
                .id("open-file-btn")
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(palette.elevated_bg)
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_open_file(&OpenFile, window, cx);
                }))
                .child("Open"),
        );

        let search_btn = track_bounds(
            "toolbar.search",
            "button",
            &self.automation,
            div()
                .id("search-doc-btn")
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(if self.search_open {
                    palette.accent_soft
                } else {
                    palette.elevated_bg
                })
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_find_in_document(&FindInDocument, window, cx);
                }))
                .child("Find"),
        );

        let split_btn = track_bounds(
            "toolbar.toggle_split",
            "button",
            &self.automation,
            div()
                .id("toggle-split-btn")
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(if self.split_tab.is_some() {
                    palette.accent_soft
                } else {
                    palette.elevated_bg
                })
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_toggle_split_pane(&ToggleSplitPane, window, cx);
                }))
                .child(if self.split_tab.is_some() {
                    "Unsplit"
                } else {
                    "Split Pane"
                }),
        );

        let outline_btn = track_bounds(
            "toolbar.toggle_outline",
            "button",
            &self.automation,
            div()
                .id("toggle-outline-btn")
                .px(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(if self.outline_visible {
                    palette.accent_soft
                } else {
                    palette.elevated_bg
                })
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_toggle_outline(&ToggleOutline, window, cx);
                }))
                .child("Outline"),
        );

        let bar = div()
            .w_full()
            .h(px(40.0))
            .flex_shrink_0()
            .px(px(10.0))
            .bg(palette.tab_bar_bg)
            .border_b_1()
            .border_color(palette.border)
            .font_family(typography.ui_font.clone())
            .flex()
            .flex_row()
            .items_center()
            .gap(px(6.0))
            .child(sidebar_btn)
            .child(open_btn)
            .child(tab_strip)
            .child(search_btn)
            .child(split_btn)
            .child(outline_btn)
            .child(mode_badge);

        track_bounds(semantic_ids::TABS_BAR, "tablist", &self.automation, bar).into_any_element()
    }

    pub(super) fn render_search_bar(&self, cx: &mut Context<Self>) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;

        let count_text = if self.search_query.is_empty() {
            "Type to search (Esc to close)".to_string()
        } else if self.search_matches.is_empty() {
            "0 matches".to_string()
        } else {
            format!(
                "{} / {}",
                self.active_search_match + 1,
                self.search_matches.len()
            )
        };

        let query_display = if self.search_query.is_empty() {
            div()
                .text_color(palette.text_muted)
                .child("Search in document...")
        } else {
            div()
                .text_color(palette.heading)
                .child(self.search_query.clone())
        };

        let prev_btn = track_bounds(
            "search.prev",
            "button",
            &self.automation,
            div()
                .id("search-prev-btn")
                .px(px(8.0))
                .py(px(3.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(palette.elevated_bg)
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_find_prev_match(&FindPrevMatch, window, cx);
                }))
                .child("Prev"),
        );

        let next_btn = track_bounds(
            "search.next",
            "button",
            &self.automation,
            div()
                .id("search-next-btn")
                .px(px(8.0))
                .py(px(3.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(palette.elevated_bg)
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_find_next_match(&FindNextMatch, window, cx);
                }))
                .child("Next"),
        );

        let close_btn = track_bounds(
            "search.close",
            "button",
            &self.automation,
            div()
                .id("search-close-btn")
                .px(px(8.0))
                .py(px(3.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(palette.elevated_bg)
                .text_color(palette.text_secondary)
                .text_size(px(12.0))
                .on_click(cx.listener(|this, _, window, cx| {
                    this.on_close_search(&CloseSearch, window, cx);
                }))
                .child("Close"),
        );

        let bar = div()
            .w_full()
            .h(px(36.0))
            .flex_shrink_0()
            .px(px(12.0))
            .bg(palette.panel_bg)
            .border_b_1()
            .border_color(palette.border)
            .font_family(typography.ui_font.clone())
            .flex()
            .flex_row()
            .items_center()
            .gap(px(8.0))
            .child(
                div()
                    .text_size(px(11.5))
                    .font_weight(FontWeight::SEMIBOLD)
                    .text_color(palette.accent)
                    .child("FIND"),
            )
            .child(
                div()
                    .flex_1()
                    .max_w(px(360.0))
                    .px(px(10.0))
                    .py(px(4.0))
                    .rounded(px(4.0))
                    .bg(palette.code_bg)
                    .border_1()
                    .border_color(palette.accent)
                    .font_family(typography.mono_font.clone())
                    .text_size(px(12.5))
                    .child(query_display),
            )
            .child(
                div()
                    .text_size(px(12.0))
                    .font_family(typography.mono_font.clone())
                    .text_color(palette.text_secondary)
                    .child(count_text),
            )
            .child(prev_btn)
            .child(next_btn)
            .child(close_btn);

        track_bounds("search.bar", "search", &self.automation, bar).into_any_element()
    }

    pub(super) fn render_sidebar(&self, cx: &mut Context<Self>) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;

        let root_name = self
            .workspace_root
            .as_ref()
            .and_then(|p| p.file_name())
            .map(|n| n.to_string_lossy().into_owned())
            .unwrap_or_else(|| "Workspace".to_string());

        let active_path = self.tabs.get(self.active_tab).and_then(|t| t.path.clone());

        let mut tree_list = div()
            .id("sidebar-tree-scroll")
            .flex_1()
            .overflow_y_scroll()
            .px(px(8.0))
            .py(px(6.0))
            .flex()
            .flex_col()
            .gap(px(2.0));

        if self.dir_entries.is_empty() {
            tree_list = tree_list.child(
                div()
                    .px(px(8.0))
                    .py(px(6.0))
                    .text_size(px(12.0))
                    .text_color(palette.text_muted)
                    .child("No workspace folder opened."),
            );
        } else {
            let mut item_counter = 0usize;
            for entry in &self.dir_entries {
                tree_list = self.append_dir_entry(
                    tree_list,
                    entry,
                    0,
                    active_path.as_deref(),
                    &mut item_counter,
                    cx,
                );
            }
        }

        let panel = div()
            .w(px(230.0))
            .h_full()
            .flex_shrink_0()
            .bg(palette.sidebar_bg)
            .border_r_1()
            .border_color(palette.border)
            .font_family(typography.ui_font.clone())
            .flex()
            .flex_col()
            .child(
                div()
                    .px(px(12.0))
                    .py(px(8.0))
                    .border_b_1()
                    .border_color(palette.border_subtle)
                    .text_size(px(11.5))
                    .text_color(palette.text_muted)
                    .child(format!("FILES • {root_name}")),
            )
            .child(tree_list);

        track_bounds(
            semantic_ids::WORKSPACE_SIDEBAR,
            "panel",
            &self.automation,
            panel,
        )
        .into_any_element()
    }

    fn append_dir_entry(
        &self,
        mut parent: gpui_kit::Stateful<gpui_kit::Div>,
        entry: &DirEntry,
        depth: usize,
        active_path: Option<&Path>,
        counter: &mut usize,
        cx: &mut Context<Self>,
    ) -> gpui_kit::Stateful<gpui_kit::Div> {
        let palette = self.palette;
        let idx = *counter;
        *counter += 1;

        let indent = 8.0 + (depth as f32 * 14.0);
        let entry_path = entry.path.clone();

        if entry.is_dir {
            let expanded = self.expanded_dirs.contains(&entry_path);
            let chevron = if expanded { "▾" } else { "▸" };
            let label = format!("{chevron} {}", entry.name);
            let click_path = entry_path.clone();

            let row = div()
                .id(SharedString::from(format!("sidebar-dir-{idx}")))
                .pl(px(indent))
                .pr(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .text_size(px(self.typography.ui_font_size))
                .text_color(palette.text_secondary)
                .on_click(cx.listener(move |this, _, _, cx| {
                    if !this.expanded_dirs.remove(&click_path) {
                        this.expanded_dirs.insert(click_path.clone());
                    }
                    cx.notify();
                }))
                .child(label);

            parent = parent.child(track_bounds(
                format!("workspace.sidebar.item.{idx}"),
                "treeitem",
                &self.automation,
                row,
            ));

            if expanded {
                for child in &entry.children {
                    parent = self.append_dir_entry(
                        parent,
                        child,
                        depth + 1,
                        active_path,
                        counter,
                        cx,
                    );
                }
            }
        } else {
            let is_active = active_path == Some(entry_path.as_path());
            let is_md = entry
                .path
                .extension()
                .and_then(|s| s.to_str())
                .map(|e| matches!(e.to_ascii_lowercase().as_str(), "md" | "markdown" | "mdx"))
                .unwrap_or(false);
            let click_path = entry_path.clone();

            let row = div()
                .id(SharedString::from(format!("sidebar-file-{idx}")))
                .pl(px(indent + 8.0))
                .pr(px(8.0))
                .py(px(4.0))
                .rounded(px(4.0))
                .cursor_pointer()
                .bg(if is_active {
                    palette.accent_soft
                } else {
                    palette.sidebar_bg
                })
                .text_size(px(self.typography.ui_font_size))
                .text_color(if is_active {
                    palette.heading
                } else if is_md {
                    palette.text_primary
                } else {
                    palette.text_muted
                })
                .on_click(cx.listener(move |this, _, window, cx| {
                    this.open_file_in_tab(click_path.clone(), false, window, cx);
                }))
                .child(entry.name.clone());

            parent = parent.child(track_bounds(
                format!("workspace.sidebar.item.{idx}"),
                "treeitem",
                &self.automation,
                row,
            ));
        }

        parent
    }

    pub(super) fn render_outline(&self, cx: &mut Context<Self>) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;

        let mut list = div()
            .id("outline-list-scroll")
            .flex_1()
            .overflow_y_scroll()
            .px(px(8.0))
            .py(px(6.0))
            .flex()
            .flex_col()
            .gap(px(2.0));

        if let Some(tab) = self.tabs.get(self.active_tab) {
            if tab.doc.outline.is_empty() {
                list = list.child(
                    div()
                        .px(px(8.0))
                        .py(px(6.0))
                        .text_size(px(12.0))
                        .text_color(palette.text_muted)
                        .child("No headings"),
                );
            } else {
                for (idx, item) in tab.doc.outline.iter().enumerate() {
                    let indent = 8.0 + (item.level.saturating_sub(1) as f32 * 12.0);
                    let is_active = tab.active_heading_idx == Some(idx);

                    let row = div()
                        .id(SharedString::from(format!("outline-item-{idx}")))
                        .pl(px(indent))
                        .pr(px(8.0))
                        .py(px(4.0))
                        .rounded(px(4.0))
                        .cursor_pointer()
                        .bg(if is_active {
                            palette.accent_soft
                        } else {
                            palette.sidebar_bg
                        })
                        .text_size(px(12.5))
                        .text_color(if is_active {
                            palette.heading
                        } else {
                            palette.text_secondary
                        })
                        .on_click(cx.listener(move |this, _, window, cx| {
                            this.jump_to_outline_item(idx, window, cx);
                        }))
                        .child(item.title.clone());

                    list = list.child(track_bounds(
                        format!("workspace.outline.item.{idx}"),
                        "treeitem",
                        &self.automation,
                        row,
                    ));
                }
            }
        }

        let panel = div()
            .w(px(220.0))
            .h_full()
            .flex_shrink_0()
            .bg(palette.sidebar_bg)
            .border_l_1()
            .border_color(palette.border)
            .font_family(typography.ui_font.clone())
            .flex()
            .flex_col()
            .child(
                div()
                    .px(px(12.0))
                    .py(px(8.0))
                    .border_b_1()
                    .border_color(palette.border_subtle)
                    .text_size(px(11.5))
                    .text_color(palette.text_muted)
                    .child("OUTLINE"),
            )
            .child(list);

        track_bounds(
            semantic_ids::WORKSPACE_OUTLINE,
            "panel",
            &self.automation,
            panel,
        )
        .into_any_element()
    }

    pub(super) fn render_editor_canvas(
        &self,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;
        let query = if self.search_open && !self.search_query.is_empty() {
            Some(self.search_query.as_str())
        } else {
            None
        };

        let primary = if let Some(tab) = self.tabs.get(self.active_tab) {
            let is_focused = self.focus_handle.is_focused(window) && !self.search_open;
            let ctx = RenderCtx {
                typography,
                palette: &palette,
                assets: &tab.assets,
                search_query: query,
            };

            match self.editor_mode {
                EditorMode::Read => render_editor_surface(
                    "primary",
                    &tab.doc,
                    &tab.buffer,
                    EditorMode::Read,
                    tab.cursor_byte(),
                    &ctx,
                    PaneScrollHandles {
                        source: &tab.source_scroll_handle,
                        preview: &tab.scroll_handle,
                    },
                ),
                EditorMode::Source => self.render_interactive_source_pane(
                    "primary-source",
                    tab,
                    true,
                    is_focused,
                    query,
                    cx,
                ),
                EditorMode::Split => {
                    let left = self.render_interactive_source_pane(
                        "split-source",
                        tab,
                        true,
                        is_focused,
                        query,
                        cx,
                    );
                    let right = self.render_interactive_preview_pane(
                        "split-preview",
                        tab,
                        &ctx,
                        false,
                        is_focused,
                        cx,
                    );
                    div()
                        .flex()
                        .flex_row()
                        .size_full()
                        .overflow_hidden()
                        .child(
                            div()
                                .w_1_2()
                                .h_full()
                                .border_r_1()
                                .border_color(palette.border)
                                .overflow_hidden()
                                .child(left),
                        )
                        .child(div().w_1_2().h_full().overflow_hidden().child(right))
                        .into_any_element()
                }
                EditorMode::LivePreview => self.render_interactive_preview_pane(
                    "live-preview",
                    tab,
                    &ctx,
                    true,
                    is_focused,
                    cx,
                ),
            }
        } else {
            div().size_full().bg(palette.app_bg).into_any_element()
        };

        let content = if let Some(split_idx) = self.split_tab
            && let Some(secondary_tab) = self.tabs.get(split_idx)
        {
            let secondary_ctx = RenderCtx {
                typography,
                palette: &palette,
                assets: &secondary_tab.assets,
                search_query: None,
            };
            // Always use `split_scroll_handle` for the secondary pane so even splitting
            // a single tab never binds the same ScrollHandle to two containers.
            let secondary = render_editor_surface(
                "secondary",
                &secondary_tab.doc,
                &secondary_tab.buffer,
                EditorMode::Read,
                secondary_tab.cursor_byte(),
                &secondary_ctx,
                PaneScrollHandles {
                    source: &secondary_tab.source_scroll_handle,
                    preview: &secondary_tab.split_scroll_handle,
                },
            );
            div()
                .flex()
                .flex_row()
                .flex_1()
                .h_full()
                .min_w(px(0.0))
                .overflow_hidden()
                .child(
                    div()
                        .w_1_2()
                        .h_full()
                        .border_r_1()
                        .border_color(palette.border)
                        .overflow_hidden()
                        .child(primary),
                )
                .child(
                    div()
                        .w_1_2()
                        .h_full()
                        .flex()
                        .flex_col()
                        .overflow_hidden()
                        .child(
                            div()
                                .px(px(12.0))
                                .py(px(5.0))
                                .bg(palette.tab_bar_bg)
                                .border_b_1()
                                .border_color(palette.border_subtle)
                                .font_family(typography.ui_font.clone())
                                .text_size(px(12.0))
                                .text_color(palette.text_secondary)
                                .child(format!("Split View • {}", secondary_tab.title)),
                        )
                        .child(div().flex_1().overflow_hidden().child(secondary)),
                )
        } else {
            div()
                .flex_1()
                .h_full()
                .min_w(px(0.0))
                .overflow_hidden()
                .child(primary)
        };

        track_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            &self.automation,
            content,
        )
        .into_any_element()
    }

    /// Render the interactive `Source` editor surface backed by `EditorCanvasElement` +
    /// `EntityInputHandler`, wrapped in `semantic_ids::EDITOR_SOURCE_PANE`.
    fn render_interactive_source_pane(
        &self,
        id_prefix: &str,
        tab: &super::tabs::DocumentTab,
        register_input_handler: bool,
        is_focused: bool,
        search_query: Option<&str>,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let editor_el = EditorCanvasElement::new(
            &tab.buffer,
            &tab.syntax_tree,
            EditorCanvasConfig {
                entity: cx.entity().clone(),
                focus_handle: self.focus_handle.clone(),
                layout_snapshot: tab.editor_layout.clone(),
                line_range: 0..tab.buffer.len_lines().max(1),
                selection: tab.buffer.selection(),
                marked_range: tab.buffer.marked_range(),
                show_gutter: true,
                register_input_handler,
                is_focused,
                typography: self.typography.clone(),
                palette: self.palette,
                search_query: search_query.map(str::to_string),
            },
        );

        let pane = div()
            .id(SharedString::from(format!("{id_prefix}-scroll")))
            .size_full()
            .overflow_y_scroll()
            .track_scroll(&tab.source_scroll_handle)
            .bg(self.palette.code_bg)
            .cursor_text()
            .on_mouse_down(MouseButton::Left, cx.listener(Self::on_editor_mouse_down))
            .on_mouse_move(cx.listener(Self::on_editor_mouse_move))
            .on_mouse_up(MouseButton::Left, cx.listener(Self::on_editor_mouse_up))
            .on_scroll(cx.listener(Self::on_source_pane_scroll_wheel))
            .child(editor_el);

        track_bounds(
            semantic_ids::EDITOR_SOURCE_PANE,
            "textbox",
            &self.automation,
            pane,
        )
        .into_any_element()
    }

    /// Render the inline editable block surface used in `LivePreview` (for both empty documents
    /// and expanded active blocks), wrapped in `semantic_ids::EDITOR_ACTIVE_BLOCK`.
    fn render_live_active_block(
        &self,
        block_meta: Option<(usize, &'static str)>,
        tab: &super::tabs::DocumentTab,
        line_range: std::ops::Range<usize>,
        search_query: Option<&str>,
        is_focused: bool,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;
        let editor_el = EditorCanvasElement::new(
            &tab.buffer,
            &tab.syntax_tree,
            EditorCanvasConfig {
                entity: cx.entity().clone(),
                focus_handle: self.focus_handle.clone(),
                layout_snapshot: tab.editor_layout.clone(),
                line_range,
                selection: tab.buffer.selection(),
                marked_range: tab.buffer.marked_range(),
                show_gutter: false,
                register_input_handler: true,
                is_focused,
                typography: typography.clone(),
                palette,
                search_query: search_query.map(str::to_string),
            },
        );

        let id = match block_meta {
            Some((idx, _)) => SharedString::from(format!("live-active-block-{idx}")),
            None => SharedString::from("live-active-block-empty"),
        };

        let mut active_box = div()
            .id(id)
            .w_full()
            .max_w(px(880.0))
            .rounded(px(6.0))
            .bg(palette.active_block_bg)
            .border_1()
            .border_color(palette.active_block_border)
            .flex()
            .flex_col()
            .cursor_text()
            .on_mouse_down(MouseButton::Left, cx.listener(Self::on_editor_mouse_down))
            .on_mouse_move(cx.listener(Self::on_editor_mouse_move))
            .on_mouse_up(MouseButton::Left, cx.listener(Self::on_editor_mouse_up));

        if let Some((block_idx, kind_name)) = block_meta {
            active_box = active_box.child(
                div()
                    .px(px(12.0))
                    .pt(px(6.0))
                    .text_size(px(10.5))
                    .font_family(typography.ui_font.clone())
                    .text_color(palette.accent)
                    .child(format!(
                        "LivePreview • Editing {kind_name} (block #{block_idx})"
                    )),
            );
        }

        track_bounds(
            semantic_ids::EDITOR_ACTIVE_BLOCK,
            "textbox",
            &self.automation,
            active_box.child(editor_el),
        )
        .into_any_element()
    }

    /// Render either the synchronized `Split` preview pane (`live_preview == false`) or the
    /// Obsidian-style `LivePreview` pane (`live_preview == true`) where inactive blocks render
    /// cleanly and the active cursor block expands inline into an editable `EditorCanvasElement`.
    fn render_interactive_preview_pane(
        &self,
        id_prefix: &str,
        tab: &super::tabs::DocumentTab,
        ctx: &RenderCtx<'_>,
        live_preview: bool,
        is_focused: bool,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;
        let live_state = if live_preview {
            Some(LivePreviewState::compute(
                &tab.doc,
                &tab.buffer,
                tab.buffer.selection().head,
            ))
        } else {
            None
        };

        let mut scroll_col = div()
            .id(SharedString::from(format!("{id_prefix}-scroll")))
            .size_full()
            .overflow_y_scroll()
            .track_scroll(&tab.scroll_handle)
            .bg(palette.app_bg)
            .font_family(typography.prose_font.clone())
            .text_size(px(typography.base_font_size))
            .text_color(palette.text_primary)
            .px(px(32.0))
            .py(px(24.0))
            .flex()
            .flex_col()
            .gap(px(14.0));

        if !live_preview {
            scroll_col = scroll_col.on_scroll(cx.listener(Self::on_preview_pane_scroll_wheel));
        }

        if tab.doc.blocks.is_empty() {
            if live_preview {
                scroll_col = scroll_col.child(self.render_live_active_block(
                    None,
                    tab,
                    0..tab.buffer.len_lines().max(1),
                    ctx.search_query,
                    is_focused,
                    cx,
                ));
            } else {
                scroll_col = scroll_col.child(
                    div()
                        .text_color(palette.text_muted)
                        .italic()
                        .child("Empty Markdown document."),
                );
            }
        } else {
            for (block_idx, block) in tab.doc.blocks.iter().enumerate() {
                if let Some(ref live) = live_state
                    && live.is_block_expanded(block_idx)
                {
                    let line_range = live
                        .active_block_line_range
                        .clone()
                        .or_else(|| tab.doc.block_line_range(block_idx))
                        .unwrap_or(0..tab.buffer.len_lines().max(1));

                    scroll_col = scroll_col.child(self.render_live_active_block(
                        Some((block_idx, block.kind_name())),
                        tab,
                        line_range,
                        ctx.search_query,
                        is_focused,
                        cx,
                    ));
                    continue;
                }

                let is_synced = !live_preview && tab.preview_sync_block == Some(block_idx);
                let mut block_wrapper = div()
                    .id(SharedString::from(format!("{id_prefix}-block-{block_idx}")))
                    .w_full()
                    .max_w(px(880.0))
                    .rounded(px(4.0))
                    .cursor_pointer()
                    .on_click(cx.listener(move |this, _, window, cx| {
                        let _ = this.activate_block_index(block_idx, window, cx);
                    }))
                    .child(render_block(block, ctx));
                if is_synced {
                    block_wrapper = block_wrapper
                        .pl(px(10.0))
                        .border_l_2()
                        .border_color(palette.accent);
                }
                scroll_col = scroll_col.child(track_bounds(
                    format!("editor.preview.block.{block_idx}"),
                    "region",
                    &self.automation,
                    block_wrapper,
                ));
            }
        }

        if live_preview {
            scroll_col.into_any_element()
        } else {
            track_bounds(
                semantic_ids::EDITOR_PREVIEW_PANE,
                "document",
                &self.automation,
                scroll_col,
            )
            .into_any_element()
        }
    }

    pub(super) fn render_status_bar(&self) -> AnyElement {
        let palette = self.palette;
        let typography = &self.typography;

        let (file_label, line_ending, line, col, blocks, outline_len) =
            if let Some(tab) = self.tabs.get(self.active_tab) {
                let (l, c) = tab.cursor_line_col();
                let f = tab
                    .path
                    .as_ref()
                    .map(|p| p.to_string_lossy().into_owned())
                    .unwrap_or_else(|| tab.title.clone());
                (
                    f,
                    tab.line_ending.as_str(),
                    l + 1,
                    c + 1,
                    tab.doc.block_count(),
                    tab.doc.outline.len(),
                )
            } else {
                ("No file".to_string(), "LF", 1, 1, 0, 0)
            };

        let mut left = div()
            .flex()
            .flex_row()
            .items_center()
            .gap(px(14.0))
            .child(div().text_color(palette.text_secondary).child(file_label));

        if let Some(err) = &self.last_error {
            left = left.child(div().text_color(palette.error).child(format!("Error: {err}")));
        }

        let right = div()
            .flex()
            .flex_row()
            .items_center()
            .gap(px(14.0))
            .font_family(typography.mono_font.clone())
            .child(format!("Ln {line}, Col {col}"))
            .child(format!("{blocks} blocks"))
            .child(format!("{outline_len} headings"))
            .child("UTF-8")
            .child(line_ending)
            .child(
                div()
                    .text_color(palette.mode_badge_fg)
                    .child(self.editor_mode.display_label()),
            );

        let bar = div()
            .w_full()
            .h(px(28.0))
            .flex_shrink_0()
            .px(px(12.0))
            .bg(palette.statusbar_bg)
            .border_t_1()
            .border_color(palette.border)
            .font_family(typography.ui_font.clone())
            .text_size(px(11.5))
            .text_color(palette.text_muted)
            .flex()
            .flex_row()
            .items_center()
            .justify_between()
            .child(left)
            .child(right);

        track_bounds(
            semantic_ids::STATUSBAR_ROOT,
            "status",
            &self.automation,
            bar,
        )
        .into_any_element()
    }
}
