# SpanMD Go + MyGo multi-phase PR execution plan

## Goal and scope

This plan breaks [`SPEC-MYGO.md`](../spec/SPEC-MYGO.md) into 16 single-purpose PRs across Phases G1, G2, G3, and G4. Each PR lands one change and advances only after its unit, live, and perf boxes pass. Every completed PR also runs a project knowledge base write-back (`kb u` updating [`.agents/skills/spanmd/`](../../.agents/skills/spanmd/SKILL.md)) before merge.

The clean-room Go (`CGO_ENABLED=0`) and MyGo 1.0 port replaces the archived Rust + GPUI implementation at [`archive/rust-gpui/`](../../archive/rust-gpui/README.md) across `internal/fs`, `internal/doc`, `internal/render`, `internal/automation`, `internal/ui`, `cmd/spanmd`, and `cmd/spmdctl`. The archived Rust codebase stays read-only as the Golden Oracle until PR-13, PR-14, and PR-15 all pass.

## Host findings settled before planning

Every item below was checked directly on this host (`Omarchy Arch Linux + Hyprland`, `go1.27.4 linux/amd64`) before writing this plan.

1. Toolchain and module cache are ready (measured). `go version` returned `go1.27.4 linux/amd64`, `/usr/bin/gcc` is installed, and `/home/yang/go/pkg/mod` already caches `github.com/egoist/mygo@v1.0.0-beta.10`, `github.com/polestorm/gomathgo@v0.0.0-20261202113617-650a163ea8d8`, and `github.com/zkrebbekx/go-mermaid@v0.1.6`.
2. `CGO_ENABLED=0 go test -race` cannot run on Go 1.27.4 (measured). Running it in a temp module exited with code 2 and printed `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`. Running `CGO_ENABLED=1 go test -race` passed. Every PR splits unit checks into `CGO_ENABLED=0 go test -count=1 ./...` for pure-Go build parity and `CGO_ENABLED=1 go test -race -count=1 ./...` for race detection. PR-01 fixes this command in `AGENTS.md` and `.agents/skills/spanmd/references/commands.md`.
3. Repository trunk has zero commits and no remote (measured). `git status -sb` reported an unborn `master` branch with `.agents/`, `.gitignore`, `AGENTS.md`, `archive/`, and `docs/` untracked, and `git remote -v` returned empty. A zero-code trunk baseline commit must land on `master` before branching PR-01. Until a remote is added, each PR runs on a local branch `pr/<id>-<slug>` and merges into `master` only after every box passes.
4. `mygo/plugins/automation` reads `MYGO_AUTOMATION` during package `init()` (verified in module source `plugins/automation/automation.go:35`). Launching `spanmd --automation-sock <path>` without `MYGO_AUTOMATION` skips attaching `surface.Automate`. PR-07 adds a Unix one-shot `syscall.Exec` self-bootstrap when `SPANMD_SOCK` or `--automation-sock` is passed with empty `MYGO_AUTOMATION`, while accepting explicit `MYGO_AUTOMATION` on all platforms.
5. `mygo.WatchFiles` works off the main thread before `App.Run` and supports `FileWatchOptions.Poll` (verified in `watch.go:186` and `app.go:170`). `internal/fs` uses `mygo.WatchFiles` for local paths and a dedicated pure-Go `os.Stat` `PollWatcher` (`750 ms` default, `500` to `1000 ms` range) for WSL2 UNC paths so active-tab watching costs one `Stat` per open file and tests deterministically on Linux.
6. `hypruse doctor` passed on this host (measured). `grim -T` captures hidden Hyprland windows, `wtype` and virtual pointer are ready, and `wl-copy`/`wl-paste`/`jq`/`python3` are installed.
7. `archive/rust-gpui/Cargo.toml` passes `cargo metadata --no-deps` (measured). Static grep found 38 `#[test]` functions across the archived crates (`SPEC-MYGO.md` records 42 total workspace test cases).

## Prerequisite before PR-01 (trunk initialization)

- [x] Commit existing untouched `.agents/`, `.gitignore`, `AGENTS.md`, `archive/`, and `docs/` on `master` as the initial trunk baseline commit (zero code edits). (`254a102`)
- [x] Confirm `git log -n 1 --oneline` shows the baseline commit and `git status --short` is clean before branching PR-01.

## PR landing order, dependencies, and file ownership

To prevent `go.mod` and `go.sum` merge conflicts across parallel branches, PR-01 pins all three external dependencies (`mygo`, `gomathgo`, `go-mermaid`) in `go.mod` and `go.sum`. Parallel branches PR-02, PR-03, PR-05, and PR-07 do not touch `go.mod` or `go.sum`. PR-08 runs `go mod tidy` once all three modules are imported by production packages.

| PR | Phase | Depends on | Branch base | Review-gated | Exclusive files touched |
| :--- | :---: | :--- | :--- | :---: | :--- |
| PR-01 | G1 | trunk | `master` | No | `go.mod`, `go.sum`, `cmd/spanmd/main.go`, `cmd/spmdctl/main.go`, `scripts/check-gates.sh`, `AGENTS.md`, `.agents/skills/spanmd/references/commands.md` |
| PR-02 | G1 | PR-01 | `master` (independent after PR-01) | No | `internal/fs/*.go`, `internal/fs/*_test.go`, `scripts/verify-fs-live.sh` |
| PR-03 | G1 | PR-01 | `master` (independent after PR-01) | No | `internal/render/types.go`, `internal/render/precheck.go`, `internal/render/color.go`, `internal/render/degrade.go`, `internal/render/eaw.go`, `internal/render/math_sobek_planb.go`, `internal/render/precheck_test.go`, `internal/render/degrade_test.go` |
| PR-04 | G1 | PR-03 | `master` after PR-03 | Yes | `internal/render/mermaid.go`, `internal/render/cache.go`, `internal/render/engine.go`, `internal/render/mermaid_test.go`, `internal/render/engine_test.go`, `internal/render/visual_baseline_test.go`, `scripts/verify-render-rss.sh` |
| PR-05 | G2 | PR-01 | `master` (independent after PR-01) | No | `internal/doc/mode.go`, `internal/doc/session.go`, `internal/doc/outline.go`, `internal/doc/search.go`, `internal/doc/scroll_sync.go`, `internal/doc/formatting.go`, `internal/doc/*_test.go` |
| PR-06 | G2 | PR-05 | `master` after PR-05 | Yes | `internal/doc/live_preview.go`, `internal/doc/table_block.go`, `internal/doc/live_preview_test.go` |
| PR-07 | G2 | PR-01 | `master` (independent after PR-01) | No | `internal/automation/*.go`, `internal/automation/*_test.go`, `cmd/spmdctl/main.go`, `cmd/spmdctl/main_test.go`, `scripts/verify-spmdctl-live.sh` |
| PR-08 | G2 | PR-02, PR-04, PR-05, PR-07 | `master` after all 4 | Yes | `go.mod`, `go.sum`, `internal/ui/typography.go`, `internal/ui/theme.go`, `internal/ui/editor_controller.go`, `internal/ui/render_bridge.go`, `internal/ui/actions.go`, `internal/ui/workspace_model.go`, `internal/ui/read_pane.go`, `internal/ui/shell.go`, `internal/ui/ui_m1_test.go`, `cmd/spanmd/main.go` |
| PR-09 | G2 | PR-08 | `master` after PR-08 | Yes | `internal/ui/sidebar.go`, `internal/ui/outline_panel.go`, `internal/ui/tabs_bar.go`, `internal/ui/search_bar.go`, `internal/ui/shell.go`, `internal/ui/workspace_model.go`, `internal/ui/ui_m2_test.go` |
| PR-10 | G2 | PR-06, PR-09 | `master` after both | Yes | `internal/ui/source_pane.go`, `internal/ui/split_pane.go`, `internal/ui/live_preview_pane.go`, `internal/ui/shell.go`, `internal/ui/actions.go`, `internal/ui/ui_m3_test.go` |
| PR-11 | G2 | PR-10 | `master` after PR-10 | Yes | `internal/ui/clipboard.go`, `internal/ui/actions.go`, `internal/ui/clipboard_test.go`, `scripts/verify-clipboard-isolated.sh` |
| PR-12 | G3 | PR-11 | `master` after PR-11 | Yes | `scripts/verify-m1-hypruse.sh`, `scripts/verify-m2-hypruse.sh`, `scripts/verify-m3-hypruse.sh`, `scripts/verify-all-l3.sh` |
| PR-13 | G3 | PR-12 | `master` (independent after PR-12) | Yes | `internal/ui/ime_dpi_test.go`, `internal/ui/editor_controller.go`, `scripts/verify-ime-dpi-hyprland.sh`, `docs/research/g3-linux-ime-dpi-report.md` |
| PR-14 | G3 | PR-12 | `master` (independent after PR-12) | Yes | `scripts/verify-win11-wsl2.ps1`, `scripts/verify-macos.sh`, `internal/fs/*_windows.go`, `internal/ui/*_windows.go`, `internal/ui/*_darwin.go`, `docs/research/g3-cross-platform-report.md` |
| PR-15 | G4 | PR-12 | `master` (independent after PR-12) | Yes | `internal/ui/render_bridge.go`, `internal/render/metrics.go`, `internal/render/soak_test.go`, `scripts/verify-soak-200kb.sh`, `docs/research/g4-soak-report.md` |
| PR-16 | G4 | PR-13, PR-14, PR-15 | `master` after all 3 | Yes | `archive/rust-gpui/README.md` (or full `archive/rust-gpui/` deletion upon explicit sign-off), `AGENTS.md`, `.agents/skills/spanmd/`, `scripts/check-gates.sh` |

### Dependency graph

```mermaid
flowchart TD
    TRUNK["master trunk baseline"] --> PR01["PR-01 Module + CI gates"]

    PR01 --> PR02["PR-02 internal/fs"]
    PR01 --> PR03["PR-03 render Precheck + 4-tier math"]
    PR01 --> PR05["PR-05 internal/doc core"]
    PR01 --> PR07["PR-07 internal/automation + spmdctl"]

    PR03 --> PR04["PR-04 Mermaid + ByteLRU + visual gate (Review)"]
    PR05 --> PR06["PR-06 LivePreview + fixed table blocks (Review)"]

    PR02 --> PR08["PR-08 UI shell + RenderBridge + Read M1 (Review)"]
    PR04 --> PR08
    PR05 --> PR08
    PR07 --> PR08

    PR08 --> PR09["PR-09 Sidebar + Outline + Tabs + Search M2 (Review)"]
    PR09 --> PR10["PR-10 Source + Split + LivePreview M3 (Review)"]
    PR06 --> PR10

    PR10 --> PR11["PR-11 Clipboard PNG paste E2E (Review)"]
    PR11 --> PR12["PR-12 Hyprland L3 verify-m1/m2/m3 suite (Review)"]

    PR12 --> PR13["PR-13 Linux fcitx5 IME + multi-DPI (Review)"]
    PR12 --> PR14["PR-14 Win11+WSL2 and macOS hardware (Review)"]
    PR12 --> PR15["PR-15 200 KB soak + GPU LRU + Plan B telemetry (Review)"]

    PR13 --> PR16["PR-16 Golden Oracle retirement + v1.0 release (Review)"]
    PR14 --> PR16
    PR15 --> PR16
```

## Perf measurement protocol applied to every PR

Every perf box in this plan follows the same reporting rules so numbers stay trustworthy.

1. Record `uptime` and `nproc` before measuring. Stop background load or interleave before and after runs.
2. Measure the trunk baseline first before running the PR measurement. For new subsystems with no prior trunk code, record the Spike 1 to 6 reference from [`docs/research/mygo-pure-go-spike-report.md`](../research/mygo-pure-go-spike-report.md) as the anchor and record the PR's measurement as the new trunk baseline.
3. Run at least 5 repetitions (`-count=5` for `go test -bench`, 5 iterations for CLI or startup probes) and report the median, min-to-max range, error count (`0` required), confirmation that the work ran inside the timed region, and the observed limiter.
4. Keep the primary metric in the PR body and attach raw run logs or profiles in the PR notes.

---

## Phase G1: Module gates, `internal/fs`, and `internal/render`

### PR-01. Pure-Go module skeleton, static invariant gates, and cross-build script

- [x] **Depends on:** `master` trunk baseline commit (`254a102`).
- [x] **Files:** `go.mod`, `go.sum`, `cmd/spanmd/main.go`, `cmd/spanmd/main_test.go`, `cmd/spmdctl/main.go`, `cmd/spmdctl/main_test.go`, `scripts/check-gates.sh`, `AGENTS.md`, `.agents/skills/spanmd/` (`kb u`).
- [x] **Change:** Initialize `module spanmd` (`go 1.27.4`) pinning `github.com/egoist/mygo@v1.0.0-beta.10`, `github.com/polestorm/gomathgo@v0.0.0-20261202113617-650a163ea8d8`, and `github.com/zkrebbekx/go-mermaid@v0.1.6`. Create minimal `--version`/`--help` stubs for `cmd/spanmd` and `cmd/spmdctl`. Build `scripts/check-gates.sh` enforcing package DAG import rules (`I3`, `I6`, `I7`), `go list -deps ./cmd/spanmd` zero JS/Wasm/gotreesitter ban, `CGO_ENABLED=0` tests, `CGO_ENABLED=1 -race` tests, three-target `CGO_ENABLED=0` builds with byte-size SLA checks, and read-only `archive/rust-gpui/Cargo.toml` `cargo metadata` validation. Correct `CGO_ENABLED=0 go test -race` in `AGENTS.md` and `.agents/skills/spanmd/references/commands.md`.
- [x] **Result you see:** Running `./scripts/check-gates.sh` passes every static gate and outputs `bin/spanmd`, `bin/spanmd.exe`, `bin/spanmd-darwin-arm64`, and `bin/spmdctl`.
- [x] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` and `CGO_ENABLED=1 go test -race -count=1 ./...` pass. Synthetic `I3` scratch violation (`cmd/spanmd/violation_tmp.go` calling `os.ReadFile`) failed `./scripts/check-gates.sh` with exit 1 (`FAIL [I3]`) and passed cleanly after removal.
- [x] **Live:** `./scripts/check-gates.sh` exited 0; `./bin/spanmd --version` printed `spanmd 0.1.0-dev`; `./bin/spmdctl --help` printed usage; `file` confirmed ELF 64-bit x86-64 (`bin/spanmd`, `bin/spmdctl`), PE32+ x86-64 (`bin/spanmd.exe`), and Mach-O 64-bit arm64 (`bin/spanmd-darwin-arm64`).
- [x] **Perf:** Host `uptime` `11:12:08 up 12 days, 22:13, load average: 2.48, 1.19, 0.87`, `nproc = 8`. Trunk stub sizes (`stat -c%s`): `bin/spanmd = 1,519,776 B (1.45 MiB)`, `bin/spanmd.exe = 1,666,560 B (1.59 MiB)`, `bin/spanmd-darwin-arm64 = 1,587,730 B (1.51 MiB)`, `bin/spmdctl = 1,527,968 B (1.46 MiB)`. 5 fresh `linux/amd64` build runs: median `108.95 ms` (range `103.20..127.57 ms`). `go list -deps ./cmd/spanmd` zero banned deps.
- [x] **Review gate:** Not review-gated (build and verification gate infrastructure only).

### PR-02. `internal/fs` WorkspaceFs, line-ending fidelity, asset resolution, and WSL2 PollWatcher

- [x] **Depends on:** PR-01 (branches independently from `master`).
- [x] **Files:** `internal/fs/types.go`, `internal/fs/line_ending.go`, `internal/fs/path.go`, `internal/fs/gitignore.go`, `internal/fs/local.go`, `internal/fs/wsl.go`, `internal/fs/poll_watcher.go`, `internal/fs/fs_test.go`, `internal/fs/bench_test.go`, `scripts/verify-fs-live.sh`.
- [x] **Change:** Implement `WorkspaceFs`, `LocalFs`, `WinUncWslFs` (`\\?\` and `\\?\UNC\` stripping, `\\wsl.localhost\<Distro>\` and `\\wsl$\<Distro>\` root preservation, root-relative `/assets/...` mapping inside WSL distro root, 2s-timeout `wsl.exe -l -q` enumeration), `LineEnding` (`LF`, `CRLF`, `MIXED`), atomic writes preserving symlinks, `SavePastedImage` (`./assets/paste-<ts>-<hash>.png`), `.gitignore`-pruned bounded `ListDir` (`MaxDepth=6`, `MaxEntries=5000`), `ResolveAsset` (`AssetLocal`, `AssetDataURI`, `AssetExternal`), `mygo.WatchFiles` local watching, and `PollWatcher` (`750 ms` default, `500` to `1000 ms` configurable). Port every test case from [`archive/rust-gpui/crates/spanmd-fs/tests/integration.rs`](../../archive/rust-gpui/crates/spanmd-fs/tests/integration.rs).
- [x] **Result you see:** `internal/fs` passes 14/14 ported + new unit tests (plus `TestLiveFsExternalHarness` live harness) with zero imports of `mygo/ui`, `internal/doc`, `internal/render`, or `internal/ui`.
- [x] **Unit:** `CGO_ENABLED=0 go test -count=1 ./internal/fs` (`0.754s`, 14 pass + 1 env-gated live harness skip) and `CGO_ENABLED=1 go test -race -count=1 ./internal/fs` (`1.765s`) pass. `./scripts/check-gates.sh` passes all 6 gates.
- [x] **Live:** `./scripts/verify-fs-live.sh` passed (`TestLiveFsExternalHarness` `0.55s`): compiled standalone Go probe against `internal/fs`, verified external in-place edit, external atomic `mv` rename, external `PollWatcher` trigger, zero ignored `.git`/`node_modules` events, symlink preservation, zero `.spanmd-tmp-*` leftovers, and 0-byte diff on `LF`/`CRLF`/`MIXED` round-trips.
- [x] **Perf:** Host `uptime` `11:17:33 up 12 days, 22:19, load average: 0.64, 0.80, 0.80`, `nproc = 8` (`i5-9300H`). 5 runs (`CGO_ENABLED=0`, 0 errors, 0 ignored dirs opened): `BenchmarkListDir` median `1.1901 ms/op` (`1,190,144 ns/op`, range `1.1562..1.2310 ms/op`, `1,072,681 B/op`, `8,695 allocs/op`, limiter `linux.Syscall6` `28.89%` flat + `filepathlite.Clean`/`strings.Join`); `ReadDocument200KB` median `0.1965 ms/op` (range `0.1946..0.1985 ms/op`, `1042.49 MB/s`, limiter `utf8.Valid` `26.30%` + `DetectLineEnding` `21.10%` + `Syscall6` `10.06%`); `WriteDocument200KB` median `0.1082 ms/op` (range `0.1068..0.1092 ms/op`).
- [x] **Review gate:** Not review-gated (headless storage layer with no UI change).

### PR-03. `internal/render` zero-alloc Precheck and 4-tier native LaTeX degradation pipeline

- [x] **Depends on:** PR-01 (branches independently from `master`).
- [x] **Files:** `internal/render/types.go`, `internal/render/precheck.go`, `internal/render/color.go`, `internal/render/degrade.go`, `internal/render/eaw.go`, `internal/render/math_sobek_planb.go`, `internal/render/precheck_test.go`, `internal/render/degrade_test.go`.
- [x] **Change:** Implement `Precheck(latex string)` (single-pass zero-regex byte/rune scanner keeping `gomathgo` native commands `\boxed`, `\cancel`, `\cancelto`, `\bm`, `\boldsymbol`, `aligned`/`align`/`pmatrix`, STIX Greek/Math Unicode, and xcolor closed-set colors on `TierDirect`), `WithExplicitColor(svgBytes, fgHex)` preserving non-`currentColor` hex colors, `[RGB]` vs `[rgb]` color model handling, and the 4-tier math router (`TierDirect`, `TierDegradeRender` 4-pass stateless `\tag`/`\tag*` extraction to `RowTags` + `#hex` sentinel rewrite + wrapper stripping with `DegradeNotes` + CJK `ZZSPMDkZZ` slot `<text>` injection with `+0.25em` trailing-space compensation and outer `<mstyle mathcolor="#faXXXX">`, `TierSourcePill`, `TierErrorCard`). Reserve `math_sobek_planb.go` behind `//go:build math_sobek_planb` with zero `sobek` imports.
- [x] **Result you see:** All corpus formula categories route deterministically, CJK and `#hex`/`[RGB]`/`[HTML]` colors render with explicit SVG `<text>` and colors, and repeated `\tag{1}` renders produce byte-identical SVG and `RowTags`.
- [x] **Unit:** `CGO_ENABLED=0 go test -count=1 ./internal/render` (`0.213s`) and `CGO_ENABLED=1 go test -race -count=1 ./internal/render` (`1.937s`) pass, covering 22 Precheck cases (`0 allocs/op` on ASCII, CJK, and `\tag`), 18 corpus formulas, 3x `\tag{1}` idempotency, subscript font scaling, `+0.25em` trailing space compensation, outer `<mstyle>` wrapper, 8-goroutine race stress, and `./scripts/check-gates.sh`.
- [x] **Live:** `TestDarkThemeMathVisualBaselineAndNoDeadlock` (`ui.NewTesterWith(..., 940, 960, Dark: true)`) completed in `0.11s` under 15s watchdog (`940 x 960` PNG verified): `INLINE_BASELINE_DIFF=0.00 px` (`74.30` vs `74.30`), inline `lightPx=114 / 36`, all block formulas `lightPx=63..412 > 0`, `\textcolor{#ff6b6b}` `redPx=116 > 0`, tag bands `mutedPx=31 / 62 > 0`.
- [x] **Perf:** Host `uptime` `11:23:06 up 12 days, 22:24, load average: 1.34, 0.99, 0.87`, `nproc = 8` (`i5-9300H`). 5 runs (`CGO_ENABLED=0`, 0 errors): `Precheck_ASCII_Simple` median `12.31 ns/op` (`12.13..12.47 ns`, `0 B/op`, `0 allocs/op`); `Precheck_ASCII_BoxedAligned` `106.80 ns/op` (`0 allocs`); `Direct_Simple` `71.50 us/op` (`71.19..72.57 us`); `Direct_Sum` `167.51 us/op` (`167.04..169.28 us`); `Degrade_InlineCJK` `70.31 us/op` (`69.96..118.32 us`); `Degrade_Tag1` `84.46 us/op` (`82.76..84.70 us`); `Degrade_HexColorCJK` `131.45 us/op` (`130.49..132.64 us`); `Degrade_AlignedCJK` `422.50 us/op` (`417.96..428.64 us`, CPU profile limiter `strconv.ftoa64` `13.20%` cum + `opentype.(*charstring).run` `12.54%` cum + `runtime.concatstrings` `7.92%` cum); `SourcePill_Mhchem` `146.60 ns/op`; `ErrorCard_Syntax` `1.99 us/op`.
- [x] **Review gate:** Not review-gated directly (visual screenshot review happens in PR-04 once Mermaid and full `RenderEngine` join the same dark baseline PNG).

### PR-04. `internal/render` go-mermaid, ByteLRU, RenderEngine facade, and Phase G1 visual + RSS gate

- [x] **Depends on:** PR-03.
- [x] **Files:** `internal/render/types.go`, `internal/render/mermaid.go`, `internal/render/cache.go`, `internal/render/engine.go`, `internal/render/mermaid_test.go`, `internal/render/engine_test.go`, `internal/render/visual_baseline_test.go`, `scripts/render_rss_probe.go`, `scripts/verify-render-rss.sh`.
- [x] **Change:** Implement `go-mermaid@v0.1.6` dark/light SVG rendering across all 8 diagram families (`flowchart` ASCII/CJK, `sequence`, `class`, `state`, `er`, `gantt`, `pie`) plus YAML frontmatter with syntax-error `IsFallback` handling, bounded contiguous index-backed `byteLRU` (`512` math / `128` Mermaid) keyed by `(sha256(latex), display, MeasureEpoch)`, and unified `RenderEngine` (`EngineService`) hiding all `gomathgo` and `go-mermaid` types behind `internal/render`. Add `scripts/render_rss_probe.go` and `scripts/verify-render-rss.sh` to measure fresh-process cold initialization and `/proc/self/status` `VmRSS`.
- [x] **Result you see:** `RenderEngine` renders all 12 math categories and all 8 Mermaid families to dark-canvas PNG baselines under 15 s with zero deadlocks, zero unsupported SVG elements, and zero JS/Wasm dependencies.
- [x] **Unit:** `CGO_ENABLED=0 go test -v -count=1 ./internal/render` (`0.407s`) and `CGO_ENABLED=1 go test -race -count=1 ./internal/render` (`4.496s`) pass, including 512-entry LRU eviction (`x+0` MRU retention / `x+1` eviction), `MeasureEpoch` isolation, concurrent `RenderMath`/`RenderMermaid` race stress, `ui.ParseSVG` validation (`unsup=[]`, `foreignObject=false`, `filter=false`) across all 8 Mermaid families (dark & light) plus frontmatter, and invalid/empty Mermaid fallback. `./scripts/check-gates.sh` passes all 6 gates.
- [x] **Live:** `./scripts/verify-render-rss.sh` exited 0 (`I7` `go list -deps` clean, 0 errors): 5 fresh cold processes completed cleanly and generated dark PNG baselines under the 15s watchdog (`0.23s`): `pr04-dark-math-baseline.png` (`980 x 990` PNG, `INLINE_BASELINE_DIFF=0.00 px`, `lightPx=114/36` inline, `63..611` display, `#ff6b6b`/`[RGB]` `redPx=200`, tag bands `mutedPx=41/86`, `lastCardBottom=943.8 / 990`) and `pr04-dark-mermaid-baseline.png` (`1280 x 1300` PNG, all 8 diagrams `fgPx=710..26518 > 50`, `fallbackBottom=1269.0 / 1300`).
- [x] **Perf:** Host `uptime` `11:33:28 up 12 days, 22:34, load average: 1.14, 1.39, 1.27`, `nproc = 8` (`i5-9300H`). 5 cold `./scripts/verify-render-rss.sh` runs (0 errors): `cold_init_ms` median `0.939 ms` (`0.867..1.764 ms <= 5 ms`), `post_corpus_rss_mib` median `11.15 MiB` (`11.14..13.15 MiB <= 20 MiB`, `HeapAlloc 2.90..2.91 MiB`), `post_100_rss_mib` median `14.12 MiB` (`13.91..15.56 MiB`, `HeapAlloc 1.39 MiB`). 5-run `CGO_ENABLED=0` benchmarks (0 errors): `BenchmarkRender_CacheHit` median `394.0 ns/op` (range `383.8..400.9 ns/op <= 1 us`, `208 B/op`, `1 allocs/op`, CPU profile limiter `sha256.blockAVX2` `31.02%` flat + `sha256.(*Digest).Sum` `39.57%` cum + `time.runtimeNow` `7.49%` flat); `BenchmarkMermaid_FlowchartCJK` median `43.589 us/op` (range `42.851..44.541 us/op <= 500 us`, `~27,451 B/op`, `420 allocs/op`, CPU profile limiter `runtime.mallocgc` `16.26%` cum + `runtime.growslice` `7.39%` cum + `fmt.(*pp).printArg` `4.93%` cum).
- [x] **Review gate:** Approved on 2026-12-10 (`pr/04-render-mermaid-engine` `5a8986e` -> `master`). Upstream `go-mermaid@v0.1.6` `er_diagram` label/stem overlap is accepted as a known minor visual quirk with legible unclipped text (no v1 workaround).

---

## Phase G2: `internal/doc`, `internal/automation`, and `internal/ui` desktop parity (M1 to M3)

### PR-05. `internal/doc` DocumentSession, incremental AST, Outline, Search, ScrollSync, and formatting

- [x] **Depends on:** PR-01 (branches independently from `master`).
- [x] **Files:** `internal/doc/mode.go`, `internal/doc/session.go`, `internal/doc/outline.go`, `internal/doc/search.go`, `internal/doc/scroll_sync.go`, `internal/doc/formatting.go`, `internal/doc/session_test.go`, `internal/doc/bench_test.go`.
- [x] **Change:** Implement `EditorMode` (`ModeRead`, `ModeSource`, `ModeSplit`, `ModeLivePreview`), `DocumentSession` owning `*editor.Buffer`, `*editor.State`, and `*parser.Document` (`parser.Default | parser.ExtDollarMath | parser.ExtFrontmatter`), `SerializedBytes`/`SerializedString` preserving per-line `LF`/`CRLF`/`MIXED` endings via `Buffer.WriteTo`, zero-alloc `ClampByte`, incremental `ApplyEdit` (`AST.Edit` + `\r` normalization) and `SyncASTIfNeeded`, `ApplyExternalReload` via bounded Myers diff + shared trailing-newline trim + `Buffer.EditRemote(...)` without polluting local Undo history (`I2`), monotonic `advanceLineCursor` outline & `BlockSpans` updates, case-insensitive UTF-8 `unicode.SimpleFold` `Search` with wrap-around, `O(log N)` block-offset `ScrollSync`, and `bold`/`italic`/`inline_code`/`strikethrough` toggles ported from [`archive/rust-gpui/crates/spanmd-core/src/buffer/formatting.rs`](../../archive/rust-gpui/crates/spanmd-core/src/buffer/formatting.rs).
- [x] **Result you see:** Editing, formatting, external reload, outline navigation, search, and scroll sync all operate against one `*editor.Buffer` source of truth while leaving untouched `LF`, `CRLF`, and `MIXED` line endings intact.
- [x] **Unit:** `CGO_ENABLED=0 go test -v -count=1 ./internal/doc` (`0.039s`) and `CGO_ENABLED=1 go test -race -count=1 ./internal/doc` (`1.324s`) pass, verifying `EditRemote` preserves local `CanUndo()` stack, untouched CRLF/MIXED lines remain byte-identical, outline extraction covers ATX/Setext headings with UTF-8/CJK offsets and slug deduplication, search handles empty/multi-match/wrap/CJK cases, scroll sync maps blocks monotonically, and formatting toggles bold/italic/code/strikethrough cleanly. `./scripts/check-gates.sh` passes all 6 gates.
- [x] **Live:** `TestLiveSession200KBWorkflow` (`CRLF` `0.02s` and `MIXED` `0.02s`) passed: loaded 200 KB mixed CJK/ASCII fixtures, inserted mid-document text, toggled tail bold, applied external `ApplyExternalReload` to an earlier section preserving local `CanUndo()`, ran `Undo` and `Redo`, jumped outline headings, ran CJK search, and verified untouched suffix lines retained byte-identical endings.
- [x] **Perf:** Host `uptime` `11:49:03 up 12 days, 22:50, load average: 1.66, 1.49, 1.23`, `nproc = 8` (`i5-9300H`). 5 runs (`CGO_ENABLED=0`, 0 errors): `BenchmarkDocParse200KB` median `4.0061 ms/op` (range `3.9722..4.2558 ms/op <= 5 ms`, `51.19 MB/s`, `5,934,069 B/op`, `7,013 allocs/op`, CPU limiter `parser.(*blockParser).openNewBlocks` `17.77%` cum + `rope.Build` `15.74%` cum); `BenchmarkDocIncrementalAST200KB` (`AST.Edit` + `refreshDerived`) median `0.6111 ms/op` (`611.13 us/op`, range `0.6077..0.6186 ms/op <= 1 ms`, `1,458,292 B/op`, **`6 allocs/op <= 10`**, CPU limiter `parser.(*Document).edit` `44.00%` cum + `syncTopBlocksInPlace` `17.14%` cum); `BenchmarkDocIncrementalEdit200KB` (full `ApplyEdit` including `Buffer.Edit`) median `0.6185 ms/op` (`618.49 us/op`, range `0.6114..0.6906 ms/op <= 1 ms`, `1,466,702 B/op`, `29 allocs/op` with `0` inside `internal/doc` vs `~23` MyGo rope/undo + `6` parser, CPU limiter `parser.(*Document).edit` `46.45%` cum); `BenchmarkDocSyncASTViaBufferEdit200KB` median `0.8575 ms/op` (range `0.8495..0.9319 ms/op <= 1 ms`).
- [x] **Review gate:** Not review-gated (pure document model with no UI change).

### PR-06. `internal/doc` LivePreview projector with fixed-width table blocks

- [x] **Depends on:** PR-05.
- [x] **Files:** `internal/doc/live_preview.go`, `internal/doc/table_block.go`, `internal/doc/scroll_sync.go`, `internal/doc/live_preview_test.go`.
- [x] **Change:** Implement `LivePreviewProjector` (`DefaultLivePreviewProjector`) computing `SetLineStyles` (headings, code blocks) + `LineBackgrounds`, `SetReplacements` (inline `**`, `*`, `` ` ``, non-auto links, `$...$` folded outside the active cursor line range with atomic `KeyLeft`/`KeyRight` crossing), `SetBlocks` (display `$$...$$`, Mermaid, interactive task checkboxes, bullet dot replacements, and fixed-column-width GFM tables via `TableColumnWidths` + `BuildFixedWidthTableBlock` using explicit pixel widths with zero `Width(0)+Grow(1)` per Pitfall 4), monotonic `advanceLineCursor` projection (Pitfall 7), and `ActiveBlockIndex` / `ActivateBlock` / `StepPrevBlock` / `StepNextBlock` tracking across Enter-created blank lines.
- [x] **Result you see:** Moving the cursor into a Markdown block expands raw syntax immediately, moving out folds it into styled text or blocks, and embedded GFM tables measure at natural height (`133.00 px`, well within `80` to `160 px`).
- [x] **Unit:** `CGO_ENABLED=0 go test -v -count=1 ./internal/doc` (`0.163s`) and `CGO_ENABLED=1 go test -race -count=1 ./internal/doc` (`2.050s`) pass, verifying CJK column-width weighting, CJK inline/heading fold span accuracy, task checkbox `[ ]`/`[x]` toggle offsets, `ActiveBlockIndex` Enter-blank-line tracking + `ActivateBlock`/`StepPrevBlock`/`StepNextBlock`, and zero `Width(0)+Grow(1)` in `table_block.go`. `./scripts/check-gates.sh` passes all 6 gates.
- [x] **Live:** `TestLivePreviewDarkVisualAndTableHeight` (`0.12s`) mounted `editor.View` with `DefaultLivePreviewProjector` in `ui.NewTesterWith(..., 960, 720, ui.TesterOptions{Dark: true})`: verified programmatic `Select + Refresh` fold (Pitfall 3), real keyboard `KeyUp`/`KeyDown` heading expand/fold, `KeyEnd`+`KeyEnter` blank-line tracking + `Undo`, atomic `$E = mc^2$` `KeyRight`/`KeyLeft` stepping, real `tt.Click("Task unchecked")` toggling `- [x] 验证定宽表格块高度`, zero `tt.Untracked()` reads, measured GFM table block height **`133.00 px`** (`lines [4,9)` in `80..160 px`), and saved `960 x 720` PNG (`brightPx=14084`).
- [x] **Perf:** Host `uptime` `13:29:09 up 13 days, 30 min, load average: 1.31, 1.33, 1.51`, `nproc = 8` (`i5-9300H`). 5 runs (`CGO_ENABLED=0`, 0 errors): `BenchmarkLivePreviewProject200KB` median **`1.3753 ms/op`** (`1,375,295 ns/op`, range `1.3577..1.3853 ms/op <= 2.0 ms`, `3,167,144 B/op`, `2,061 allocs/op`, CPU limiter `DefaultLivePreviewProjector.Project.func1-range1` `29.81%` cum + `runtime.scanObject` `23.08%` cum + `parser.(*Document).edit` `22.60%` cum + `projectInlines.func1` `11.06%` cum).
- [x] **Review gate:** Approved 2026-12-10 (delegated review gate sign-off on pr/06-doc-live-preview 1dc6c67; 133.00 px fixed-width table, 1.3753 ms/op 200 KB projection, 6 gates + -race green; keeping task-list '- ' prefix before interactive checkbox noted as minor non-blocking detail for PR-10).

### PR-07. `internal/automation` and `cmd/spmdctl` IPC bridge over MyGo `plugins/automation`

- [x] **Depends on:** PR-01 (branched from `master` after PR-06 approval).
- [x] **Files:** `internal/automation/semantic_ids.go`, `internal/automation/protocol.go`, `internal/automation/mygo_client.go`, `internal/automation/bridge.go`, `internal/automation/bootstrap_unix.go`, `internal/automation/bootstrap_other.go`, `internal/automation/bridge_test.go`, `cmd/spmdctl/main.go`, `cmd/spmdctl/main_test.go`, `scripts/verify-spmdctl-live.sh`.
- [x] **Change:** Define all 9 canonical `SemanticId` constants (`I4`), exact Rust-compatible NDJSON wire types (`ping`, `state`, `bounds [semantic_id]`, `action <name>`, plus `capture <out.png>`), and `AppStateSnapshot` matching all 23 JSON keys in [`archive/rust-gpui/crates/spanmd-automation/src/lib.rs`](../../archive/rust-gpui/crates/spanmd-automation/src/lib.rs) (stdlib-only, zero `mygo` imports). Implement `automation.Bridge` + double-buffered `Registry` serving `SPANMD_SOCK` and querying MyGo `plugins/automation` (`MYGO_AUTOMATION`) via `MyGoClient` (`tree`, `idle`, `capture`, `windows`). Implement Unix one-shot `syscall.Exec` bootstrap (`BootstrapMyGoEnv`) so `--automation-sock` or `SPANMD_SOCK` automatically sets `MYGO_AUTOMATION` before `plugins/automation.init()`. Implement full `cmd/spmdctl` accepting `--sock` before or after subcommands and `SPANMD_SOCK` env fallback.
- [x] **Result you see:** `bin/spmdctl` queries state, bounds, actions, and PNG captures over `SPANMD_SOCK` with exact JSON parity to the Rust Golden Oracle CLI (`bin/spmdctl` `3.30 MiB`).
- [x] **Unit:** `CGO_ENABLED=0 go test -v -count=1 ./internal/automation ./cmd/spmdctl` (`0.019s` + `0.004s`) and `CGO_ENABLED=1 go test -race -count=1 ./internal/automation ./cmd/spmdctl` (`5.103s` + `1.019s`) pass (Golden Oracle 23-key parity + `open_tabs:[]`, concurrent double-buffered frame swaps, `Bridge` + mock `MYGO_AUTOMATION` `idle`/`tree`/`capture`, persistent multi-line NDJSON error recovery, `syscall.Exec` one-shot bootstrap + loop guard, `--sock` before/after + `SPANMD_SOCK` fallback, PNG capture write + disk cleanup). `./scripts/check-gates.sh` passes all 6 gates + Windows/macOS test cross-compile.
- [x] **Live:** `./scripts/verify-spmdctl-live.sh` passed (`ping` CLI/`SPANMD_SOCK` env, 23-key `state` JSON check, sorted `bounds` + `bounds editor.canvas --sock ...`, `bounds missing.id` non-zero error exit, `action window.force_repaint` invoking `idle`/`Settle()` and incrementing `frame_seq`, `capture` writing valid `89 50 4e 47 0d 0a 1a 0a` PNG on disk, and clean Unix socket removal on `SIGTERM`).
- [x] **Perf:** Host `uptime` `13:46:31 up 13 days, 48 min, load average: 1.21, 1.29, 1.17`, `nproc = 8` (`i5-9300H`). Live CLI `./scripts/verify-spmdctl-live.sh --perf` (5 runs x 100 consecutive subprocess calls, 0 errors): `bin/spmdctl state` median **`1.579 ms/op`** (`1.566..1.822 ms/op <= 5.0 ms`) and `bin/spmdctl bounds` median **`1.675 ms/op`** (`1.666..1.680 ms/op <= 5.0 ms`). Go in-process 5-run RPC (`CGO_ENABLED=0`): `BenchmarkBridgeStateRPC` median **`93.059 us/op`** (`53 allocs/op`) and `BenchmarkBridgeBoundsRPC` median **`147.132 us/op`** (`94 allocs/op`; CPU profile limiters `syscall/linux.Syscall6` `21.88%`, `runtime.futex` `5.80%`, `runtime.scanObject` `4.69%` flat / `10.71%` cum).
- [x] **Review gate:** Not review-gated (CLI and IPC bridge protocol only; matches frozen Golden Oracle schema).

### PR-08. `internal/ui` RenderBridge, ThemeTypography, EditorController, and Read-mode shell (`cmd/spanmd` M1 parity)

- [x] **Depends on:** PR-02, PR-04, PR-05, PR-07.
- [x] **Files:** `go.mod`, `go.sum`, `internal/ui/typography.go`, `internal/ui/theme.go`, `internal/ui/editor_controller.go`, `internal/ui/render_bridge.go`, `internal/ui/actions.go`, `internal/ui/workspace_model.go`, `internal/ui/read_pane.go`, `internal/ui/shell.go`, `internal/ui/ui_m1_test.go`, `cmd/spanmd/main.go`, `cmd/spanmd/main_test.go`, `internal/automation/bridge.go`, `internal/automation/mygo_client.go`, `internal/automation/bridge_test.go`.
- [x] **Change:** Implement `ThemeTypography` (`I5`), `EditorController.SelectAndRefresh` (Pitfall 3 guard), `RenderBridge` (`I6` sole safe SVG draw gateway with 256-entry `(hash, display, fgHex)` GPU `*ui.SVG` handle LRU, `WithExplicitColor` + `ui.Image`/`p.Image`, inline `markdown.InlineObject`, 4-state display math cards including 3-column symmetric `RowTags` + `DegradeNotes` + `TierSourcePill` + `TierErrorCard`, Mermaid diagram cards, and async local/`data:` image loading via `WorkspaceFs.ResolveAsset`), `WorkspaceModel`, Menu/Root-mounted global shortcuts (Pitfall 5 guard), and `cmd/spanmd` main window (`app_id == "spanmd"`, title `<filename>[*] [<Mode>] - SpanMD`, `SemanticId` keys for `editor.canvas`, `editor.preview_pane`, `editor.mode_badge`, `statusbar.root`, Read-mode IPC mutation guard). Added `settleMyGo` timeout fallback + `isSemanticKey` struct-key filter in `internal/automation`. Ran `CGO_ENABLED=0 go mod tidy`.
- [x] **Result you see:** Launching `bin/spanmd <file.md>` opens a native Wayland Vulkan DMA-BUF window titled `<filename> [Read] - SpanMD` showing CJK text, GFM tables, math formulas, Mermaid diagrams, and local/`data:` images, fully introspectable by `bin/spmdctl`.
- [x] **Unit:** `CGO_ENABLED=0 go test -v -count=1 ./internal/ui ./cmd/spanmd` (`0.136s` / `0.003s`) and `./scripts/check-gates.sh` pass all 6 gates (`cmd/spanmd 0.008s / 1.021s -race`, `cmd/spmdctl 0.010s / 1.029s -race`, `internal/automation 0.029s / 5.116s -race`, `internal/doc 0.239s / 2.359s -race`, `internal/fs 0.758s / 1.782s -race`, `internal/render 0.492s / 5.002s -race`, `internal/ui 0.137s / 1.507s -race`), plus Windows/macOS test cross-compiles and zero banned/unsafe imports.
- [x] **Live:** Real Hyprland 0.57.2 isolated background workspace 99 (`active_ws == 3` unchanged, zero focus steal): `xwayland == false`, `class == "spanmd"`, `title == "m1-read-fixture.md [Read] - SpanMD"`, `spmdctl state` (`active_file` ending `m1-read-fixture.md`, `line_ending == "LF"`, `editor_mode == "read"`, `block_count == 8`, `dirty == false`, `frame_seq == 6`), bounds (`editor.canvas 1896x962`, `editor.preview_pane 1896x962`, `editor.mode_badge 58x26`, `statusbar.root 1896x28`), Read-mode IPC guard rejected `editor.insert:blocked` without setting `dirty`, lossless `1896x1026` PNG (`88,247 B`) verified visually (bright inline/display CJK math, `\tag{1}`, `#ff6b6b` coral red, `TierSourcePill`, dark Mermaid flowchart, GFM table, async local teal PNG & inline orange `data:` PNG), and clean process/socket teardown.
- [x] **Perf:** Host `uptime` `14:08:50 up 13 days, 1:10, load average: 1.43, 1.34, 1.24`, `nproc = 8` (`i5-9300H`). Three-target `CGO_ENABLED=0` release binaries: `bin/spanmd` **`15.87 MiB`** (`16,642,311 B <= 18.00 MiB`), `bin/spanmd.exe` **`16.64 MiB`** (`17,445,888 B <= 19.00 MiB`), `bin/spanmd-darwin-arm64` **`14.93 MiB`** (`15,659,186 B <= 17.00 MiB`), `bin/spmdctl` **`3.30 MiB`** (`3,461,280 B`). Real Hyprland GPU Vulkan DMA-BUF (`MYGO_FRAME_STATS=all`, `AR24`) steady-state non-GC frames 3..8: `[0.6, 1.1, 0.7, 4.3, 4.2, 0.3] ms` -> median **`0.90 ms`** (`<= 8.3 ms` SLA).
- [x] **Review gate:** Approved 2026-12-10 (user direct review gate sign-off on pr/08-ui-m1-read-shell 16cbe44; real Hyprland 0.57.2 dark Read-mode screenshot verified, Vulkan DMA-BUF steady-state non-GC median 0.90 ms <= 8.3 ms, release binaries 15.87 / 16.64 / 14.93 MiB, 6 gates + -race green; go-mermaid dark canvas subtle lighter background inside card noted as minor non-blocking detail).

### PR-09. Workspace chrome: sidebar file tree, outline panel, multi-tabs, and document search (M2 parity)

- [x] **Depends on:** PR-08.
- [x] **Files:** `internal/ui/actions.go`, `internal/ui/workspace_model.go`, `internal/ui/read_pane.go`, `internal/ui/sidebar.go`, `internal/ui/outline_panel.go`, `internal/ui/tabs_bar.go`, `internal/ui/search_bar.go`, `internal/ui/shell.go`, `cmd/spanmd/main.go`, `internal/ui/{sidebar,outline_panel,tabs_bar,search_bar,ui_m2}_test.go`.
- [x] **Change:** Implemented collapsible `workspace.sidebar` (async `WorkspaceFs.ListDir` with `.gitignore` pruning and directory/file click-to-open), `workspace.outline` (heading tree with `Alt+Up`/`Alt+Down` and `outline.jump:<idx>` via `EditorController.MoveCaretAndRefresh` + `ScrollToAnchor`), `tabs.bar` (`tabBook` multi-document tabs with `Ctrl+Tab`/`Ctrl+Shift+Tab`/`Ctrl+W`, normalized path dedup, and dirty `*` badge), `search.bar` (`ui.Show`-pruned `Ctrl+F` bar with `ui.TextInput`, `Enter`/`Shift+Enter`/`F3`/`Shift+F3`/`Esc`, live match counter, and active match selection), M2 `Shell` toolbar (`toolbar.toggle_sidebar`, `toolbar.search`, `toolbar.toggle_split`, `toolbar.toggle_outline`), and `WatchCoordinator` clean-buffer `EditRemote` hot-reload (preserving local Undo) + dirty-buffer non-destructive warning + `AssetRevSig` local image cache invalidation. Fixed lock ordering (`collectSignalsAndSnapshotLocked` + out-of-lock `applySignals` + `atomic.Pointer` `markdownView`) so synchronous MyGo signal flushes never re-enter `m.mu`.
- [x] **Result you see:** Opening a folder in `bin/spanmd` displays the filtered file tree, outline, tab bar, and search bar; keyboard shortcuts toggle panels, switch tabs, jump headings, search matches, and hot-reload external file and image updates cleanly.
- [x] **Unit:** `./scripts/check-gates.sh` (`b6135bb`, exit 0): all 6 gates (`I7` zero banned deps, DAG boundaries, static `I3`/`I6`/Pitfall 3/4, `go vet`, `CGO_ENABLED=0 go test -count=1 ./...` including 11/11 `internal/ui` tests in `0.523s` with zero `Untracked()`/`OwnedWrites()`/`StaticEffects()`, `CGO_ENABLED=1 go test -race -count=1 ./...` in `2.533s` for `internal/ui`, and Golden Oracle intact).
- [x] **Live:** Real Hyprland background workspace 99 (`HYPRUSE_BACKGROUND=1 HYPRUSE_CONFINE=launched`, `b6135bb`): `xwayland == false`, `class == "spanmd"`, 21 semantic nodes including non-zero bounds on all 10 required IDs, zero ignored files (`ignored_dir/`, `*.secret.md`, `node_modules/`) exposed; real `hypruse keyboard` verified `ctrl+shift+b`, `ctrl+shift+o`, `ctrl+f` + `"Mermaidx"` (`0` matches) + `BackSpace` (`4` matches) + `F3` (`2/4`) + `shift+F3` (`1/4`) + `Escape` (`search.bar` pruned), `alt+Down` (`cursor_line == 4`), `file.open:second.md` + `ctrl+Tab` + `ctrl+w`; external hot-reload updated `outline_count == 2` and flipped `assets/sample.png` in preview from blue (`7648 px` -> `0`) to orange (`0` -> `7648 px`), verified visually across 3 settled lossless PNGs (`1896x1026`).
- [x] **Perf:** Host `uptime` `15:57:58 up 13 days, 2:59, load average: 1.69, 1.65, 1.22`, `nproc = 8` (`i5-9300H`). 5-run `CGO_ENABLED=0` benchmarks (0 errors): `BenchmarkOpenWorkspace500Files` (500 `.md` + 10,000 ignored in `node_modules/`) median **`3.0209 ms/op`** (`2.9667..3.2464 ms/op`, `1,098,227 B/op`, `5,954 allocs/op`, pprof limiters `syscall/linux.Syscall6` `46.07%` + `mygo.(*fileWatchScan).visit` `34.55%` cum + `os.(*File).ReadDir` `22.51%` cum); `BenchmarkSearchUpdate200KB` median **`2.0330 ms/op`** (`1.9754..2.2287 ms/op <= 5.0 ms`, `1,050,351 B/op`, `3,834 allocs/op`, pprof limiters `doc.FindMatches` `79.41%` cum / `doc.matchFoldRunesAt` `40.44%` cum + `doc.runeFoldEqual` `14.71%` flat + `rope.Text.Line` `13.24%` cum). Three-target stripped `CGO_ENABLED=0` builds: `bin/spanmd` **`16.30 MiB`** (`17,088,775 B <= 18.00 MiB`), `bin/spanmd.exe` **`17.06 MiB`** (`17,888,768 B <= 19.00 MiB`), `bin/spanmd-darwin-arm64` **`15.30 MiB`** (`16,047,858 B <= 17.00 MiB`), `bin/spmdctl` **`3.30 MiB`**. Real Hyprland `MYGO_FRAME_STATS=all` steady-state non-GC frames 3..20 (n=18): median **`1.85 ms`** (range `0.8..7.8 ms <= 8.3 ms` SLA).
- [x] **Review gate:** Approved 2026-12-10 (merged pr/09-ui-m2-workspace-chrome into master; M2 chrome, live Hyprland screenshots, 6 gates + -race, and quiet 5-run benchmarks verified).

### PR-10. Editing modes: Source, Split bidirectional sync, LivePreview integration, and dirty hot-reload guard (M3 core parity)

- [ ] **Depends on:** PR-06, PR-09.
- [ ] **Files:** `internal/ui/source_pane.go`, `internal/ui/split_pane.go`, `internal/ui/live_preview_pane.go`, `internal/ui/shell.go`, `internal/ui/actions.go`, `internal/ui/ui_m3_test.go`.
- [ ] **Change:** Wire all four modes (`Read`, `Source`, `Split`, `LivePreview`) with Menu-mounted global shortcuts (`Ctrl+Shift+E`, `Ctrl+1..4`, `Ctrl+\`) and automatic focus restoration after mode switches (Pitfall 5). Add editor-scoped formatting (`Ctrl+B`, `Ctrl+I`, `Ctrl+E`), `Undo`/`Redo` (`Ctrl+Z`, `Ctrl+Shift+Z`/`Ctrl+Y`), async `Ctrl+S` save via `WorkspaceFs.WriteDocument` preserving `LF`/`CRLF`/`MIXED` untouched lines (`I2`), Split bidirectional scroll and block sync (`editor.source_pane`, `editor.preview_pane`, `editor.preview.block.<n>`), LivePreview active-block mount (`editor.active_block`) with Enter-blank-line stability and Up/Down block stepping, non-destructive dirty-buffer external modification warning (`last_error` containing `"unsaved changes"` without clobbering buffer), and IPC automation actions (`editor.set_cursor`, `editor.select_range`, `editor.activate_block`, `editor.ime_preedit`, `editor.ime_commit`).
- [ ] **Result you see:** Users can cycle across all four modes without losing shortcuts, edit and format Markdown, undo/redo, save LF and CRLF files byte-cleanly, sync Split panes bidirectionally, edit inline in LivePreview, and keep unsaved work safe from external writes.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` and `CGO_ENABLED=1 go test -race -count=1 ./...` pass, covering all mode transitions, `Ctrl+B` context override (bold in editor, sidebar toggle outside editor), Undo/Redo stack, dirty external-write guard, Split sync, and LivePreview key stepping. `./scripts/check-gates.sh` passes.
- [ ] **Live:** Launch `bin/spanmd` on isolated Hyprland workspace with LF and CRLF fixtures. Drive real `hypruse keyboard` keys for Read-mode guard, `Ctrl+2` typing + `Ctrl+B` + `Ctrl+Z` + `Ctrl+Shift+Z` + `Ctrl+S` (verify disk bytes on LF and CRLF), `Ctrl+3` Split `editor.activate_block:2` + CJK IME preedit/commit, `Ctrl+4` LivePreview `End` + `Return` + `Ctrl+Z` + `Up`, dirty external write check, and continuous `Ctrl+Shift+E` cycling (`Split`, `Read`, `LivePreview`, `Split`). Pass predicate requires every `spmdctl state`/`bounds` assertion to pass and settled screenshots for Source, Split, and LivePreview.
- [ ] **Perf:** Measure `MYGO_FRAME_STATS=all` during Split and LivePreview rapid typing and mode cycling on a 200 KB document, plus three-target binary sizes compared against PR-09 trunk baseline. Fail if steady-state non-GC frame exceeds `8.3 ms` or any binary exceeds `18.00 / 19.00 / 17.00 MiB`.
- [ ] **Review gate:** Review-gated. Wait for operator review of Source, Split, and LivePreview interaction behavior and screenshots before proceeding to clipboard paste.

### PR-11. Clipboard PNG paste to `./assets/` and isolated Wayland clipboard E2E

- [ ] **Depends on:** PR-10.
- [ ] **Files:** `internal/ui/clipboard.go`, `internal/ui/actions.go`, `internal/ui/clipboard_test.go`, `scripts/verify-clipboard-isolated.sh`.
- [ ] **Change:** Implement `editor.paste` (`Ctrl+V` / `Cmd+V`) checking `mygo.Clipboard.Formats()` for `transfer.PNG` before text paste, calling `WorkspaceFs.SavePastedImage(ctx, docPath, pngBytes)` asynchronously, inserting `![](<relMarkdownLink>)` at caret via `EditorController`, and refreshing Preview/Split/LivePreview so the new PNG renders immediately. Add `editor.paste_image_b64:<b64>` IPC action for unattended L3 runs. Add `scripts/verify-clipboard-isolated.sh` to verify real `transfer.PNG` clipboard write/read/paste inside an isolated Wayland session (or operator-approved save/restore mode that never discards host clipboard contents). Closes Spike report §9.4 gap #3.
- [ ] **Result you see:** Pressing `Ctrl+V` with a PNG on the clipboard creates `<docDir>/assets/paste-<ts>-<hash>.png`, inserts the relative Markdown link at the cursor, and renders the pasted PNG in the live GPU preview.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` and `CGO_ENABLED=1 go test -race -count=1 ./...` pass, testing PNG priority over text, empty-PNG error reporting, concurrent double-paste unique naming, and fallback to plain-text paste when no PNG format is offered. `./scripts/check-gates.sh` passes.
- [ ] **Live:** Run both (a) unattended `editor.paste_image_b64` flow on isolated Hyprland workspace asserting PNG file creation in `./assets/` and visible teal pixels in settled Split preview screenshot, and (b) `./scripts/verify-clipboard-isolated.sh` exercising real `mygo.Clipboard.Write(transfer.PNG)` followed by `Ctrl+V` paste into `bin/spanmd`. Pass predicate requires valid PNG bytes on disk matching input, inserted `./assets/paste-*.png` link in buffer, and rendered pixels in preview.
- [ ] **Perf:** Measure 5 runs of pasting a 2 MiB PNG payload (disk write + Markdown link insert + preview texture load). Trunk baseline is established here. Fail if median end-to-end latency exceeds `300 ms` or error count exceeds `0`.
- [ ] **Review gate:** Review-gated. Wait for operator review of clipboard paste UX and settled paste screenshot.

---

## Phase G3: Hyprland L3 parity suite and cross-platform real-hardware verification

### PR-12. Hyprland L3 E2E verification suite (`verify-m1/m2/m3-hypruse.sh`)

- [ ] **Depends on:** PR-11.
- [ ] **Files:** `scripts/verify-m1-hypruse.sh`, `scripts/verify-m2-hypruse.sh`, `scripts/verify-m3-hypruse.sh`, `scripts/verify-all-l3.sh`.
- [ ] **Change:** Implement Go + MyGo L3 verification scripts mirroring [`archive/rust-gpui/scripts/verify-m1-hypruse.sh`](../../archive/rust-gpui/scripts/verify-m1-hypruse.sh), [`verify-m2-hypruse.sh`](../../archive/rust-gpui/scripts/verify-m2-hypruse.sh), and [`verify-m3-hypruse.sh`](../../archive/rust-gpui/scripts/verify-m3-hypruse.sh), running real `bin/spanmd` + `bin/spmdctl` + `hypruse` under `HYPRUSE_BACKGROUND=1 HYPRUSE_CONFINE=launched`, and unifying them under `scripts/verify-all-l3.sh`.
- [ ] **Result you see:** One command (`./scripts/verify-all-l3.sh`) proves complete M1, M2, and M3 parity on real Hyprland without stealing desktop focus or leaving orphan windows or sockets.
- [ ] **Unit:** `shellcheck` (if installed) and `bash -n scripts/verify-*.sh` pass, and `./scripts/check-gates.sh` passes.
- [ ] **Live:** Run `./scripts/verify-all-l3.sh` 3 consecutive times on this Omarchy Hyprland host. Pass predicate requires 3/3 clean passes, `xwayland == false` and `class == "spanmd"` on every launch, non-empty lossless PNG screenshots for M1, M2, and M3, and zero leftover `spanmd` entries in `hyprctl clients -j`.
- [ ] **Perf:** Record total L3 suite runtime and per-window steady-state non-GC frame p50/p95 across all 3 runs (`MYGO_FRAME_STATS=all`). Compare against PR-10 trunk baseline. Fail if any steady-state non-GC frame exceeds `8.3 ms` or any run flakes.
- [ ] **Review gate:** Review-gated. Operator compares M1, M2, and M3 lossless screenshots against the Rust Golden Oracle criteria before hardware sign-off.

### PR-13. Linux Hyprland `fcitx5` live IME cursor-rect and multi-monitor DPI verification

- [ ] **Depends on:** PR-12 (branches independently from `master` after PR-12).
- [ ] **Files:** `internal/ui/ime_dpi_test.go`, `internal/ui/editor_controller.go`, `scripts/verify-ime-dpi-hyprland.sh`, `docs/research/g3-linux-ime-dpi-report.md`.
- [ ] **Change:** Add caret-rectangle (`SetTextInput`) coordinate verification tests, fix any caret-rect offset discovered in Source or LivePreview mode, add `scripts/verify-ime-dpi-hyprland.sh` testing live `fcitx5` candidate-box positioning and heterogeneous DPI scaling (`1.0x` vs `1.5x`/`2.0x`), and record real measurements and screenshots in `docs/research/g3-linux-ime-dpi-report.md`. Closes Spike report §9.4 gap #4.
- [ ] **Result you see:** Typing Chinese via real `fcitx5` on Hyprland places the candidate window at the active editor caret in both Source and LivePreview modes, and switching monitor scale preserves crisp rendering and logical bounds.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./internal/ui` and `CGO_ENABLED=1 go test -race -count=1 ./internal/ui` pass, asserting `SetTextInput` rect updates track caret movement across line wraps and scale changes. `./scripts/check-gates.sh` passes.
- [ ] **Live:** Run `./scripts/verify-ime-dpi-hyprland.sh` on real Hyprland with `fcitx5` active and test scale transition. Pass predicate requires candidate popup aligned within `4 px` of caret and non-blurry glyphs with valid `spmdctl bounds` after DPI switch.
- [ ] **Perf:** Measure 20 consecutive preedit composition updates under `MYGO_FRAME_STATS=all`. Compare against PR-12 trunk baseline. Fail if median preedit frame time exceeds `8.3 ms`.
- [ ] **Review gate:** Review-gated. Wait for operator physical inspection of `fcitx5` candidate alignment and HiDPI screenshots.

### PR-14. Windows 11 + WSL2 and macOS (`darwin/arm64`) real-hardware verification

- [ ] **Depends on:** PR-12 (branches independently from `master` after PR-12; requires Windows 11 + WSL2 and Apple Silicon macOS hardware).
- [ ] **Files:** `scripts/verify-win11-wsl2.ps1`, `scripts/verify-macos.sh`, `internal/fs/*_windows.go`, `internal/ui/*_windows.go`, `internal/ui/*_darwin.go` (only if hardware testing reveals OS defects), `docs/research/g3-cross-platform-report.md`.
- [ ] **Change:** Build reproducible real-hardware verification scripts and land any required OS-specific fixes for Windows 11 + WSL2 (`Win32 + D3D + DirectWrite` `Microsoft YaHei UI`/`Cascadia Mono`, non-blocking `wsl.exe -l -q` with a Stopped distro, `\\wsl.localhost\<Distro>\` root-relative `/assets/...` resolution, `PollWatcher` `750 ms` cross-9P hot-reload, `LF` save fidelity on WSL2 ext4) and macOS `darwin/arm64` (`Metal + CoreText` `PingFang SC`/`SF Mono`, `Cmd+*` shortcuts, macOS Chinese IME, `spmdctl` Unix socket). Record logs and screenshots in `docs/research/g3-cross-platform-report.md`. Closes Spike report §9.4 gaps #1 and #2.
- [ ] **Result you see:** Both Windows 11 + WSL2 and Apple Silicon macOS run `spanmd` and `spmdctl` cleanly with platform-native fonts, shortcuts, WSL2 9P reload, and verified screenshots.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` passes on Linux, Windows 11, and macOS `darwin/arm64`, and `./scripts/check-gates.sh` passes on Linux.
- [ ] **Live:** Execute `scripts/verify-win11-wsl2.ps1` on real Windows 11 + WSL2 and `scripts/verify-macos.sh` on real Apple Silicon macOS. Pass predicate requires 100% green assertions on both hosts: WSL2 root-relative image loads from distro root (not `C:\`), external edit inside WSL2 triggers hot-reload via `PollWatcher`, saving preserves `LF` bytes, and macOS renders CJK/math/Mermaid via Metal + CoreText with working `Cmd` shortcuts and IME.
- [ ] **Perf:** Measure 5 runs on each target OS for cold launch to first interactive frame, steady-state non-GC frame time, WSL2 `PollWatcher` reload latency, and final stripped binary sizes. Fail if cold launch exceeds `500 ms`, steady-state non-GC frame exceeds `8.3 ms`, WSL2 reload latency exceeds `1.5 s`, Windows binary exceeds `19.00 MiB`, or macOS binary exceeds `17.00 MiB`.
- [ ] **Review gate:** Review-gated. Operator cross-platform sign-off is required before PR-16 can evaluate Rust Golden Oracle retirement.

---

## Phase G4: Long-document soak stress, GPU eviction tuning, and v1.0 release

### PR-15. 200 KB+ dense math/Mermaid soak benchmark, GPU handle LRU tuning, and Plan B telemetry

- [ ] **Depends on:** PR-12 (branches independently from `master` after PR-12).
- [ ] **Files:** `internal/ui/render_bridge.go`, `internal/render/metrics.go`, `internal/render/soak_test.go`, `scripts/verify-soak-200kb.sh`, `docs/research/g4-soak-report.md`.
- [ ] **Change:** Add a deterministic 200 KB+ dense document generator (headings, GFM tables, 120+ mixed Tier 0/1/2 formulas, 15+ Mermaid diagrams), tune and verify `RenderBridge`'s 256-entry `*ui.SVG` GPU handle cache eviction so GPU and heap memory stay bounded, add local in-memory `TierSourcePill` hit-rate telemetry for `SPEC-MYGO.md` §8 Plan B threshold evaluation (`> 5%` to `8%`), and build `scripts/verify-soak-200kb.sh` (`--quick` 60 s mode and full 5-minute soak mode) sampling `MYGO_FRAME_STATS=all`, `/proc/<pid>/status` `VmRSS`, and GC pauses. Closes Spike report §9.4 gap #5.
- [ ] **Result you see:** Continuous editing, mode cycling, and scrolling across a 200 KB+ formula-heavy and diagram-heavy document stays smooth with plateaued memory and explicit Plan B tier metrics.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` and `CGO_ENABLED=1 go test -race -count=1 ./...` pass, asserting `HandleCache` never exceeds 256 entries, evicted handles rebuild cleanly without `e.pictures` corruption, and Tier 0/1/2/3 counters sum to total renders. `./scripts/check-gates.sh` passes.
- [ ] **Live:** Run `./scripts/verify-soak-200kb.sh` on isolated Hyprland workspace for 5 minutes (plus `--quick` 60 s check) driving real scrolling, editing, and mode transitions against `bin/spanmd`. Pass predicate requires zero crashes, zero deadlocks, bounded `HandleCache <= 256`, and non-corrupted final screenshot.
- [ ] **Perf:** Measure 5-minute soak and 5 runs of 200 KB incremental edit benchmark, comparing against PR-10 and PR-12 trunk baselines and identifying the CPU/GC limiter via `go test -cpuprofile`/`-memprofile` in a separate unmeasured run. Fail if steady-state non-GC frame p95 exceeds `8.3 ms`, warmed GC pause p99 exceeds `15 ms`, `VmRSS` drifts more than `10%` across the final 3 minutes of soak, or 200 KB incremental edit exceeds `1 ms`.
- [ ] **Review gate:** Review-gated. Operator reviews soak report and Tier 2 hit-rate against the `SPEC-MYGO.md` §8 Plan B trigger (`> 5%` to `8%`).

### PR-16. Golden Oracle retirement gate and v1.0 release hygiene

- [ ] **Depends on:** PR-13, PR-14, PR-15.
- [ ] **Files:** `archive/rust-gpui/README.md` (or removal of `archive/rust-gpui/` only with explicit operator sign-off), `AGENTS.md`, `.agents/skills/spanmd/SKILL.md`, `.agents/skills/spanmd/references/verification-architecture.md`, `scripts/check-gates.sh`.
- [ ] **Change:** Audit all 7 invariants (`I1` to `I7`), all 6 MyGo pitfall regressions, all 10 SLA budgets (`SPEC-MYGO.md` §5), and M1 to M4 feature parity across Linux, Windows 11 + WSL2, and macOS. Update `AGENTS.md` and `.agents/skills/spanmd/` from Phase G1 entry status to v1.0 parity. Execute the operator's decision on `archive/rust-gpui/` (keep archived read-only or delete) and update `scripts/check-gates.sh` accordingly.
- [ ] **Result you see:** The repository, docs, and verification gates reflect a complete, verified v1.0 Go + MyGo SpanMD build with zero unresolved Golden Oracle dependencies.
- [ ] **Unit:** `CGO_ENABLED=0 go test -count=1 ./...` and `CGO_ENABLED=1 go test -race -count=1 ./...` pass cleanly from a clean build cache. `./scripts/check-gates.sh` passes.
- [ ] **Live:** Run `./scripts/check-gates.sh`, `./scripts/verify-all-l3.sh`, and `./scripts/verify-soak-200kb.sh --quick` from a clean build directory with zero references to `archive/rust-gpui/`. Pass predicate requires 100% exit 0 and zero orphan processes or sockets.
- [ ] **Perf:** Run final release cross-builds and verify all 10 SLA numbers in `SPEC-MYGO.md` §5 (binary sizes `linux/amd64 <= 18.00 MiB`, `windows/amd64 <= 19.00 MiB`, `darwin/arm64 <= 17.00 MiB`, `Precheck <= 200 ns / 0 allocs`, math latencies, cache hit `<= 1 µs`, 200 KB parse/incremental `<= 5 ms / <= 1 ms`, frame `<= 8.3 ms`, `VmRSS <= 20 MiB`). Fail if any SLA budget is exceeded.
- [ ] **Review gate:** Review-gated. Deleting `archive/rust-gpui/` is irreversible and requires explicit operator approval before merge.

---

## What stays unproven until later PRs

1. **Windows 11 + WSL2 real-hardware behavior** (`Win32 + D3D + DirectWrite`, non-blocking `wsl.exe -l -q`, `\\wsl.localhost\` root-relative image resolution, and 9P `PollWatcher` hot-reload) stays unproven until PR-14 runs on real Windows 11 + WSL2 hardware.
2. **macOS (`darwin/arm64`) real-hardware behavior** (`Metal + CoreText`, `Cmd` shortcuts, and macOS Chinese IME) stays unproven until PR-14 runs on Apple Silicon hardware.
3. **Real Wayland system clipboard PNG paste** stays unproven until PR-11 executes `scripts/verify-clipboard-isolated.sh` in an isolated Wayland session.
4. **Live `fcitx5` candidate-window caret tracking and multi-monitor heterogeneous DPI** stay unproven until PR-13 runs on a physical Hyprland multi-scale setup.
5. **5-minute 200 KB+ dense math/Mermaid soak GC pauses, GPU handle eviction plateau, and real-corpus Tier 2 rate** stay unproven until PR-15 runs on live Hyprland.
6. **Git remote PR hosting** stays unconfigured until the operator adds a git remote (`git remote add origin ...`). Until then, PRs execute as isolated local branches merged into `master` on verification.
