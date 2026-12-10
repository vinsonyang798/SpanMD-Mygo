//! SpanMD cross-platform automation & introspection bridge (`SPANMD_SOCK`).
//!
//! Provides a zero-GPUI local IPC server and client speaking newline-delimited
//! JSON (NDJSON) over `interprocess::local_socket` (Unix Domain Sockets on
//! Linux/macOS, Named Pipes on Windows), together with [`AutomationRegistry`]
//! for race-free double-buffered element bounds tracking, state snapshots, and
//! headless action dispatch.

use std::collections::BTreeMap;
use std::io::{self, BufRead, BufReader, Write};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread::{self, JoinHandle};

use interprocess::local_socket::{
    GenericFilePath, GenericNamespaced, ListenerOptions, Name, NameType, ToFsName, ToNsName,
    prelude::*,
};
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use tracing::{debug, warn};

/// Environment variable name carrying the default automation socket endpoint.
pub const ENV_AUTOMATION_SOCK: &str = "SPANMD_SOCK";

/// Wire protocol version reported by `ping`.
pub const PROTOCOL_VERSION: u32 = 1;

/// Canonical `SemanticId` constants required by `SPEC.md`.
pub mod semantic_ids {
    pub const WORKSPACE_SIDEBAR: &str = "workspace.sidebar";
    pub const WORKSPACE_OUTLINE: &str = "workspace.outline";
    pub const TABS_BAR: &str = "tabs.bar";
    pub const EDITOR_CANVAS: &str = "editor.canvas";
    pub const EDITOR_MODE_BADGE: &str = "editor.mode_badge";
    pub const STATUSBAR_ROOT: &str = "statusbar.root";
    pub const EDITOR_SOURCE_PANE: &str = "editor.source_pane";
    pub const EDITOR_PREVIEW_PANE: &str = "editor.preview_pane";
    pub const EDITOR_ACTIVE_BLOCK: &str = "editor.active_block";
}

/// Well-known headless automation action names.
pub mod actions {
    pub const WINDOW_FORCE_REPAINT: &str = "window.force_repaint";
}

/// Errors returned by the automation IPC transport.
#[derive(Debug, Error)]
pub enum AutomationError {
    #[error("invalid automation socket name '{endpoint}': {source}")]
    InvalidSocketName {
        endpoint: String,
        #[source]
        source: io::Error,
    },
    #[error("failed to bind automation socket '{endpoint}': {source}")]
    Bind {
        endpoint: String,
        #[source]
        source: io::Error,
    },
    #[error("failed to connect to automation socket '{endpoint}': {source}")]
    Connect {
        endpoint: String,
        #[source]
        source: io::Error,
    },
    #[error("automation IPC I/O error: {0}")]
    Io(#[from] io::Error),
    #[error("automation IPC JSON error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("automation server closed connection without a response")]
    EmptyResponse,
}

/// Window-local logical pixel bounds for an introspectable UI element.
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct LogicalBounds {
    pub x: f32,
    pub y: f32,
    pub width: f32,
    pub height: f32,
}

impl LogicalBounds {
    /// Creates a new logical bounds rectangle.
    #[must_use]
    pub const fn new(x: f32, y: f32, width: f32, height: f32) -> Self {
        Self {
            x,
            y,
            width,
            height,
        }
    }

    /// Returns `true` when both `width` and `height` are strictly positive.
    #[must_use]
    pub fn is_non_empty(&self) -> bool {
        self.width > 0.0 && self.height > 0.0
    }
}

/// Registered geometry and semantic metadata for a single UI element.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ElementRecord {
    pub semantic_id: String,
    pub role: String,
    pub bounds: LogicalBounds,
}

/// Structured snapshot of SpanMD application state exposed via `get_state`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct AppStateSnapshot {
    pub window_title: String,
    pub active_file: Option<String>,
    pub line_ending: String,
    pub editor_mode: String,
    pub cursor_line: usize,
    pub cursor_col: usize,
    pub block_count: usize,
    pub dirty: bool,
    pub frame_seq: u64,
    pub last_error: Option<String>,
    #[serde(default)]
    pub open_tabs: Vec<String>,
    #[serde(default)]
    pub outline_count: usize,
    #[serde(default)]
    pub scroll_offset_y: f32,
    #[serde(default)]
    pub search_open: bool,
    #[serde(default)]
    pub search_query: String,
    #[serde(default)]
    pub search_match_count: usize,
    #[serde(default)]
    pub search_active_match: usize,
    #[serde(default)]
    pub selection_len: usize,
    #[serde(default)]
    pub can_undo: bool,
    #[serde(default)]
    pub can_redo: bool,
    #[serde(default)]
    pub active_block_index: Option<usize>,
    #[serde(default)]
    pub ime_marked_text: Option<String>,
    #[serde(default)]
    pub preview_sync_block: Option<usize>,
}

impl Default for AppStateSnapshot {
    fn default() -> Self {
        Self {
            window_title: String::new(),
            active_file: None,
            line_ending: "LF".to_string(),
            editor_mode: "read".to_string(),
            cursor_line: 0,
            cursor_col: 0,
            block_count: 0,
            dirty: false,
            frame_seq: 0,
            last_error: None,
            open_tabs: Vec::new(),
            outline_count: 0,
            scroll_offset_y: 0.0,
            search_open: false,
            search_query: String::new(),
            search_match_count: 0,
            search_active_match: 0,
            selection_len: 0,
            can_undo: false,
            can_redo: false,
            active_block_index: None,
            ime_marked_text: None,
            preview_sync_block: None,
        }
    }
}

/// Client-to-server NDJSON automation request.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "cmd", rename_all = "snake_case")]
pub enum AutomationRequest {
    Ping,
    GetState,
    ListBounds,
    GetBounds { semantic_id: String },
    DispatchAction { action: String },
}

/// Server-to-client NDJSON automation response.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum AutomationResponse {
    Ok { data: serde_json::Value },
    Error { message: String },
}

impl AutomationResponse {
    /// Builds an `ok` response by serializing `data` to `serde_json::Value`.
    pub fn ok<T: Serialize>(data: T) -> Self {
        match serde_json::to_value(data) {
            Ok(value) => Self::Ok { data: value },
            Err(err) => Self::error(format!("failed to serialize response payload: {err}")),
        }
    }

    /// Builds an `error` response with the provided message.
    pub fn error(message: impl Into<String>) -> Self {
        Self::Error {
            message: message.into(),
        }
    }
}

/// Callback type invoked when `dispatch_action` arrives over IPC.
pub type ActionDispatcher = Arc<dyn Fn(&str) -> Result<serde_json::Value, String> + Send + Sync>;

struct RegistryState {
    snapshot: AppStateSnapshot,
    published_bounds: BTreeMap<String, ElementRecord>,
    staging_bounds: BTreeMap<String, ElementRecord>,
    in_frame: bool,
}

struct RegistryInner {
    state: RwLock<RegistryState>,
    dispatcher: RwLock<Option<ActionDispatcher>>,
}

/// Thread-safe shared registry holding application state, double-buffered
/// element bounds, and the headless action dispatcher.
///
/// # Double-buffered frame updates
/// Call [`begin_frame`](Self::begin_frame) before prepainting elements, call
/// [`record_bounds`](Self::record_bounds) for each element during `prepaint`,
/// and call [`commit_frame`](Self::commit_frame) once prepaint finishes.
///
/// While a frame is open (`begin_frame` .. `commit_frame`), readers (`list_bounds`
/// / `get_bounds`) continue to observe the last committed frame atomically,
/// preventing transient empty-bounds or half-populated frames during IPC queries.
/// Calling `commit_frame` swaps the newly staged bounds into place (removing any
/// unmounted views from the previous frame) and increments `frame_seq`.
#[derive(Clone)]
pub struct AutomationRegistry {
    inner: Arc<RegistryInner>,
}

impl Default for AutomationRegistry {
    fn default() -> Self {
        Self::new()
    }
}

impl std::fmt::Debug for AutomationRegistry {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let state = self.inner.state.read();
        f.debug_struct("AutomationRegistry")
            .field("frame_seq", &state.snapshot.frame_seq)
            .field("published_bounds_count", &state.published_bounds.len())
            .field("staging_bounds_count", &state.staging_bounds.len())
            .field("in_frame", &state.in_frame)
            .finish()
    }
}

impl AutomationRegistry {
    /// Creates an empty registry initialized with default [`AppStateSnapshot`].
    #[must_use]
    pub fn new() -> Self {
        Self {
            inner: Arc::new(RegistryInner {
                state: RwLock::new(RegistryState {
                    snapshot: AppStateSnapshot::default(),
                    published_bounds: BTreeMap::new(),
                    staging_bounds: BTreeMap::new(),
                    in_frame: false,
                }),
                dispatcher: RwLock::new(None),
            }),
        }
    }

    /// Begins collecting bounds for a new frame into the staging buffer.
    ///
    /// Existing published bounds remain intact until [`commit_frame`](Self::commit_frame)
    /// is called, avoiding transient empty-bounds races if an IPC client queries
    /// mid-frame.
    pub fn begin_frame(&self) {
        let mut guard = self.inner.state.write();
        guard.staging_bounds.clear();
        guard.in_frame = true;
    }

    /// Records the window-local logical bounds of a semantic UI element.
    ///
    /// When called between [`begin_frame`](Self::begin_frame) and
    /// [`commit_frame`](Self::commit_frame), writes go to the staging buffer.
    /// When called outside a frame, updates the published bounds directly.
    pub fn record_bounds(
        &self,
        semantic_id: impl Into<String>,
        role: impl Into<String>,
        bounds: LogicalBounds,
    ) {
        let semantic_id = semantic_id.into();
        let record = ElementRecord {
            semantic_id: semantic_id.clone(),
            role: role.into(),
            bounds,
        };
        let mut guard = self.inner.state.write();
        if guard.in_frame {
            guard.staging_bounds.insert(semantic_id, record);
        } else {
            guard.published_bounds.insert(semantic_id, record);
        }
    }

    /// Atomically publishes all bounds staged since [`begin_frame`](Self::begin_frame),
    /// pruning any elements that were not recorded in this frame, and increments
    /// `frame_seq`.
    ///
    /// Returns the new `frame_seq`.
    pub fn commit_frame(&self) -> u64 {
        let mut guard = self.inner.state.write();
        if guard.in_frame {
            let next = std::mem::take(&mut guard.staging_bounds);
            guard.published_bounds = next;
            guard.in_frame = false;
        }
        guard.snapshot.frame_seq = guard.snapshot.frame_seq.saturating_add(1);
        guard.snapshot.frame_seq
    }

    /// Atomically replaces all published bounds with `records` and increments `frame_seq`.
    ///
    /// Returns the new `frame_seq`.
    pub fn replace_bounds(&self, records: impl IntoIterator<Item = ElementRecord>) -> u64 {
        let map = records
            .into_iter()
            .map(|r| (r.semantic_id.clone(), r))
            .collect();
        let mut guard = self.inner.state.write();
        guard.published_bounds = map;
        guard.staging_bounds.clear();
        guard.in_frame = false;
        guard.snapshot.frame_seq = guard.snapshot.frame_seq.saturating_add(1);
        guard.snapshot.frame_seq
    }

    /// Mutates the current [`AppStateSnapshot`] in place under the write lock.
    pub fn update_state(&self, update: impl FnOnce(&mut AppStateSnapshot)) {
        let mut guard = self.inner.state.write();
        update(&mut guard.snapshot);
    }

    /// Replaces the current [`AppStateSnapshot`], preserving `frame_seq` monotonically.
    pub fn set_state(&self, mut snapshot: AppStateSnapshot) {
        let mut guard = self.inner.state.write();
        snapshot.frame_seq = snapshot.frame_seq.max(guard.snapshot.frame_seq);
        guard.snapshot = snapshot;
    }

    /// Returns a cloned snapshot of the current application state.
    #[must_use]
    pub fn snapshot(&self) -> AppStateSnapshot {
        self.inner.state.read().snapshot.clone()
    }

    /// Returns all committed element bounds sorted deterministically by `semantic_id`.
    #[must_use]
    pub fn list_bounds(&self) -> Vec<ElementRecord> {
        self.inner
            .state
            .read()
            .published_bounds
            .values()
            .cloned()
            .collect()
    }

    /// Looks up a single committed element record by `semantic_id`.
    #[must_use]
    pub fn get_bounds(&self, semantic_id: &str) -> Option<ElementRecord> {
        self.inner
            .state
            .read()
            .published_bounds
            .get(semantic_id)
            .cloned()
    }

    /// Registers a callback that executes headless GPUI actions requested via IPC.
    pub fn set_action_dispatcher<F>(&self, dispatcher: F)
    where
        F: Fn(&str) -> Result<serde_json::Value, String> + Send + Sync + 'static,
    {
        let mut guard = self.inner.dispatcher.write();
        *guard = Some(Arc::new(dispatcher));
    }

    /// Invokes the registered action dispatcher without holding any registry lock.
    pub fn dispatch_action(&self, action: &str) -> Result<serde_json::Value, String> {
        let dispatcher = self.inner.dispatcher.read().clone();
        match dispatcher {
            Some(cb) => cb(action),
            None => Err("no action dispatcher registered".to_string()),
        }
    }

    /// Executes a single [`AutomationRequest`] against this registry.
    #[must_use]
    pub fn handle_request(&self, request: AutomationRequest) -> AutomationResponse {
        match request {
            AutomationRequest::Ping => AutomationResponse::ok(serde_json::json!({
                "pong": true,
                "protocol_version": PROTOCOL_VERSION,
            })),
            AutomationRequest::GetState => AutomationResponse::ok(self.snapshot()),
            AutomationRequest::ListBounds => AutomationResponse::ok(self.list_bounds()),
            AutomationRequest::GetBounds { semantic_id } => match self.get_bounds(&semantic_id) {
                Some(record) => AutomationResponse::ok(record),
                None => AutomationResponse::error(format!(
                    "semantic_id not found in current frame: {semantic_id}"
                )),
            },
            AutomationRequest::DispatchAction { action } => match self.dispatch_action(&action) {
                Ok(data) => AutomationResponse::Ok { data },
                Err(message) => AutomationResponse::Error { message },
            },
        }
    }
}

/// Returns a platform-appropriate default socket endpoint for the current process.
#[must_use]
pub fn default_socket_endpoint() -> String {
    let pid = std::process::id();
    #[cfg(unix)]
    {
        let dir = std::env::var("XDG_RUNTIME_DIR")
            .ok()
            .filter(|v| !v.is_empty())
            .unwrap_or_else(|| "/tmp".to_string());
        format!("{}/spanmd-{pid}.sock", dir.trim_end_matches('/'))
    }
    #[cfg(windows)]
    {
        format!("spanmd-{pid}")
    }
}

fn is_filesystem_endpoint(endpoint: &str) -> bool {
    endpoint.contains('/') || endpoint.contains('\\')
}

/// Converts a string endpoint into a cross-platform `interprocess` local socket [`Name`].
///
/// Endpoints containing `/` or `\` use filesystem-backed Unix Domain Sockets;
/// plain identifiers without path separators use the platform's local socket
/// namespace (Windows Named Pipes `\\.\pipe\<name>` or Linux abstract namespace)
/// when supported, falling back to filesystem paths otherwise.
pub fn make_socket_name(endpoint: &str) -> Result<Name<'_>, AutomationError> {
    if is_filesystem_endpoint(endpoint) {
        endpoint
            .to_fs_name::<GenericFilePath>()
            .map_err(|source| AutomationError::InvalidSocketName {
                endpoint: endpoint.to_string(),
                source,
            })
    } else if GenericNamespaced::is_supported() {
        endpoint
            .to_ns_name::<GenericNamespaced>()
            .map_err(|source| AutomationError::InvalidSocketName {
                endpoint: endpoint.to_string(),
                source,
            })
    } else {
        endpoint
            .to_fs_name::<GenericFilePath>()
            .map_err(|source| AutomationError::InvalidSocketName {
                endpoint: endpoint.to_string(),
                source,
            })
    }
}

/// Handle to a running background automation IPC server.
///
/// Dropping this handle detaches the server thread so callers that simply run
/// `spawn_automation_server(...)?;` keep the listener alive for the process
/// lifetime. Call [`shutdown`](Self::shutdown) to stop the listener cleanly and
/// remove any Unix socket file.
pub struct AutomationServerHandle {
    endpoint: String,
    shutdown: Arc<AtomicBool>,
    join_handle: Option<JoinHandle<()>>,
}

impl AutomationServerHandle {
    /// Returns the endpoint string the server is bound to.
    #[must_use]
    pub fn endpoint(&self) -> &str {
        &self.endpoint
    }

    /// Signals the background listener to exit, waits for its thread to finish,
    /// and cleans up any filesystem socket path on Unix.
    pub fn shutdown(mut self) {
        self.shutdown.store(true, Ordering::SeqCst);

        // Wake the blocking `accept()` call with a quick local connect.
        if let Ok(name) = make_socket_name(&self.endpoint) {
            let _ = LocalSocketStream::connect(name);
        }

        if let Some(handle) = self.join_handle.take() {
            let _ = handle.join();
        }

        cleanup_unix_socket_path(&self.endpoint);
    }
}

fn cleanup_unix_socket_path(endpoint: &str) {
    #[cfg(unix)]
    if is_filesystem_endpoint(endpoint) {
        let path = std::path::Path::new(endpoint);
        if path.exists() && !path.is_dir() {
            let _ = std::fs::remove_file(path);
        }
    }
    #[cfg(not(unix))]
    let _ = endpoint;
}

/// Binds the local socket synchronously and spawns a dedicated background thread
/// serving NDJSON automation requests against `registry`.
///
/// On Unix, any stale socket file at a filesystem `endpoint` is removed before
/// binding. Because binding completes before this function returns, clients may
/// connect immediately without sleeping.
pub fn spawn_automation_server(
    endpoint: impl Into<String>,
    registry: AutomationRegistry,
) -> Result<AutomationServerHandle, AutomationError> {
    let endpoint = endpoint.into();

    #[cfg(unix)]
    if is_filesystem_endpoint(&endpoint) {
        let path = std::path::Path::new(&endpoint);
        if let Some(parent) = path.parent()
            && !parent.as_os_str().is_empty()
            && !parent.exists()
        {
            std::fs::create_dir_all(parent).map_err(|source| AutomationError::Bind {
                endpoint: endpoint.clone(),
                source,
            })?;
        }
        cleanup_unix_socket_path(&endpoint);
    }

    let name = make_socket_name(&endpoint)?.into_owned();
    let listener = ListenerOptions::new()
        .name(name)
        .create_sync()
        .map_err(|source| AutomationError::Bind {
            endpoint: endpoint.clone(),
            source,
        })?;

    let shutdown = Arc::new(AtomicBool::new(false));
    let shutdown_flag = Arc::clone(&shutdown);
    let server_endpoint = endpoint.clone();

    let join_handle = thread::Builder::new()
        .name("spanmd-automation-server".to_string())
        .spawn(move || {
            debug!(endpoint = %server_endpoint, "automation server listening");
            for incoming in listener.incoming() {
                if shutdown_flag.load(Ordering::Acquire) {
                    break;
                }
                match incoming {
                    Ok(stream) => {
                        let reg = registry.clone();
                        if let Err(err) = thread::Builder::new()
                            .name("spanmd-automation-conn".to_string())
                            .spawn(move || handle_connection(stream, &reg))
                        {
                            warn!(error = %err, "failed to spawn automation connection thread");
                        }
                    }
                    Err(err) => {
                        if shutdown_flag.load(Ordering::Acquire) {
                            break;
                        }
                        warn!(error = %err, "automation listener accept error");
                    }
                }
            }
            debug!(endpoint = %server_endpoint, "automation server stopped");
        })
        .map_err(|source| AutomationError::Bind {
            endpoint: endpoint.clone(),
            source,
        })?;

    Ok(AutomationServerHandle {
        endpoint,
        shutdown,
        join_handle: Some(join_handle),
    })
}

fn handle_connection(stream: LocalSocketStream, registry: &AutomationRegistry) {
    let mut reader = BufReader::new(stream);
    let mut line = String::new();

    loop {
        line.clear();
        match reader.read_line(&mut line) {
            Ok(0) => break,
            Ok(_) => {
                let trimmed = line.trim();
                if trimmed.is_empty() {
                    continue;
                }
                let response = match serde_json::from_str::<AutomationRequest>(trimmed) {
                    Ok(req) => registry.handle_request(req),
                    Err(err) => AutomationResponse::error(format!("invalid request JSON: {err}")),
                };
                let mut payload = match serde_json::to_string(&response) {
                    Ok(s) => s,
                    Err(err) => {
                        let fallback = AutomationResponse::error(format!(
                            "failed to encode response: {err}"
                        ));
                        serde_json::to_string(&fallback).unwrap_or_else(|_| {
                            "{\"status\":\"error\",\"message\":\"encoding error\"}".to_string()
                        })
                    }
                };
                payload.push('\n');

                let writer = reader.get_mut();
                if writer.write_all(payload.as_bytes()).is_err() || writer.flush().is_err() {
                    break;
                }
            }
            Err(err) => {
                debug!(error = %err, "automation connection read ended");
                break;
            }
        }
    }
}

/// Sends a single [`AutomationRequest`] over NDJSON local socket IPC and returns
/// the parsed [`AutomationResponse`].
pub fn send_request(
    endpoint: &str,
    request: &AutomationRequest,
) -> Result<AutomationResponse, AutomationError> {
    let name = make_socket_name(endpoint)?;
    let stream =
        LocalSocketStream::connect(name).map_err(|source| AutomationError::Connect {
            endpoint: endpoint.to_string(),
            source,
        })?;

    let mut payload = serde_json::to_string(request)?;
    payload.push('\n');

    let mut reader = BufReader::new(stream);
    reader.get_mut().write_all(payload.as_bytes())?;
    reader.get_mut().flush()?;

    let mut response_line = String::new();
    let bytes = reader.read_line(&mut response_line)?;
    if bytes == 0 {
        return Err(AutomationError::EmptyResponse);
    }

    let response = serde_json::from_str::<AutomationResponse>(response_line.trim())?;
    Ok(response)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Barrier;

    #[test]
    fn protocol_serialization_matches_spec() {
        assert_eq!(
            serde_json::to_value(AutomationRequest::Ping).unwrap(),
            serde_json::json!({ "cmd": "ping" })
        );
        assert_eq!(
            serde_json::to_value(AutomationRequest::GetState).unwrap(),
            serde_json::json!({ "cmd": "get_state" })
        );
        assert_eq!(
            serde_json::to_value(AutomationRequest::ListBounds).unwrap(),
            serde_json::json!({ "cmd": "list_bounds" })
        );
        assert_eq!(
            serde_json::to_value(AutomationRequest::GetBounds {
                semantic_id: semantic_ids::EDITOR_CANVAS.to_string()
            })
            .unwrap(),
            serde_json::json!({ "cmd": "get_bounds", "semantic_id": "editor.canvas" })
        );
        assert_eq!(
            serde_json::to_value(AutomationRequest::DispatchAction {
                action: actions::WINDOW_FORCE_REPAINT.to_string()
            })
            .unwrap(),
            serde_json::json!({ "cmd": "dispatch_action", "action": "window.force_repaint" })
        );

        let ok_resp = AutomationResponse::ok(serde_json::json!({ "pong": true }));
        assert_eq!(
            serde_json::to_value(&ok_resp).unwrap(),
            serde_json::json!({ "status": "ok", "data": { "pong": true } })
        );

        let err_resp = AutomationResponse::error("boom");
        assert_eq!(
            serde_json::to_value(&err_resp).unwrap(),
            serde_json::json!({ "status": "error", "message": "boom" })
        );

        // Verify optional M2 fields default cleanly when omitted in JSON.
        let minimal_state_json = serde_json::json!({
            "window_title": "README.md [Read] - SpanMD",
            "active_file": "/tmp/README.md",
            "line_ending": "LF",
            "editor_mode": "read",
            "cursor_line": 0,
            "cursor_col": 0,
            "block_count": 3,
            "dirty": false,
            "frame_seq": 1,
            "last_error": null
        });
        let parsed: AppStateSnapshot = serde_json::from_value(minimal_state_json).unwrap();
        assert!(parsed.open_tabs.is_empty());
        assert_eq!(parsed.outline_count, 0);
        assert_eq!(parsed.scroll_offset_y, 0.0);
        assert!(!parsed.search_open);
        assert!(parsed.search_query.is_empty());
        assert_eq!(parsed.search_match_count, 0);
        assert_eq!(parsed.search_active_match, 0);
        assert_eq!(parsed.selection_len, 0);
        assert!(!parsed.can_undo);
        assert!(!parsed.can_redo);
        assert_eq!(parsed.active_block_index, None);
        assert_eq!(parsed.ime_marked_text, None);
        assert_eq!(parsed.preview_sync_block, None);

        assert_eq!(semantic_ids::EDITOR_SOURCE_PANE, "editor.source_pane");
        assert_eq!(semantic_ids::EDITOR_PREVIEW_PANE, "editor.preview_pane");
        assert_eq!(semantic_ids::EDITOR_ACTIVE_BLOCK, "editor.active_block");
    }

    #[test]
    fn double_buffered_frame_bounds_prevent_mid_frame_empty_race() {
        let registry = AutomationRegistry::new();

        // Frame 1: register sidebar and editor canvas, then commit.
        registry.begin_frame();
        registry.record_bounds(
            semantic_ids::WORKSPACE_SIDEBAR,
            "panel",
            LogicalBounds::new(0.0, 36.0, 240.0, 736.0),
        );
        registry.record_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            LogicalBounds::new(240.0, 36.0, 1040.0, 736.0),
        );
        // Before first commit, published bounds are still empty and frame_seq is 0.
        assert_eq!(registry.snapshot().frame_seq, 0);
        assert!(registry.list_bounds().is_empty());

        let seq1 = registry.commit_frame();
        assert_eq!(seq1, 1);
        assert_eq!(registry.list_bounds().len(), 2);

        // Frame 2 starts: begin_frame() MUST NOT clear published bounds!
        registry.begin_frame();
        let mid_frame_bounds = registry.list_bounds();
        assert_eq!(mid_frame_bounds.len(), 2);
        let mid_canvas = registry.get_bounds(semantic_ids::EDITOR_CANVAS).unwrap();
        assert_eq!(mid_canvas.bounds.x, 240.0);

        // Record updated canvas bounds (sidebar is unmounted in Frame 2).
        registry.record_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            LogicalBounds::new(0.0, 36.0, 1280.0, 736.0),
        );
        // Still consistent with Frame 1 until commit_frame().
        assert_eq!(registry.list_bounds().len(), 2);
        assert_eq!(
            registry.get_bounds(semantic_ids::EDITOR_CANVAS).unwrap().bounds.x,
            240.0
        );

        // Commit Frame 2: new bounds become visible and unmounted sidebar is pruned.
        let seq2 = registry.commit_frame();
        assert_eq!(seq2, 2);
        let committed = registry.list_bounds();
        assert_eq!(committed.len(), 1);
        assert!(registry.get_bounds(semantic_ids::WORKSPACE_SIDEBAR).is_none());
        let canvas = registry.get_bounds(semantic_ids::EDITOR_CANVAS).unwrap();
        assert_eq!(canvas.bounds, LogicalBounds::new(0.0, 36.0, 1280.0, 736.0));
    }

    #[test]
    fn concurrent_double_buffer_readers_never_see_empty_bounds() {
        let registry = AutomationRegistry::new();
        registry.begin_frame();
        registry.record_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            LogicalBounds::new(0.0, 0.0, 800.0, 600.0),
        );
        registry.commit_frame();

        let barrier = Arc::new(Barrier::new(2));
        let done = Arc::new(AtomicBool::new(false));

        let writer_reg = registry.clone();
        let writer_barrier = Arc::clone(&barrier);
        let writer_done = Arc::clone(&done);
        let writer = thread::spawn(move || {
            writer_barrier.wait();
            for i in 1..=500u32 {
                writer_reg.begin_frame();
                writer_reg.record_bounds(
                    semantic_ids::EDITOR_CANVAS,
                    "document",
                    LogicalBounds::new(0.0, 0.0, 800.0 + i as f32, 600.0),
                );
                writer_reg.record_bounds(
                    semantic_ids::STATUSBAR_ROOT,
                    "status",
                    LogicalBounds::new(0.0, 600.0, 800.0 + i as f32, 24.0),
                );
                writer_reg.commit_frame();
            }
            writer_done.store(true, Ordering::Release);
        });

        barrier.wait();
        let mut reads = 0usize;
        while !done.load(Ordering::Acquire) {
            let bounds = registry.list_bounds();
            assert!(!bounds.is_empty(), "reader saw transient empty bounds");
            let canvas = registry
                .get_bounds(semantic_ids::EDITOR_CANVAS)
                .expect("editor.canvas must always be present");
            assert!(canvas.bounds.is_non_empty());
            reads += 1;
        }
        writer.join().unwrap();
        assert!(reads > 0 || registry.snapshot().frame_seq == 501);
        assert_eq!(registry.snapshot().frame_seq, 501);
    }

    #[test]
    fn ipc_round_trip_ping_state_bounds_action_and_stale_socket_cleanup() {
        let tmp = tempfile::tempdir().unwrap();
        let sock_path = tmp.path().join("spanmd-test.sock");
        let endpoint = sock_path.to_string_lossy().to_string();

        // Simulate a stale socket file left behind by an earlier crash.
        #[cfg(unix)]
        std::fs::write(&sock_path, b"stale").unwrap();

        let registry = AutomationRegistry::new();
        registry.update_state(|s| {
            s.window_title = "README.md [Read] - SpanMD".to_string();
            s.active_file = Some("/workspace/README.md".to_string());
            s.line_ending = "LF".to_string();
            s.editor_mode = "read".to_string();
            s.cursor_line = 12;
            s.cursor_col = 4;
            s.block_count = 9;
            s.dirty = false;
            s.open_tabs = vec!["/workspace/README.md".to_string()];
            s.outline_count = 4;
            s.scroll_offset_y = 128.5;
            s.search_open = true;
            s.search_query = "SpanMD".to_string();
            s.search_match_count = 3;
            s.search_active_match = 1;
            s.selection_len = 6;
            s.can_undo = true;
            s.can_redo = false;
            s.active_block_index = Some(2);
            s.ime_marked_text = Some("中文".to_string());
            s.preview_sync_block = Some(2);
        });

        registry.begin_frame();
        registry.record_bounds(
            semantic_ids::STATUSBAR_ROOT,
            "status",
            LogicalBounds::new(0.0, 772.0, 1280.0, 28.0),
        );
        registry.record_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            LogicalBounds::new(240.0, 36.0, 1040.0, 736.0),
        );
        registry.commit_frame();

        let server = spawn_automation_server(&endpoint, registry.clone()).unwrap();

        // 1. Ping
        let ping_resp = send_request(&endpoint, &AutomationRequest::Ping).unwrap();
        match ping_resp {
            AutomationResponse::Ok { data } => {
                assert_eq!(data["pong"], serde_json::json!(true));
                assert_eq!(data["protocol_version"], serde_json::json!(PROTOCOL_VERSION));
            }
            AutomationResponse::Error { message } => panic!("unexpected ping error: {message}"),
        }

        // 2. GetState
        let state_resp = send_request(&endpoint, &AutomationRequest::GetState).unwrap();
        let state: AppStateSnapshot = match state_resp {
            AutomationResponse::Ok { data } => serde_json::from_value(data).unwrap(),
            AutomationResponse::Error { message } => panic!("unexpected state error: {message}"),
        };
        assert_eq!(state.window_title, "README.md [Read] - SpanMD");
        assert_eq!(state.active_file.as_deref(), Some("/workspace/README.md"));
        assert_eq!(state.line_ending, "LF");
        assert_eq!(state.editor_mode, "read");
        assert_eq!(state.cursor_line, 12);
        assert_eq!(state.cursor_col, 4);
        assert_eq!(state.block_count, 9);
        assert_eq!(state.frame_seq, 1);
        assert_eq!(state.open_tabs, vec!["/workspace/README.md".to_string()]);
        assert_eq!(state.outline_count, 4);
        assert_eq!(state.scroll_offset_y, 128.5);
        assert!(state.search_open);
        assert_eq!(state.search_query, "SpanMD");
        assert_eq!(state.search_match_count, 3);
        assert_eq!(state.search_active_match, 1);
        assert_eq!(state.selection_len, 6);
        assert!(state.can_undo);
        assert!(!state.can_redo);
        assert_eq!(state.active_block_index, Some(2));
        assert_eq!(state.ime_marked_text.as_deref(), Some("中文"));
        assert_eq!(state.preview_sync_block, Some(2));

        // 3. ListBounds (sorted by semantic_id)
        let list_resp = send_request(&endpoint, &AutomationRequest::ListBounds).unwrap();
        let records: Vec<ElementRecord> = match list_resp {
            AutomationResponse::Ok { data } => serde_json::from_value(data).unwrap(),
            AutomationResponse::Error { message } => panic!("unexpected list error: {message}"),
        };
        assert_eq!(records.len(), 2);
        assert_eq!(records[0].semantic_id, semantic_ids::EDITOR_CANVAS);
        assert_eq!(records[1].semantic_id, semantic_ids::STATUSBAR_ROOT);

        // 4. GetBounds (existing)
        let get_resp = send_request(
            &endpoint,
            &AutomationRequest::GetBounds {
                semantic_id: semantic_ids::EDITOR_CANVAS.to_string(),
            },
        )
        .unwrap();
        let canvas: ElementRecord = match get_resp {
            AutomationResponse::Ok { data } => serde_json::from_value(data).unwrap(),
            AutomationResponse::Error { message } => panic!("unexpected get error: {message}"),
        };
        assert_eq!(canvas.role, "document");
        assert_eq!(canvas.bounds, LogicalBounds::new(240.0, 36.0, 1040.0, 736.0));

        // 5. GetBounds (missing)
        let missing_resp = send_request(
            &endpoint,
            &AutomationRequest::GetBounds {
                semantic_id: "editor.unknown".to_string(),
            },
        )
        .unwrap();
        match missing_resp {
            AutomationResponse::Error { message } => {
                assert!(message.contains("editor.unknown"));
            }
            AutomationResponse::Ok { data } => panic!("expected error, got ok: {data}"),
        }

        // 6. DispatchAction before dispatcher is installed -> error
        let no_disp_resp = send_request(
            &endpoint,
            &AutomationRequest::DispatchAction {
                action: actions::WINDOW_FORCE_REPAINT.to_string(),
            },
        )
        .unwrap();
        assert!(matches!(no_disp_resp, AutomationResponse::Error { .. }));

        // 7. Install action dispatcher that also accesses registry (verifies no deadlock).
        let cb_reg = registry.clone();
        registry.set_action_dispatcher(move |action| match action {
            actions::WINDOW_FORCE_REPAINT => {
                let next_seq = cb_reg.commit_frame();
                Ok(serde_json::json!({
                    "dispatched": action,
                    "frame_seq": next_seq,
                }))
            }
            other => Err(format!("unknown action: {other}")),
        });

        let ok_action = send_request(
            &endpoint,
            &AutomationRequest::DispatchAction {
                action: actions::WINDOW_FORCE_REPAINT.to_string(),
            },
        )
        .unwrap();
        match ok_action {
            AutomationResponse::Ok { data } => {
                assert_eq!(data["dispatched"], serde_json::json!("window.force_repaint"));
                assert_eq!(data["frame_seq"], serde_json::json!(2));
            }
            AutomationResponse::Error { message } => panic!("unexpected action error: {message}"),
        }

        let bad_action = send_request(
            &endpoint,
            &AutomationRequest::DispatchAction {
                action: "editor.nonexistent".to_string(),
            },
        )
        .unwrap();
        match bad_action {
            AutomationResponse::Error { message } => {
                assert!(message.contains("editor.nonexistent"));
            }
            AutomationResponse::Ok { data } => panic!("expected error, got ok: {data}"),
        }

        // 8. Multi-request NDJSON over a single persistent connection + invalid JSON recovery.
        let name = make_socket_name(&endpoint).unwrap();
        let stream = LocalSocketStream::connect(name).unwrap();
        let mut reader = BufReader::new(stream);
        reader
            .get_mut()
            .write_all(b"{\"cmd\":\"ping\"}\nnot-valid-json\n{\"cmd\":\"get_state\"}\n")
            .unwrap();
        reader.get_mut().flush().unwrap();

        let mut line = String::new();
        reader.read_line(&mut line).unwrap();
        let r1: AutomationResponse = serde_json::from_str(line.trim()).unwrap();
        assert!(matches!(r1, AutomationResponse::Ok { .. }));

        line.clear();
        reader.read_line(&mut line).unwrap();
        let r2: AutomationResponse = serde_json::from_str(line.trim()).unwrap();
        assert!(matches!(r2, AutomationResponse::Error { .. }));

        line.clear();
        reader.read_line(&mut line).unwrap();
        let r3: AutomationResponse = serde_json::from_str(line.trim()).unwrap();
        match r3 {
            AutomationResponse::Ok { data } => {
                let s: AppStateSnapshot = serde_json::from_value(data).unwrap();
                assert_eq!(s.frame_seq, 2);
            }
            AutomationResponse::Error { message } => panic!("unexpected error: {message}"),
        }
        drop(reader);

        // 9. Clean shutdown removes Unix socket file.
        server.shutdown();
        #[cfg(unix)]
        assert!(!sock_path.exists());
    }
}
