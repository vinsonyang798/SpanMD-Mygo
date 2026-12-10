# SpanMD Agent Development & Verification Guide (`AGENTS.md`)

This repository builds **SpanMD** (`spanmd` / `spmdctl`), a cross-platform native GPU Markdown viewer and editor written in **Rust + GPUI (`gpui-kit`)**, developed first on **Omarchy (Arch Linux + Hyprland)** and ported to **Windows 11 + WSL2**.

All agents working in this repository MUST read [`docs/spec/SPEC.md`](docs/spec/SPEC.md) first and strictly uphold its architectural invariants and verification gates.

---

## 1. Non-Negotiable Architectural Guardrails

Before writing or reviewing code, verify compliance with the 5 invariants in `docs/spec/SPEC.md`:

1. **Native Wayland Only (`xwayland: false`)**: Never force X11 on Linux. `hypruse` refuses background `sendshortcut` delivery to XWayland windows. Wayland `app_id` / Hyprland `class` MUST be `spanmd`.
2. **Line-Ending & Syntax Fidelity**: `ropey::Rope` is the single source of truth. Preserve original `LF` vs `CRLF` on save. Never rewrite untouched Markdown lines or corrupt unrecognized syntax.
3. **Strict `WorkspaceFs` Boundary**: `crates/spanmd-app` MUST NEVER call `std::fs`, manipulate `/` vs `\` strings directly, or block the UI thread on disk I/O. Route every file read/write, directory walk, watcher, and image path resolution through `crates/spanmd-fs` on GPUI's background executor (`cx.background_executor()`).
4. **Action-First & Introspectable UI**:
   - Bind every interactive capability to a GPUI `Action` + shortcut so headless and background keyboard tests can drive 100% of features.
   - Register every key UI surface and control in `AutomationRegistry` (`crates/spanmd-automation`) during `prepaint` with a stable `SemanticId` (e.g., `editor.canvas`, `workspace.sidebar`, `tabs.bar`, `statusbar.root`).
   - Keep window title formatted as `<filename>[*] [<Mode>] - SpanMD`.
5. **No Hardcoded Fonts in Views**: Always consume `ThemeTypography` so Linux (`Noto Sans CJK SC` / `JetBrains Mono`) and Windows (`Microsoft YaHei UI` / `Cascadia Mono`) switch cleanly.

---

## 2. Crate Ownership & Context Boundaries

When decomposing work across subagents or tasks, split along crate boundaries to avoid merge conflicts and keep context lean:

| Crate / Path | Responsibility | Allowed Dependencies | Verification Requirement |
| :--- | :--- | :--- | :--- |
| `crates/spanmd-fs` | Async `WorkspaceFs`, `dunce` path normalization, `.gitignore` walker, `LF`/`CRLF` detection, `LinuxLocalFs` & `WinUncWslFs` | `smol`, `notify`, `ignore`, `dunce` (NO GPUI) | Unit + temp-dir integration tests (including symlink, `LF`/`CRLF`, `.gitignore` pruning) |
| `crates/spanmd-core` | `Rope` buffer, `pulldown-cmark` byte-span map, `tree-sitter-md` incremental AST, Live Preview state, Undo/Redo | `ropey`, `pulldown-cmark`, `tree-sitter*` (NO GPUI, NO FS) | Pure Rust unit tests (`cargo test -p spanmd-core`) covering byte/UTF-16 offsets & round-trip fidelity |
| `crates/spanmd-render` | Off-thread `typst-svg` math + `mermaid-rs-renderer` diagram compilation & LRU cache | `typst*`, `mermaid-rs-renderer` (NO GPUI) | Unit tests asserting valid SVG output, error fallback, and cache hits |
| `crates/spanmd-automation` | `interprocess` local socket server (`SPANMD_SOCK`), `AutomationRegistry`, and `spmdctl` binary | `interprocess`, `serde*`, `clap` (NO GPUI) | Round-trip IPC tests (`ping`, `state`, `bounds`, `action`) |
| `crates/spanmd-app` | GPUI (`gpui-kit`) window shell, views, actions, keymaps, `ThemeTypography`, automation wiring | All workspace crates + `gpui-kit` | `#[gpui::test]` (L1) + `spmdctl` (L2) + `hypruse` E2E (L3) |

---

## 3. Multi-Agent Workflow: Author vs. Verifier

For non-trivial UI or milestone tasks, separate **implementation** from **black-box verification**:

### Author Agent Duties
- Implement changes within the assigned crate(s) without violating dependency boundaries.
- Wire new UI controls to GPUI `Action`s and register `SemanticId` bounds in `prepaint`.
- Add L1 unit / `#[gpui::test]` tests and ensure `cargo check --workspace --all-targets && cargo test --workspace` pass with zero warnings.

### Verifier Agent Duties (Independent Acceptance)
- Treat `spanmd` as a black box; do not trust code inspection alone for rendering or windowing claims.
- Run L2 (`spmdctl`) + L3 (`hypruse`) verification in an **isolated background workspace** so the developer's active Hyprland workspace, mouse cursor, and keyboard focus are NEVER hijacked.
- Inspect real captured screenshots (reading the image file returned by `hypruse screenshot`) to verify layout, CJK/Latin typography, code highlighting, math SVGs, and Mermaid diagrams.

---

## 4. Using `hypruse` & `spmdctl` Safely on Omarchy

GPUI draws directly to Vulkan without a Linux AT-SPI accessibility tree (`hypruse`'s `ui` / `click_ui` accessibility queries will report no controls). Always pair **`hypruse`** (window lifecycle, shortcuts, screenshots, bounded pointer tests) with **`spmdctl`** (semantic state & exact element bounds):

### 4.1 Background Non-Intrusive Rules (Default)
1. **Never steal focus**: Launch `spanmd` into an isolated background workspace:
   - Via CLI script: export `HYPRUSE_BACKGROUND=1`, `HYPRUSE_CONFINE=launched`, `HYPRUSE_JOURNAL=1`, and run `hypruse launch --json -- target/debug/spanmd --automation-sock "$SOCK" "$FILE"`.
   - Via `hypruse` MCP tool: call `launch` without `workspace` (automatically opens on agent workspaces `99..90` out of the user's sight) and always pass `window=<address>` to `keyboard` and `screenshot`. Never pass `background=false` unless the user explicitly asks to see live pointer interaction on screen.
2. **Verify Native Wayland Immediately**:
   Confirm `xwayland == false` via `hyprctl clients -j` (or `hypruse desktop`) before sending keys.
3. **Defeat Background Frame Throttling Before Screenshots**:
   Wayland compositors may throttle hidden workspace repaints. After sending shortcuts via `hypruse keyboard` or `spmdctl action`, trigger `spmdctl --sock "$SOCK" action window.force_repaint` before capturing `hypruse screenshot --window <addr>`.
4. **Always Clean Up**:
   Close every launched test window (`hypruse hypr close_window <addr>`) and remove temporary `.sock` and fixture files on exit (`trap cleanup EXIT` in scripts).

### 4.2 Pointer / Drag Verification (When Explicitly Needed)
- Background mode blocks raw pointer movement to protect the user's cursor.
- Prefer covering selection/drag logic in L1 `#[gpui::test]` (`VisualTestContext` mouse simulation).
- When real compositor pointer testing is required, coordinate window global origin (`at` from `hypruse desktop`) + logical element bounds (`spmdctl bounds <semantic_id>`) or `hypruse`'s `screenshot` -> `zoom` -> `pointer` workflow under `HYPRUSE_CONFINE=launched`.

---

## 5. Standard Commands Reference

```bash
# Check & lint workspace
cargo check --workspace --all-targets
cargo clippy --workspace --all-targets -- -D warnings

# Run L1 unit & headless GPUI tests
cargo test --workspace

# Build binaries (`spanmd` and `spmdctl`)
cargo build --bins

# Query running SpanMD instance via L2 automation bridge
spmdctl --sock "$SPANMD_SOCK" ping
spmdctl --sock "$SPANMD_SOCK" state
spmdctl --sock "$SPANMD_SOCK" bounds
spmdctl --sock "$SPANMD_SOCK" bounds editor.canvas
spmdctl --sock "$SPANMD_SOCK" action window.force_repaint

# Run M1 end-to-end background verification (once scaffolded)
./scripts/verify-m1-hypruse.sh
```
