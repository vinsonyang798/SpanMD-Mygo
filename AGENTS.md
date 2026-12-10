# SpanMD Agent Development & Verification Guide (`AGENTS.md`)

This repository builds **SpanMD** (`spanmd` / `spmdctl`), a cross-platform native GPU Markdown viewer and editor written in **pure Go (`CGO_ENABLED=0`) + MyGo 1.0 Native UI** (zero WebView), targeting **Omarchy (Arch Linux + Hyprland)** first alongside **Windows 11 + WSL2** and **macOS (`darwin/arm64`)**.

All agents working in this repository MUST read [`docs/spec/SPEC-MYGO.md`](docs/spec/SPEC-MYGO.md) first and uphold its invariants, package boundaries, and verification gates. The original Rust + GPUI (`M1–M3`) codebase and docs are preserved read-only at [`archive/rust-gpui/`](archive/rust-gpui/README.md) as the behavioral Golden Oracle until Go parity is complete.

---

## 1. Authoritative Documents & Layout

| Path | Role |
| :--- | :--- |
| [`docs/spec/SPEC-MYGO.md`](docs/spec/SPEC-MYGO.md) | **Active v1 Architecture & Engineering Specification** (`SPEC-MYGO-v1.0`) |
| [`docs/research/mygo-pure-go-spike-report.md`](docs/research/mygo-pure-go-spike-report.md) | **Empirical Spike 1–6 Report & `ADR-2026-12-10`** (benchmark, RSS, cross-compile & screenshot evidence) |
| [`archive/rust-gpui/`](archive/rust-gpui/README.md) | **Read-Only Rust + GPUI (`M1–M3`) Golden Oracle** (42/42 tests, original `SPEC.md`, scripts, `.agents/skills/spanmd`) |

Planned Go repository layout at root (once Phase G1 begins):

```text
SpanMD-Mygo/
├── go.mod                   # CGO_ENABLED=0, Go >= 1.27.4
├── cmd/{spanmd,spmdctl}/    # Main GUI binary ("spanmd") & headless CLI ("spmdctl")
├── internal/
│   ├── fs/                  # WorkspaceFs, LocalFs, WinUncWslFs + 9P PollWatcher
│   ├── doc/                 # DocumentSession (*editor.Buffer + parser.Document), LivePreview, Outline, Search
│   ├── render/              # RenderEngine, zero-alloc Precheck, 4-tier Math Degrade, go-mermaid, ByteLRU
│   ├── automation/          # SemanticID, AppStateSnapshot, MyGo plugins/automation <-> SPANMD_SOCK
│   └── ui/                  # MyGo shell, EditorController, RenderBridge, ThemeTypography, Actions/Keymaps
├── docs/                    # Active specs & research reports
└── archive/rust-gpui/       # Archived Rust M1-M3 workspace (read-only Golden Oracle)
```

---

## 2. Non-Negotiable Invariants (`I1`–`I7`)

1. **`I1` Native Wayland (`xwayland: false`)**: Never force X11 on Linux. Wayland `app_id` / Hyprland `class` MUST be `spanmd`.
2. **`I2` Line-Ending & Syntax Fidelity**: `editor.Buffer` is the single canonical text source of truth. Preserve `LF`, `CRLF`, and mixed line endings verbatim; apply external reloads via `EditRemote` without polluting undo history.
3. **`I3` Strict `WorkspaceFs` Boundary**: `internal/ui` and `internal/doc` MUST NEVER perform direct filesystem I/O (`os.*`), call `wsl.exe`, or manipulate `/` vs `\` paths directly. Route all I/O and watching through `internal/fs` (`WorkspaceFs`), including `500–1000 ms` `Stat` `PollWatcher` fallback for WSL2 `\\wsl.localhost\` 9P mounts.
4. **`I4` Action-First & Introspectable UI**: Bind every interactive feature to an `Action` + platform shortcut, assign canonical `SemanticId`s via `.Key(...)`/`.Role(...)`, and keep the window title `<filename>[*] [<Mode>] - SpanMD`.
5. **`I5` Platform-Decoupled Typography**: Always resolve fonts through `ThemeTypography` (`Noto Sans CJK SC`/`JetBrains Mono` on Linux, `Microsoft YaHei UI`/`Cascadia Mono` on Windows, `PingFang SC`/`SF Mono` on macOS).
6. **`I6` `<text>` SVG Zero-Deadlock & Dark-Mode Color Rule**: NEVER call `ui.Icon` or `p.Icon` on any SVG containing `<text>` (`mygo` `ui/image.go:826` deadlocks re-entering `text.System.mu`). Pass all formula/diagram SVGs through `WithExplicitColor(svg, fgHex)` and draw via `ui.Image` / `p.Image(..., ui.Contain)`.
7. **`I7` Zero JS/Wasm Bloat Gate (v1)**: Build with `CGO_ENABLED=0` across `linux/amd64`, `windows/amd64`, `darwin/arm64`. `go list -deps ./cmd/spanmd` MUST NOT include `sobek`, `wazero`, `qjs`, `mathjax`, or `gotreesitter` (`math_sobek_planb` stays strictly build-tag isolated).

---

## 3. Mandatory MyGo Framework Guardrails

Check [`docs/spec/SPEC-MYGO.md`](docs/spec/SPEC-MYGO.md#L448-L460) before touching editor or render code:
- Always mutate programmatic selections through `EditorController.SelectAndRefresh()` (`st.Select(...)` + `st.Refresh()`).
- Never use `style.Width(0) + style.Grow(1)` inside `editor.Block` tables (causes `~760 px` height over-measurement); use fixed/proportional column widths.
- Mount global shortcuts on the Window/Menu bar (avoiding `ui.Dynamic` focus loss when switching modes).
- Trigger `automation` `Settle()` / `spmdctl action window.force_repaint` before compositor screenshots on background Hyprland workspaces.

---

## 4. Background `hypruse` & Verification Commands

- Never steal user focus on Omarchy: run Hyprland checks with `HYPRUSE_BACKGROUND=1`, `HYPRUSE_CONFINE=launched`, and pass `--window <addr>` on `hypruse keyboard` / `screenshot`; always close launched windows on exit.
- Verification commands (`go.mod` and `./scripts/check-gates.sh` landed in PR-01):
  ```bash
  ./scripts/check-gates.sh
  CGO_ENABLED=0 go test -count=1 ./...
  CGO_ENABLED=1 go test -race -count=1 ./...
  CGO_ENABLED=0 go test -run=^$ -bench=BenchmarkPrecheck -benchmem ./internal/render
  go list -deps ./cmd/spanmd | grep -iE 'sobek|wazero|qjs|mathjax|gotreesitter' # MUST return empty
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd ./cmd/spanmd
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd.exe ./cmd/spanmd
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/spanmd-darwin-arm64 ./cmd/spanmd
  ```
- Every completed PR MUST perform a project knowledge base write-back (`kb u` updating `.agents/skills/spanmd/`).
- Read-only validation of the archived Rust Golden Oracle:
  ```bash
  cargo metadata --manifest-path archive/rust-gpui/Cargo.toml --no-deps --format-version 1 > /dev/null
  ```
