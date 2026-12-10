# SpanMD Project Specification (`SPEC.md`)

## 1. Overview & Target Platforms

**SpanMD** (`spanmd`) is a high-performance, native GPU-accelerated Markdown viewer and editor built with **Rust + GPUI** (`gpui-kit`), featuring zero Electron or WebView runtime overhead. Its name reflects both **Byte Span** source mapping at the core of the document engine and **spanning** seamlessly across Linux, Windows, and WSL2 boundaries.

- **Phase 1 Host (Primary Dev & Verification)**: **Omarchy** (Arch Linux + Hyprland, native Wayland + Vulkan) with deterministic 3-tier automated UI verification (`#[gpui::test]` + `spmdctl` local IPC bridge + `hypruse` compositor E2E).
- **Phase 2 Port**: **Windows 11** (Win32 + DirectX 11 + DirectWrite) with first-class native support for viewing and editing Markdown files inside **WSL2** (`\\wsl.localhost\<Distro>\`).

### Naming & Runtime Conventions
- **Workspace Crates**: `spanmd-fs`, `spanmd-core`, `spanmd-render`, `spanmd-automation`, `spanmd-app`
- **Binaries**:
  - `spanmd`: Main GUI application (recommended shell alias: `spmd`)
  - `spmdctl`: Headless automation & introspection CLI
- **Window Identity**:
  - Wayland `app_id` / Hyprland `class`: `spanmd`
  - Window Title Format: `<filename>[*] [<Mode>] - SpanMD` (e.g., `README.md [Read] - SpanMD`, `notes.md* [LivePreview] - SpanMD`)
- **Automation IPC Endpoint**:
  - Environment Variable: `SPANMD_SOCK` (CLI flag: `--automation-sock <endpoint>`)
  - Linux (Unix Domain Socket): `${XDG_RUNTIME_DIR:-/tmp}/spanmd-<id>.sock`
  - Windows (Named Pipe): `spanmd-<pid>` (via `interprocess` local socket namespace)

---

## 2. Architectural Invariants (Non-Negotiable Rules)

1. **I1 — Native Wayland on Linux**:
   On Wayland sessions, `spanmd` MUST run as a native Wayland client (`xwayland: false` in `hyprctl clients -j`). Never force an X11 fallback; Hyprland/XWayland cannot reliably isolate background `sendshortcut` events, causing `hypruse` to reject background key delivery.
2. **I2 — Plain-Text Single Source of Truth & Line-Ending Fidelity**:
   `ropey::Rope` is the sole canonical source of truth for document text. Detect line endings (`LF` vs `CRLF`) on load and preserve them verbatim on save. Editing a WSL2 or Linux Markdown file from Windows MUST NEVER silently rewrite `LF` into `CRLF`, nor reformat untouched Markdown blocks.
3. **I3 — Zero Direct Filesystem Calls in UI**:
   `crates/spanmd-app` MUST NOT call `std::fs`, spawn raw `wsl.exe` processes, or hardcode `/` or `\` path separators. All file reads/writes, `.gitignore`-aware directory walks, file-watcher subscriptions, and relative/root asset path resolutions MUST execute asynchronously on GPUI's background executor through the `WorkspaceFs` trait (`crates/spanmd-fs`).
4. **I4 — 100% Action-Driven & Introspectable UI**:
   - Every user-facing command (mode switching, file open/save, outline jump, search, formatting, forced repaint) MUST register a GPUI `Action` and platform keybinding.
   - Every interactive container, toolbar button, tree item, and editor surface MUST register its `SemanticId` and window-local `LogicalBounds` in `AutomationRegistry` during GPUI `prepaint`.
   - Window title MUST stay synchronized with the active document, dirty state (`*`), and active mode.
5. **I5 — Platform-Decoupled Typography**:
   Never hardcode OS-specific font family names inside view components. Resolve UI, prose, CJK fallback, and monospace fonts exclusively through `ThemeTypography`:
   - Linux default stack: `Noto Sans CJK SC` (prose/UI) + `JetBrains Mono` (code)
   - Windows default stack: `Microsoft YaHei UI` (prose/UI) + `Cascadia Mono` (code)

---

## 3. Workspace Architecture & Crate Boundaries

```text
SpanMD/
├── Cargo.toml
├── AGENTS.md
├── docs/
│   ├── research/
│   └── spec/SPEC.md
├── scripts/
│   └── verify-m1-hypruse.sh
└── crates/
    ├── spanmd-fs/          # Async VFS, line-ending preservation, Linux & Win/WSL2 adapters
    ├── spanmd-core/        # Zero-UI Rope buffer, byte-span AST/events, Live Preview & Undo
    ├── spanmd-render/      # Browserless Typst math SVG + Mermaid SVG/vector pipeline & cache
    ├── spanmd-automation/  # Cross-platform LocalSocket server, Bounds registry & `spmdctl` CLI
    └── spanmd-app/         # GPUI (`gpui-kit`) views, workspace shell, actions & platform keymaps
```

### 3.1 `crates/spanmd-fs` (Virtual Filesystem & WSL2 Abstraction)
- Defines the async `WorkspaceFs` trait: `read_document`, `write_document`, `list_dir`, `watch`, `resolve_asset`.
- Normalizes paths via `dunce` (stripping problematic Windows `\\?\UNC\` extended-length prefixes that break relative path resolution and external tooling).
- Walks workspace directories using `ignore` (respecting `.gitignore` and skipping heavy `.git` / `node_modules` trees).
- **Phase 1 (`LinuxLocalFs`)**: Native ext4/local I/O + `notify` (`inotify`) file watching.
- **Phase 2 (`WinUncWslFs` -> optional `WslRpcFs`)**:
  - Discovers installed WSL distributions asynchronously via `wsl.exe -l -q` without blocking the UI thread when a distro is dormant.
  - Resolves root-relative Markdown image/asset paths (`/home/...` or repo-root `/assets/...`) inside `\\wsl.localhost\<Distro>\` back to the distro root rather than `C:\`.
  - Automatically switches `notify` watchers to an async `PollWatcher` (500ms–1000ms `mtime`/size check on active tabs) for `\\wsl.localhost\` and `\\wsl$\` paths where 9P silently drops filesystem events.
  - Preserves an evolution path to `WslRpcFs` (spawning a static `musl` headless helper over `wsl.exe` stdio JSON-RPC) with zero changes to `spanmd-app`.

### 3.2 `crates/spanmd-core` (Headless Document & Editing Engine)
- **Zero GPUI dependency**; 100% testable via pure `cargo test`.
- Maintains `ropey::Rope` with bidirectional byte offset <-> `(line, column)` <-> UTF-16 offset conversion (essential for CJK IME preedit alignment).
- Dual parsing pipeline:
  - `pulldown-cmark` (`into_offset_iter()`) for GFM event streams paired with exact `Range<usize>` source byte spans (powering click-to-jump and split-pane scroll sync).
  - `tree-sitter-md` (block `LANGUAGE` + inline `INLINE_LANGUAGE`) for millisecond-level incremental re-parsing and fenced code block language injection.
- **Editing Modes**:
  - `Read`: Pure zero-distraction rendered view, fast startup, hot-reload on external edits.
  - `Source`: Raw Markdown code editor with syntax highlighting.
  - `Split`: Side-by-side Source + Rendered view synchronized via byte-span offsets.
  - `LivePreview`: Obsidian-style block/line awareness — expands raw Markdown syntax markers only on the active cursor block/line while rendering all inactive blocks cleanly, avoiding cursor/IME byte-index drift and preserving unrecognized syntax verbatim.
- Atomic Undo/Redo transaction grouping and selection management.

### 3.3 `crates/spanmd-render` (Browserless Vector Pipeline)
- **Math Rendering**: Compiles LaTeX/Typst math expressions in-memory to SVG via pure-Rust `typst` + `typst-svg` (with LaTeX-to-Typst translation where needed).
- **Diagram Rendering**: Renders `mermaid` fenced blocks via `mermaid-rs-renderer` into SVG / vector scene primitives without any headless browser.
- **Caching & Concurrency**: Executes off the UI thread with a content-hash (`blake3`/hash) LRU cache so scrolling or unrelated edits never re-render unchanged formulas or diagrams.

### 3.4 `crates/spanmd-automation` (Cross-Platform Introspection Bridge)
- Uses `interprocess::local_socket` speaking newline-delimited JSON (NDJSON) over Unix Domain Sockets on Linux and Named Pipes on Windows.
- Exposes `AutomationRegistry` to `spanmd-app`:
  - `begin_frame()`: Clears stale element bounds from unmounted views and increments `frame_seq`.
  - `record_bounds(semantic_id, role, bounds)`: Records window-local `LogicalBounds { x, y, width, height }` during GPUI `prepaint`.
  - `update_state(...)`: Publishes `AppStateSnapshot` (`window_title`, `active_file`, `line_ending`, `editor_mode`, `cursor_line`, `cursor_col`, `block_count`, `dirty`, `frame_seq`, `last_error`).
  - `set_action_dispatcher(...)`: Allows `spmdctl action <name>` (including `window.force_repaint` to defeat Wayland background workspace frame throttling before screenshots) to invoke GPUI actions headlessly.
- Provides the `spmdctl` CLI (`ping`, `state`, `bounds [semantic_id]`, `action <name>`).

### 3.5 `crates/spanmd-app` (GPUI Shell & Views)
- Built on pinned `gpui-kit` (providing stable GPUI snapshot, dock/split panes, virtualized lists, tree view, and base interactive primitives).
- Implements workspace sidebar tree, multi-tab / split pane container, document outline navigator, search bar, and clipboard image paste (`arboard` -> saves image to `./assets/` and inserts relative Markdown link).
- Centralizes OS-conditional keymaps (`Ctrl` on Linux/Windows; `Cmd` ready if macOS is added later) and `ThemeTypography`.

---

## 4. Three-Tier Automated Verification Architecture

Because GPUI renders directly to a GPU surface (Vulkan on Linux, DirectX 11 on Windows) without exposing a Linux AT-SPI accessibility tree, SpanMD enforces a three-tier verification pyramid:

| Tier | Tooling | Scope & Speed | What It Verifies |
| :--- | :--- | :--- | :--- |
| **L1: In-Process Unit & UI Tests** | `cargo test` + `#[gpui::test]` (`TestAppContext` / `VisualTestContext`) | Milliseconds, headless | Rope mutations, CRLF/LF round-trips, byte-span mapping, keystroke simulation, Undo/Redo, Live Preview expansion state |
| **L2: Semantic & Geometry IPC** | `spmdctl` over `SPANMD_SOCK` (`spanmd-automation`) | Tens of ms, cross-platform | Structured `AppStateSnapshot`, exact logical `Bounds` of `SemanticId` elements (`width > 0`, non-overlapping layout), headless action dispatch |
| **L3: Live Compositor & GPU E2E** | `hypruse` (CLI & MCP) on Omarchy / Hyprland | Seconds, isolated background workspace (`99..90`) | `xwayland == false`, window lifecycle/title updates, `sendshortcut` key routing, forced repaint + real Vulkan-rendered `screenshot` inspection (fonts, CJK, math SVG, Mermaid, tables) |

### Core Semantic IDs (Minimum Required Registry)
Views MUST register stable semantic IDs in `AutomationRegistry`, following `<domain>.<component>[.<item>]`:
- `workspace.sidebar` — File tree container
- `workspace.outline` — Heading outline panel
- `tabs.bar` — Active tab strip
- `editor.canvas` — Main Markdown viewport / editor surface
- `editor.mode_badge` — Mode indicator / switcher control
- `statusbar.root` — Bottom status bar (line/col, encoding, `LF`/`CRLF`, mode)

---

## 5. Pinned Technology Stack Baseline

- **Rust Toolchain**: Edition `2024` (`rustc >= 1.85`, verified on `1.98+`)
- **UI Framework**: `gpui-kit = "0.11"` (with `tree-sitter-markdown`, `tree-sitter-markdown-inline`, `syntect`)
- **Text & Parsing**: `ropey = "=2.0.0-beta.1"` (or stable `ropey` with `chars`/`lines_lf`/`utf16` metrics), `pulldown-cmark = "0.13"`, `tree-sitter = "0.27"`, `tree-sitter-md = "0.5"`
- **Math & Diagrams**: `typst = "0.15"`, `typst-svg = "0.15"`, `mermaid-rs-renderer = "0.3"`
- **FS & OS**: `notify = "8.2"`, `ignore = "0.4"`, `dunce = "1.0"`, `arboard = "3.7"`, `rfd = "0.15"`
- **Automation & Infra**: `interprocess = "2.4"`, `smol = "2"`, `parking_lot = "0.12"`, `clap = "4.5"`, `serde` / `serde_json`, `tracing` / `tracing-subscriber`

*(Note: During M1 Cargo resolution, minor crate version adjustments are permitted if upstream transitive dependencies require alignment, provided architectural invariants and zero-WebView constraints hold.)*

---

## 6. Milestones & Acceptance Gates

### M1: Verification Harness & Native Shell (Foundation)
- Workspace compiles cleanly across all 5 crates (`spanmd` + `spmdctl`).
- Launching `spanmd --automation-sock <sock> <fixture.md>` via `hypruse` in a background workspace opens a native Wayland window (`xwayland: false`, `class: "spanmd"`).
- `spmdctl state` reports accurate file path, `line_ending: "LF"`, `editor_mode`, `block_count`, and `frame_seq`.
- `spmdctl bounds editor.canvas` returns non-zero logical dimensions.
- `hypruse keyboard` (`Ctrl+Shift+E`) switches editor mode, `spmdctl action window.force_repaint` refreshes the frame, and `hypruse screenshot --window <addr>` captures a clean rendered window image without stealing user focus.

### M2: High-Speed Read-Only Viewer
- Sidebar workspace directory tree (`.gitignore`-pruned) + multi-tab & split panes + heading outline jump.
- Full GFM rendering: headings, tables, task lists, blockquotes, images, syntax-highlighted code blocks, Typst math SVGs, and Mermaid diagram SVGs.
- External file modification triggers automatic non-destructive hot-reload while preserving scroll position.

### M3: Editor Core & Live Preview
- `Source` mode + `Split` mode with bidirectional scroll sync powered by `pulldown-cmark` byte spans.
- `LivePreview` mode: active cursor block/line reveals raw Markdown markers; inactive blocks fold into rendered output; untouched syntax and `LF`/`CRLF` endings round-trip with 0-byte unintended diff.
- CJK IME preedit text and candidate popup align accurately at cursor coordinates; clipboard image paste writes to `./assets/` and inserts relative Markdown syntax.

### M4: Windows 11 & WSL2 Native Port
- Compiles and runs on Windows 11 (Win32 + DirectX 11 + DirectWrite) with calibrated CJK/Latin fallback (`ThemeTypography`) and per-monitor DPI scaling.
- `WinUncWslFs` enumerates WSL distros asynchronously, opens `\\wsl.localhost\<Distro>\...` smoothly even from cold/dormant state, resolves relative and `/`-rooted WSL image paths, hot-reloads external Linux edits via `PollWatcher`, and saves files preserving `LF` line endings.
