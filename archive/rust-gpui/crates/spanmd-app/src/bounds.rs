use gpui_kit::{
    AnyElement, App, Bounds, Element, ElementId, GlobalElementId, InspectorElementId, IntoElement,
    LayoutId, Pixels, ScrollHandle, SharedString, Window,
};
use spanmd_automation::{AutomationRegistry, LogicalBounds};
use std::panic::Location;

/// Wraps any GPUI element without adding an extra Taffy layout node and records
/// its exact window-local `LogicalBounds` into `AutomationRegistry` during `prepaint`.
pub struct TrackBounds {
    semantic_id: SharedString,
    role: SharedString,
    registry: AutomationRegistry,
    child: AnyElement,
}

pub fn track_bounds(
    semantic_id: impl Into<SharedString>,
    role: impl Into<SharedString>,
    registry: &AutomationRegistry,
    child: impl IntoElement,
) -> TrackBounds {
    TrackBounds {
        semantic_id: semantic_id.into(),
        role: role.into(),
        registry: registry.clone(),
        child: child.into_any_element(),
    }
}

impl Element for TrackBounds {
    type RequestLayoutState = ();
    type PrepaintState = ();

    fn id(&self) -> Option<ElementId> {
        None
    }

    fn source_location(&self) -> Option<&'static Location<'static>> {
        None
    }

    fn request_layout(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        window: &mut Window,
        cx: &mut App,
    ) -> (LayoutId, Self::RequestLayoutState) {
        let layout_id = self.child.request_layout(window, cx);
        (layout_id, ())
    }

    fn prepaint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        window: &mut Window,
        cx: &mut App,
    ) -> Self::PrepaintState {
        self.registry.record_bounds(
            self.semantic_id.as_ref(),
            self.role.as_ref(),
            LogicalBounds::new(
                f32::from(bounds.origin.x),
                f32::from(bounds.origin.y),
                f32::from(bounds.size.width),
                f32::from(bounds.size.height),
            ),
        );
        self.child.prepaint(window, cx);
    }

    fn paint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        _bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        _prepaint: &mut Self::PrepaintState,
        window: &mut Window,
        cx: &mut App,
    ) {
        self.child.paint(window, cx);
    }
}

/// Wraps the root element of a frame so `AutomationRegistry::begin_frame()` and
/// `AutomationRegistry::commit_frame()` bracket all descendant `TrackBounds::prepaint` calls.
/// Also syncs the active tab's post-layout `scroll_offset_y` after child `prepaint` completes
/// (so deferred `ScrollHandle::scroll_to_item` offsets are immediately reflected in `state`).
pub struct TrackFrameRoot {
    registry: AutomationRegistry,
    scroll_handle: Option<ScrollHandle>,
    child: AnyElement,
}

pub fn track_frame_root(
    registry: &AutomationRegistry,
    scroll_handle: Option<ScrollHandle>,
    child: impl IntoElement,
) -> TrackFrameRoot {
    TrackFrameRoot {
        registry: registry.clone(),
        scroll_handle,
        child: child.into_any_element(),
    }
}

impl Element for TrackFrameRoot {
    type RequestLayoutState = ();
    type PrepaintState = ();

    fn id(&self) -> Option<ElementId> {
        None
    }

    fn source_location(&self) -> Option<&'static Location<'static>> {
        None
    }

    fn request_layout(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        window: &mut Window,
        cx: &mut App,
    ) -> (LayoutId, Self::RequestLayoutState) {
        let layout_id = self.child.request_layout(window, cx);
        (layout_id, ())
    }

    fn prepaint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        _bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        window: &mut Window,
        cx: &mut App,
    ) -> Self::PrepaintState {
        self.registry.begin_frame();
        self.child.prepaint(window, cx);
        if let Some(handle) = &self.scroll_handle {
            let y = f32::from(handle.offset().y);
            self.registry.update_state(|s| {
                s.scroll_offset_y = y;
            });
        }
        self.registry.commit_frame();
    }

    fn paint(
        &mut self,
        _id: Option<&GlobalElementId>,
        _inspector_id: Option<&InspectorElementId>,
        _bounds: Bounds<Pixels>,
        _request_layout: &mut Self::RequestLayoutState,
        _prepaint: &mut Self::PrepaintState,
        window: &mut Window,
        cx: &mut App,
    ) {
        self.child.paint(window, cx);
    }
}
