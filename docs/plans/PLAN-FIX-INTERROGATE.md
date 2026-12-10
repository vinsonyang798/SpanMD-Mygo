# SpanMD `$interrogate` 50-Item Fix Plan (`PLAN-FIX-INTERROGATE`)

- **Base Trunk**: `master` @ `e5c3faf`
- **Audit Scope**: All 14 landed PRs (`PR-01`–`PR-13`, `PR-15`; `PR-01` = 0 findings; `PR-14` paused awaiting Windows 11+WSL2 / Apple Silicon macOS hardware; `PR-16` unstarted).
- **Finding Totals**: **50 verified defects** (`3 P1 + 47 P2`), strictly scoped to the 50 `$interrogate` items and their direct regressions (zero unrelated refactoring; `archive/rust-gpui/` remains untouched).
- **Workflow Rule**: One local branch per batch -> write failing reproduction test(s) first (TDD Red) -> implement minimal targeted fix (TDD Green) -> run `./scripts/check-gates.sh` 6/6, 7-package unit + `-race`, relevant benchmarks & L3/soak regressions -> `kb u` write-back -> stop at batch Review Gate (no self-merge).

---

## Batch Execution Schedule & Dependency DAG

| Batch | Local Branch | Depends On | Items | Severities | Focus Module(s) | Review Gate |
| :--- | :--- | :--- | :---: | :---: | :--- | :---: |
| **Batch 1** | `fix/batch-1-p1-data-loss-and-pr15` | `master` (`e5c3faf`) | 7 | `3 P1, 4 P2` | `PR-05.2`, `PR-08.2`, `PR-10.1` (P1 data/line-ending loss) + `PR-15.1`..`PR-15.4` (LivePreview refresh/wheel/Read jump/Plan B telemetry) | [x] (`6160193`, 7/50) |
| **Batch 2** | `fix/batch-2-fs-gitignore-wsl-poll` | Batch 1 merged | 5 | `5 P2` | `internal/fs`: `PR-02.1`..`PR-02.5` (`.gitignore` negation/ancestors, WSL2 UNC `ResolveAsset`, `PollWatcher`, file mode preservation) | [x] (`c7b77b3`, 12/50) |
| **Batch 3** | `fix/batch-3-render-math-cache-mermaid` | Batch 1 merged | 12 | `12 P2` | `internal/render`: `PR-03.1`..`PR-03.8` (sentinels, `\ref`, `%` comments, macro pass ordering, color pool/models/`NaN`, `\bm`/`aligned` tags) + `PR-04.1`..`PR-04.4` (slice clone, `MeasureEpoch`, `Close()` race, Mermaid validation) | [x] (`0bbf488`, 24/50) |
| **Batch 4** | `fix/batch-4-doc-session-livepreview` | Batch 1 merged | 4 | `4 P2` | `internal/doc`: `PR-05.1` (AST sync on direct `Buffer`/`State` edits), `PR-06.1`..`PR-06.3` (table AST snapshot, EOF blocks without `\n`, nested list/task overlapping replacements) | [x] (`73893b9`, 28/50) |
| **Batch 5** | `fix/batch-5-ui-actions-search-focus-nav` | Batch 1 & 2 merged | 8 | `8 P2` | `internal/ui` M1/M2: `PR-08.1` (`file.open_dialog`/`Ctrl+O`/`editor.cut` — verify MyGo native dialog API first), `PR-08.3`, `PR-08.4`, `PR-09.1`..`PR-09.5` | [x] (`c5d133d`, 36/50) |
| **Batch 6** | `fix/batch-6-ui-split-virtualization-paste-bounds` | Batch 1 & 5 merged | 10 | `10 P2` | `internal/ui` M3/PR-11/PR-12: `PR-10.2`..`PR-10.6`, `PR-11.1`..`PR-11.4`, `PR-12.1` | [x] (`267620c`, 46/50) |
| **Batch 7** | `fix/batch-7-automation-ime-verification` | Batch 1–6 merged | 4 | `4 P2` | `internal/automation` + PR-13 verification: `PR-07.1`, `PR-07.2` (pure-Go Named Pipe `CGO_ENABLED=0` gate `I7`), `PR-13.1`, `PR-13.2` | [x] (`dfbaebd`, 50/50) |

```mermaid
flowchart TD
    M["master @ e5c3faf"] --> B1["Batch 1: 3 P1 + PR-15 (7 items)"]
    B1 --> B2["Batch 2: internal/fs (5 items)"]
    B1 --> B3["Batch 3: internal/render (12 items)"]
    B1 --> B4["Batch 4: internal/doc (4 items)"]
    B1 --> B5["Batch 5: UI Actions/Nav/Focus (8 items)"]
    B2 --> B5
    B1 --> B6["Batch 6: UI Split/Paste/Bounds (10 items)"]
    B5 --> B6
    B2 --> B7
    B3 --> B7
    B4 --> B7
    B6 --> B7["Batch 7: Automation + IME L3 Gates (4 items)"]
```

---

## Batch 1 — Critical Data-Loss (`P1`) + PR-15 LivePreview / Read Scroll / Plan B Telemetry (`7 items`)

Branch: `fix/batch-1-p1-data-loss-and-pr15` (from `master` @ `e5c3faf`)

### 1.1 `PR-05.2` `[P1]` — `ApplyExternalReload` drops disk line-ending transitions (`LF` ↔ `CRLF` / `MIXED`)
- **Location**: [`internal/doc/session.go:228-271`](../../internal/doc/session.go#L228-L271), [`internal/ui/workspace_model.go:2405-2412`](../../internal/ui/workspace_model.go#L2405-L2412)
- **Reproduction**: `TestApplyExternalReloadPreservesDiskLineEndingTransitions` in `internal/doc/session_test.go` (reloading `"a\nb\nc\n"` -> `"a\r\nB\r\nc\r\n"` outputs `"a\nB\nc\n"`; ending-only `MIXED` with Undo history is skipped).
- **Root Cause**: `mygo`'s `Buffer.EditRemote` uses `lineEnds.made()`, which ignores `own` when lines already exist or match after LF normalization; and fallback `uniformDiskEnding` skipped `Reset` when `CanUndo() || CanRedo()` or when `len(edits) > 0` produced mismatched endings.
- **Fix Plan**: Track `endingRev uint64` on `DocumentSession` (`EndingRev()`). After `EditRemote` (whether `len(edits) > 0` or `0`), check `if s.SerializedString() != rawDiskContent`: convert uniform disk endings via `s.Buffer.SetLineEnding(...)` (preserving undo history), or fall back to `s.Buffer.Reset(rawDiskContent)` for incompatible `MIXED` disk layouts, incrementing `s.endingRev`. Include `sess.EndingRev()` in `WorkspaceModel.collectSignalsAndSnapshotLocked` content cache check.
- **Acceptance**: All 5 line-ending transitions (`LF->CRLF` with edit, `CRLF->LF` with edit, `LF->MIXED`, ending-only `->MIXED` with undo, `MIXED->MIXED` ending flip) preserve exact disk bytes, accurate `LineEnding`, `Dirty == false` when `markSaved=true`, and existing `TestExternalReloadPreservesUndoAndEndings` / `TestLarge200KBCRLFAndMixedEndingsRoundTrip` remain green.
- **Status**: [x] Fixed (`TestApplyExternalReloadPreservesDiskLineEndingTransitions` red->green; `internal/doc/session.go` `EndingRev()` + post-`EditRemote` reconciliation).

### 1.2 `PR-08.2` `[P1]` — Manual reload overwrites edits typed while disk read is in flight
- **Location**: [`internal/ui/workspace_model.go:601-671`](../../internal/ui/workspace_model.go#L601-L671), [`cmd/spanmd/main.go:200-210,286-296`](../../cmd/spanmd/main.go#L200-L210)
- **Reproduction**: `TestBatch1_PR08_2_ManualReloadDoesNotOverwriteConcurrentEdit` in `internal/ui/interrogate_batch1_test.go` (`PrepareReload` -> concurrent `InsertText("UNSAVED ")` -> `ApplyReload` overwrites buffer to `"original\n"` with `dirty=false`).
- **Root Cause**: `LoadedDocument` does not record expected session pointer or buffer version from `PrepareReload`, and `ApplyReload` calls `ApplyExternalReload(..., true)` without rechecking `Dirty`, `Buffer.Modified()`, or `Buffer.Version()` under `m.mu`.
- **Fix Plan**: Capture `ExpectedSession`, `ExpectedVersion`, and `HasExpectedVersion` in `PrepareReload`. Add `ApplyReloadChecked(LoadedDocument) error` (invoked by `ApplyReload`, `ReloadCurrent`, and `cmd/spanmd/main.go` UI/IPC handlers) that aborts without mutating buffer if session changed, is currently dirty/modified, or `Buffer.Version() != ExpectedVersion`, recording `"cannot reload while document has unsaved changes"`.
- **Acceptance**: Concurrent edit during reload abort keeps `"UNSAVED "` intact, preserves `Dirty == true`, sets error message, and IPC returns an error rather than `{"reloaded": true}`.
- **Status**: [x] Fixed (`TestBatch1_PR08_2_ManualReloadDoesNotOverwriteConcurrentEdit` red->green; `ApplyReloadChecked` wired into UI & IPC reload).

### 1.3 `PR-10.1` `[P1]` — Async save clears `Dirty` unconditionally even after concurrent post-snapshot edits
- **Location**: [`internal/ui/workspace_model.go:1783-1827`](../../internal/ui/workspace_model.go#L1783-L1827)
- **Reproduction**: `TestBatch1_PR10_1_AsyncSaveKeepsDirtyOnConcurrentEdit` in `internal/ui/interrogate_batch1_test.go` (`PrepareSave` -> concurrent `"second "` edit -> `CompleteSave` marks `dirty=false` while disk has `"first original\n"` and buffer has `"first second original\n"`).
- **Root Cause**: `CompleteSave` unconditionally calls `sess.MarkSaved()` without verifying that buffer session/version/ending match the snapshot taken in `PrepareSave`.
- **Fix Plan**: Queue per-path `inFlightSave{sess, version, ending, content}` entries inside `PrepareSave()` and pop oldest in `CompleteSave()`. Only call `sess.MarkSaved()` if session matches and buffer version + ending still match (or `SerializedString() == snap.content`); otherwise keep `sess.Dirty = true`.
- **Acceptance**: Concurrent post-snapshot edits keep `Dirty == true` and block clean `PrepareReload` until a subsequent save captures and writes the latest content (`Dirty == false` only once matching disk).
- **Status**: [x] Fixed (`TestBatch1_PR10_1_AsyncSaveKeepsDirtyOnConcurrentEdit` red->green; per-path `inFlightSaves` queue).

### 1.4 `PR-15.1` `[P2]` — `sameEditorBlocks` skips `SetBlocks`/`SetReplacements` when buffer content changes at identical geometry
- **Location**: [`internal/ui/live_preview_pane.go:37-51,166-173`](../../internal/ui/live_preview_pane.go#L37-L51)
- **Reproduction**: `TestBatch1_PR15_1_LivePreviewRefreshesBlocksOnReloadPasteAndASTShift` in `internal/ui/interrogate_batch1_test.go` (math hot-reload `H_2 -> O_2`, table hot-reload `OLDCELL -> NEWCELL`, paste PNG over selected image leaving blue instead of orange pixels, AST block shift dropping table).
- **Root Cause**: `sameEditorBlocks` / `sameEditorReplacements` inspect geometric fields/labels while ignoring opaque `Content` closures, and lines 166–173 omit `v.ver != prev.ver` from the skip condition.
- **Fix Plan**: Gate skip optimization strictly on unchanged buffer version as well (`v.ver != prev.ver` triggers `SetReplacements`/`SetBlocks`), while still skipping redundant sets on pure caret/selection moves (`v.ver == prev.ver && v.assetRev == prev.assetRev`).
- **Acceptance**: All 4 subcases (math reload, table reload, paste-over-image pixels, AST index shift) update LivePreview immediately without impacting caret-move frame budget.
- **Status**: [x] Fixed (`TestBatch1_PR15_1_LivePreviewRefreshesBlocksOnReloadPasteAndASTShift` red->green; `v.ver != prev.ver` gate).

### 1.5 `PR-15.2` `[P2]` — LivePreview viewport window freezes on wheel scroll and miscomputes `ScrollY/lineH`
- **Location**: [`internal/ui/live_preview_pane.go:72-92,133-151,284-292`](../../internal/ui/live_preview_pane.go#L72-L92)
- **Reproduction**: `TestBatch1_PR15_2_LivePreviewWindowTracksWheelScrollTallViewportAndForceRepaint` in `internal/ui/interrogate_batch1_test.go` (`960x1440` tall viewport misses line 44 decoration; wheel scroll freezes `blocksInView=0`; `SetScrollY` + `force_repaint` yields disjoint window).
- **Root Cause**: `ui.WatchFunc` reads non-reactive `st.ScrollY()` (wheel/scrollbar scroll changes neither `st.Version()`, `st.Selections()`, nor signals) and approximates visible lines via `ScrollY/lineH` despite variable-height blocks above.
- **Fix Plan**: Chain `.DrawOver(...)` onto `editor.View(st)` to observe real laid-out `st.VisibleLines()`, and when `[first, last]` approaches/leaves the active quantized projection window, post via `ctx.Post` to a component-scoped `viewportSig` signal (deduped against `lastPostedWin` so zero extra posts fire while within margin) driving `livePreviewProjectionWindow` from `[first, last]` instead of `ScrollY/lineH`.
- **Acceptance**: Tall viewports, wheel scrolls, `SetScrollY`, and `force_repaint` always project all blocks covering `[first, last]` without spin loops or frame regressions (`<= 8.3 ms/op`).
- **Status**: [x] Fixed (`TestBatch1_PR15_2_LivePreviewWindowTracksWheelScrollTallViewportAndForceRepaint` red->green; reactive `DrawOver` + `viewportSig`).

### 1.6 `PR-15.3` `[P2]` — Virtualized `ReadPane` `ui.List.ScrollTo` is dead code, breaking large-doc Read `OutlineJump`
- **Location**: [`internal/ui/read_pane.go:95-99`](../../internal/ui/read_pane.go#L95-L99), [`internal/ui/workspace_model.go:1139-1164,2316-2319`](../../internal/ui/workspace_model.go#L1139-L1164)
- **Reproduction**: `TestBatch1_PR15_3_ReadModeLargeDocOutlineJumpScrollsList` in `internal/ui/interrogate_batch1_test.go` (`OutlineJump(52)`/`OutlineJump(60)` leaves `PreviewSyncBlockSig=-1`, `ReadScroll.Y=0.0->0.0`, `hasCh18=false`).
- **Root Cause**: `ReadPane` watches `m.PreviewSyncBlockSig`, which `syncBlocksFromCursorLocked` explicitly forces to `nil` (`-1`) whenever `sess.Mode == doc.ModeRead`, and `OutlineJump` calls `mv.ScrollToAnchor` when `mv` is `nil` in virtualized `ui.List` mode.
- **Fix Plan**: Add `ReadScrollTarget{Seq uint64, Block int}` signal (`ReadScrollTargetSig`) triggered by `OutlineJump` when `sess.Mode == doc.ModeRead && mv == nil` (keeping `PreviewSyncBlock` `nil` in Read snapshots), and bind `ReadPane` virtualized `listEl.ScrollTo(target.Block, style.Center)` to `ReadScrollTargetSig`. Reset on document open/switch.
- **Acceptance**: Large-doc (`>64` blocks) Read `OutlineJump` scrolls `ReadScroll.Y > 0` to the target heading (including repeated jumps to same heading after scrolling back), while `AppStateSnapshot.PreviewSyncBlock` remains `nil`.
- **Status**: [x] Fixed (`TestBatch1_PR15_3_ReadModeLargeDocOutlineJumpScrollsList` red->green; `ReadScrollTargetSig` monotonic signal).

### 1.7 `PR-15.4` `[P2]` — Plan B telemetry contradicts `0.05` boundary and inverts warm-cache / uncached ratios
- **Location**: [`internal/render/metrics.go:22-31,74-84,165-191`](../../internal/render/metrics.go#L22-L31)
- **Reproduction**: `TestPlanBMetricsWarmCacheResetAndBoundary` in `internal/render/soak_test.go` (`ClassifyPlanBStatus(0.05)="watch_band"` vs `PlanBTriggered(0.05)=false`; warm cache 49 Tier0 + 1 Tier2 reports `"triggered"` at `2%`; 10 Tier2 + 1 Tier0 reports `"below_threshold"` at `90.9%`; 100 Tier2 + 1 Tier3 error reports `"below_threshold"` at `100%`).
- **Root Cause**: `ClassifyPlanBStatus` used `>=` on the lower `0.05` boundary instead of strict `>` per `SPEC-MYGO.md §8` (`> 5%–8%`), and `effectiveValidRate()` / `snapshot()` switched abruptly to `uncached` rates whenever `TotalUncachedMathRenders > 0` regardless of warm cache calls.
- **Fix Plan**: Use strict `rate > PlanBTierSourcePillThresholdLow` in `ClassifyPlanBStatus`, and derive `effectiveValidRate()` from call-weighted valid formula ratio (`validCalls = c0 + c1 + c2`, falling back to `validUncached` only when `validCalls == 0`). Re-measure PR-15 Tier2 hit/trigger metrics after fixing.
- **Acceptance**: `0.05` boundary agrees across `ClassifyPlanBStatus` and `PlanBTriggered`, warm-cache & reset cases classify accurately, and soak script outputs consistent `plan_b_status`.
- **Status**: [x] Fixed (`TestPlanBMetricsWarmCacheResetAndBoundary` red->green; post-fix soak re-measured in `docs/research/g4-soak-report.md`).

### Batch 1 Gate Checklist
- [x] Batch 1 plan finalized in `docs/plans/PLAN-FIX-INTERROGATE.md`
- [x] All 7 Batch 1 items fail before fix and pass after fix (`CGO_ENABLED=0` + `CGO_ENABLED=1 -race`)
- [x] `./scripts/check-gates.sh` 6/6 exit 0 (binaries within `18/19/17 MiB`, `spmdctl` within budget, zero JS/Wasm deps)
- [x] 5-round hot-path benchmarks green (`BenchmarkDocIncrementalEdit200KB` `0.6111 ms <= 1.0 ms`, `BenchmarkDense200KB_UIFrameProfile` `7.1961 ms <= 8.3 ms`)
- [x] `./scripts/verify-all-l3.sh` (`31,168 ms`) & `./scripts/verify-soak-200kb.sh --quick` pass silently in ws 99; post-fix Tier2/Plan B metrics recorded in `docs/research/g4-soak-report.md`
- [x] `kb u` write-back (`SKILL.md` v1.0.15 + `mygo-pitfalls.md`)
- [x] **Batch 1 Review Gate** (approved & merged onto `master` @ `6160193`; **7 / 50** interrogate items closed)

---

## Batch 2 — `internal/fs` `.gitignore`, WSL2 UNC & PollWatcher (`5 items`, all `P2`)

Branch: `fix/batch-2-fs-gitignore-wsl-poll` (after Batch 1 merged into `master`)

### 2.1 `PR-02.1` `[P2]` — `.gitignore` `foo/**` prunes parent directory before `!foo/keep.md` negation
- **Location**: [`internal/fs/gitignore.go:122-146`](../../internal/fs/gitignore.go#L122-L146), [`internal/fs/local.go:307-350`](../../internal/fs/local.go#L307-L350)
- **Reproduction**: `TestListDirGitignoreTrailingDoubleStarNegation` (`foo/**` + `!foo/keep.md` omits `foo/keep.md` while `git check-ignore` includes it).
- **Root Cause**: `matchSegments` allows `foo/**` to match `foo` itself (dir), pruning traversal so child negation `!foo/keep.md` is never reached.
- **Fix Plan**: Match `foo/**` only against descendants inside `foo/` (minimum depth >= 1 under `foo`), and avoid pruning ignored directories when active negation rules target paths beneath them.
- **Acceptance**: `ListDir` matches `git check-ignore` / `git ls-files` for `foo/**` + `!foo/keep.md`.
- **Status**: [x] Fixed (`TestBatch2_PR02_1_GitignoreTrailingDoubleStarNegation` red->green; `matchSegments` requires `len(tgt) > 0` for trailing `/**` so `foo/**` matches descendants inside `foo/` without pruning parent before `!foo/keep.md`).

### 2.2 `PR-02.2` `[P2]` — Subdirectory `ListDir` ignores ancestor repository `.gitignore`
- **Location**: [`internal/fs/local.go:272-274`](../../internal/fs/local.go#L272-L274)
- **Reproduction**: Opening `repo/docs/` returns `ignored_sub`, `ignored_sub/hidden.md`, `private.secret.md` ignored by `repo/.gitignore`.
- **Root Cause**: `ListDir` seeds `gitignoreMatcher` strictly from `normRoot` without loading ancestor `.gitignore` files up to `FindRepoRoot(normRoot)`.
- **Fix Plan**: Preload ancestor `.gitignore` chain from repo root down to `normRoot` into the initial `gitignoreMatcher`.
- **Acceptance**: Subdirectory `ListDir` respects ancestor `.gitignore` identically to walking from repo root.
- **Status**: [x] Fixed (`TestBatch2_PR02_2_ListDirSubdirRespectsAncestorGitignore` red->green; `newGitignoreMatcherForRoot` walks `FindRepoRoot(normRoot)` down to `normRoot` chaining ancestor `.gitignore` rules with `rootPrefix`).

### 2.3 `PR-02.3` `[P2]` — `LocalFs.ResolveAsset` corrupts WSL2 UNC relative, percent-encoded, cross-distro & `file://` links
- **Location**: [`internal/fs/local.go:362-450`](../../internal/fs/local.go#L362-L450)
- **Reproduction**: `ResolveAsset` on `\\wsl.localhost\Ubuntu\home\yang\docs\note.md` with `./images/arch.png`, `fig.png`, `/assets/my%20image.png`, `\\wsl.localhost\Arch\assets\fig.png`, `file:////wsl.localhost/Ubuntu/assets/fig.png`.
- **Root Cause**: `normalizeWslUncPath` strips distro/path segments or rewrites foreign distros, raw vs percent-decoded candidate handling diverges, and `file://` UNC isn't recognized as `IsWslUncPath`.
- **Fix Plan**: Normalize UNC share root (`\\host\share`), preserve foreign distro shares, run `PercentDecode` before WSL UNC normalization, and collapse `file:////wsl.localhost/...` / `file://\\wsl.localhost\...` directly into canonical UNC paths.
- **Acceptance**: All 5 WSL2 UNC resolution cases normalize cleanly in `internal/fs/fs_test.go`.
- **Status**: [x] Fixed (`TestBatch2_PR02_3_ResolveAssetWslUncPaths` red->green; `ParseWslUncRoot` accepts `\\` and `//`, `StripFileScheme` handles `file://wsl.localhost/...` / `file://wsl$/...`, `wslUncDir` + `ResolveAsset` preserve foreign distros and fall through to percent-decoded paths unless raw `%XX` exists on disk).

### 2.4 `PR-02.4` `[P2]` — `WatchByPoll` skips depth > 1 and dotfiles (including `.gitignore`)
- **Location**: [`internal/fs/poll_watcher.go:42-70`](../../internal/fs/poll_watcher.go#L42-L70)
- **Reproduction**: Creating/modifying `.gitignore` or nested `sub/note.md` under watched root emits `events_received=0`.
- **Root Cause**: `captureDirStats` only reads top level (`os.ReadDir(root)`) and skips all `isHiddenName(name)` dotfiles.
- **Fix Plan**: Traverse bounded subdirectories respecting depth/maxEntries and explicitly allow `.gitignore` (while still pruning heavy VCS dirs like `.git`, `node_modules`).
- **Acceptance**: Nested markdown/asset changes and `.gitignore` updates emit `WatchEvent`s reliably within poll interval.
- **Status**: [x] Fixed (`TestBatch2_PR02_4_WatchByPollTracksNestedSubdirsAndGitignore` red->green; `captureDirStats` delegates to recursive `walkPollDir` bounded by `DefaultMaxDepth` (`6`) and `maxEntries`, tracking `.gitignore` while skipping symlinks, hidden dirs, and hard-pruned dirs).

### 2.5 `PR-02.5` `[P2]` — `atomicWriteBytes` strips existing file permissions under process `umask`
- **Location**: [`internal/fs/local.go:223-248`](../../internal/fs/local.go#L223-L248)
- **Reproduction**: Overwriting an `0664` file under `umask 0022` turns it into `0644`.
- **Root Cause**: `os.CreateTemp` creates `0600`, `Chmod(..., 0666 &^ umask)` ignores the target file's existing `os.ModePerm`.
- **Fix Plan**: When target already exists, `os.Stat` its mode before replacing and `os.Chmod(tmpPath, info.Mode().Perm())` (bypassing umask reduction via explicit chmod) before atomic rename.
- **Acceptance**: Re-saving existing files preserves `info.Mode().Perm()` verbatim (new files retain `0666 &^ umask`).
- **Status**: [x] Fixed (`TestBatch2_PR02_5_AtomicWritePreservesExistingFileMode` red->green; `atomicWriteBytes` records existing file mode and calls `os.Chmod(tmpPath, mode)` before `os.Rename`).

### Batch 2 Gate Checklist
- [x] Branch created from `master` (`8fbc545`): `fix/batch-2-fs-gitignore-wsl-poll`
- [x] Strict TDD Red -> Green (`TestBatch2_PR02_1_GitignoreTrailingDoubleStarNegation`..`TestBatch2_PR02_5_AtomicWritePreservesExistingFileMode` in `internal/fs/fs_test.go`)
- [x] `CGO_ENABLED=0 go test -v -count=1 ./internal/fs` (`20 PASS, 1 SKIP` — `TestLiveFsExternalHarness` skipped without `SPANMD_FS_LIVE_DIR`) & `CGO_ENABLED=1 go test -race -count=1 ./internal/fs` PASS
- [x] `./scripts/verify-fs-live.sh` (`TestLiveFsExternalHarness` PASS, `0.55s`) & `BenchmarkListDir` 5 rounds (`1.137–1.965 ms/op`, `8699 allocs/op`)
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, 7/7 pure-Go & `-race`, 3-platform + `spmdctl` binary sizes within SLA, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.16`, `references/cross-platform-wsl.md`)
- [x] **Batch 2 Review Gate** (approved & merged to `master` as `c7b77b3`; progress `12/50`)

---

## Batch 3 — `internal/render` Math Pipeline, Caching & Mermaid Validation (`12 items`, all `P2`)

Branch: `fix/batch-3-render-math-cache-mermaid` (after Batch 1 merged into `master`)

### 3.1 `PR-03.1` `[P2]` — Text (`ZZSPMD%dZZ`) and color (`#fa0001`.. / `Purple`) slot sentinels collide with user input
- **Location**: [`internal/render/degrade.go:204-243,604,842-909`](../../internal/render/degrade.go#L204-L243)
- **Reproduction**: `\text{ZZSPMD0ZZ}+中文`, `\textcolor{#fa0001}{\overline{x}}+中文`, `\textcolor{#fa0001}{\frac{a}{b}}+\text{中文}` mutate original user elements.
- **Fix Plan**: Generate collision-free markers guaranteed absent from `s.rawSrc` (skipping any colliding `ZZSPMD...` or `#faXXXX` IDs against source scan), and guard `replaceSVGSentinels` to match only injected sentinel rule heights/attrs or reserved uncolliding hex slots.
- **Acceptance**: Literal `ZZSPMD0ZZ` and `#fa0001` user formulas render untouched alongside CJK slots.
- **Status**: [x] Fixed (`TestBatch3_PR03_1_SentinelCollisionsWithUserInput` red->green; `chooseSafeSlotPrefix` skips user `ZZSPMD*`, `nextFreeSlotHex` skips `usedUserHex` & `rawSrcLower` hex substrings, `rewriteMathMLForSlots` uses exact `markerToSlot` lookup, and `replaceSVGSentinels` validates width/height and consumes matched `#faXXXX` IDs once).

### 3.2 `PR-03.2` `[P2]` — `\ref` / `\eqref` emit raw underscores into math mode (`double-subscript` `TierErrorCard`)
- **Location**: [`internal/render/degrade.go:417-430`](../../internal/render/degrade.go#L417-L430)
- **Reproduction**: `\ref{fig_1_2}` and `\eqref{eq:a_b_c}` degrade to `TierErrorCard` (`double-subscript`).
- **Fix Plan**: Wrap emitted label text in `\text{...}` (or escape underscores `\_`) so MathML treats reference labels as literal text rather than nested math subscripts.
- **Acceptance**: `\ref{fig_1_2}` and `\eqref{eq:a_b_c}` render at `TierDegradeRender` without error.
- **Status**: [x] Fixed (`TestBatch3_PR03_2_RefAndEqrefUnderscores` red->green; `escapeTeXText` escapes `{ } $ % & # _` and wraps emitted `\ref`/`\eqref` labels inside `\text{...}`).

### 3.3 `PR-03.3` `[P2]` — `Precheck` and `rewriteSegment` fail to skip TeX `%` comments
- **Location**: [`internal/render/precheck.go:7-75`](../../internal/render/precheck.go#L7-L75), [`internal/render/degrade.go:391-402`](../../internal/render/degrade.go#L391-L402)
- **Reproduction**: `"E = mc^2 % \\ce{H2O}\n"` routes to `TierSourcePill`; `"x^2 + y^2 = 1 % \\tag{99}\n"` leaks spurious `RowTags`.
- **Fix Plan**: Skip unescaped `%` through `\n` during `Precheck` (maintaining zero heap allocs!) and strip/ignore TeX `%` comments during Pass 1/Pass 2 rewrites.
- **Acceptance**: Commented macros don't alter `Precheck.Tier` or `RowTags`; `TestPrecheckZeroAllocsOnASCII` still passes with 0 allocs.
- **Status**: [x] Fixed (`TestBatch3_PR03_3_PrecheckAndRewriteSkipTeXComments` & `TestPrecheckZeroAllocsOnASCII` red->green; `Precheck`/`skipSpaces` plus `rewriteSegment`/`extractNonASCIISlots`/`readBracedArg`/`readEnvironment`/`walkTextWrapper` skip unescaped `%...\n` while preserving `\%` and `\\` with `0 allocs`).

### 3.4 `PR-03.4` `[P2]` — Pass 1 rewrites inside `\text{...}` before Pass 2 extracts CJK slots
- **Location**: [`internal/render/degrade.go:254-268,432-445,615-625`](../../internal/render/degrade.go#L254-L268)
- **Reproduction**: `\text{... \textcolor{#00ff00}{快} 50\% 中文}` leaks raw `\textcolor{Purple}{快}` and `\%` into SVG `<text>`.
- **Fix Plan**: Protect or recursively split/unescape styled spans inside `\text{...}` when emitting CJK slots so color wrappers apply outside slot `<text>` and `\%` unescapes to `%`.
- **Acceptance**: Styled CJK text renders with clean UTF-8 text and explicit color `<text fill="#...">` without raw TeX macros.
- **Status**: [x] Fixed (`TestBatch3_PR03_4_TextWrapperNestedColorAndEscapes` red->green; `emitTextWrapperSlots` + `walkTextWrapper` split nested `\textcolor`/`{\color}`/`\textbf`/`\textit`/`\texttt` outside slot boundaries, wrap multi-atom replacements in `{...}`, and unescape TeX symbols cleanly).

### 3.5 `PR-03.5` `[P2]` — `allocColorSentinel` does not deduplicate identical hex colors (>10 repeats drops color)
- **Location**: [`internal/render/degrade.go:204-215`](../../internal/render/degrade.go#L204-L215)
- **Reproduction**: Repeating `\textcolor{#ff6b6b}` 11+ times triggers `颜色槽位耗尽，已保留内容`.
- **Fix Plan**: Cache `targetHex -> sentinelName` lookup inside `rewriteState` so identical hex colors reuse the same sentinel slot.
- **Acceptance**: Unlimited reuse of `<= 10` distinct hex colors in one formula keeps full coloring.
- **Status**: [x] Fixed (`TestBatch3_PR03_5_ColorSentinelDeduplication` red->green; `rewriteState.colorToSentinel` reuses existing sentinel names by normalized lowercase hex across `#hex`/`[HTML]`/`[RGB]`).

### 3.6 `PR-03.6` `[P2]` — `\fcolorbox[RGB]` / `\fcolorbox[HTML]` fails optional `[model]` parsing
- **Location**: [`internal/render/degrade.go:488-492`](../../internal/render/degrade.go#L488-L492)
- **Reproduction**: `\fcolorbox[RGB]{255,0,0}{0,255,0}{x}` returns `TierSourcePill` (`unknown-command`).
- **Fix Plan**: Parse optional `[model]` argument cleanly in the `\fcolorbox` branch (matching `\textcolor` / `\colorbox` `readColorArgs` behavior) and downgrade safely to colored `\boxed`.
- **Acceptance**: `\fcolorbox[RGB]` and `\fcolorbox[HTML]` render cleanly at `TierDegradeRender`.
- **Status**: [x] Fixed (`TestBatch3_PR03_6_FColorBoxOptionalModel` red->green; `\fcolorbox` parses two color specs via `readColorArgs` before downgrading content into `\boxed{...}`).

### 3.7 `PR-03.7` `[P2]` — `\textcolor[rgb]{NaN,0,0}{x}` overflows float->int conversion to `#-80000000...`
- **Location**: [`internal/render/color.go:81-94`](../../internal/render/color.go#L81-L94)
- **Reproduction**: Returns `unsupported-attribute: mathcolor="#-80000000000000000000"`.
- **Fix Plan**: Reject `math.IsNaN(f) || math.IsInf(f, 0)` alongside `< 0 || > 1` in `parseColorSpecToHex`.
- **Acceptance**: Invalid `[rgb]` floats return `"", false` so degrade handles invalid color cleanly without malformed SVG attributes.
- **Status**: [x] Fixed (`TestBatch3_PR03_7_RGBColorRejectsNaNAndInf` red->green; `parseColorSpecToHex` rejects `NaN` and `±Inf`).

### 3.8 `PR-03.8` `[P2]` — `\bm`/`\boldsymbol` CJK misses bold styling and `aligned` post-`\tag` pads blank tag
- **Location**: [`internal/render/degrade.go:259-266,615-646,892`](../../internal/render/degrade.go#L259-L266)
- **Reproduction**: `\bm{中文}` lacks `font-weight="700"`; `aligned` + post-`\tag{1}` emits `rowTags=["(1)" ""]`.
- **Fix Plan**: Add `"bm"`, `"boldsymbol"` to `isTextWrapperCmd`; clamp row-tag row count vs trailing empty post-env tag assignment.
- **Acceptance**: `\bm{中文}`/`\boldsymbol{中文}` emits `font-weight="700"` and `aligned` + `\tag{1}` produces `rowTags=["(1)"]`.
- **Status**: [x] Fixed (`TestBatch3_PR03_8_BmBoldCJKAndAlignedPostTag` red->green; added `"bm"`/`"boldsymbol"` to `isTextWrapperCmd` and restored `s.rowCount` after untagged sub-environments `aligned`/`gathered`/`split`).

### 3.9 `PR-04.1` `[P2]` — Cache hits return shallow copies aliasing `SVG`, `RowTags`, `DegradeNotes`
- **Location**: [`internal/render/engine.go:114-121,152-157`](../../internal/render/engine.go#L114-L121)
- **Reproduction**: Caller mutating returned `art.SVG[0] = '!'` mutates cached artifact (`cached SVG begins "!svg"`) and triggers `go test -race` exit 66.
- **Fix Plan**: Return `cloneMathArtifact(&cached)` / `cloneDiagramArtifact(&cached)` on cache hit (not shallow `cp := cached`).
- **Acceptance**: Returned artifact mutations never affect cached entries; `CGO_ENABLED=1 go test -race` passes under concurrent read+mutate stress.
- **Status**: [x] Fixed (`TestBatch3_PR04_1_CacheHitDeepClonesSlices` red->green; both `RenderMath` and `RenderMermaid` cache-hit paths use `cloneMathArtifact` / `cloneDiagramArtifact`).

### 3.10 `PR-04.2` `[P2]` — `MeasureText: nil` + non-zero `MeasureEpoch` poisons UI measurement cache
- **Location**: [`internal/render/engine.go:106-114`](../../internal/render/engine.go#L106-L114)
- **Reproduction**: Calling with `MeasureText: nil, MeasureEpoch: 1` writes EAW fallback width into cache key `epoch=1`, causing subsequent real `MeasureText` to hit stale width (`WidthEm=2.667 measureTextCalled=false`).
- **Fix Plan**: Include `hasMeasurer bool` (`req.MeasureText != nil`) in `mathCacheKey`, or restrict `measureEpoch > 0` cache hits/writes when `MeasureText == nil`.
- **Acceptance**: EAW fallback entries never collide with or poison host-measured cache keys.
- **Status**: [x] Fixed (`TestBatch3_PR04_2_NilMeasureTextDoesNotPoisonEpochCache` red->green; added `hasMeasurer` to `mathCacheKey` and normalized offline `effectiveEpoch` to `0`).

### 3.11 `PR-04.3` `[P2]` — `Close()` races with in-flight `RenderMath` / `RenderMermaid` cache writes
- **Location**: [`internal/render/engine.go:101-168,202-208`](../../internal/render/engine.go#L101-L168)
- **Reproduction**: Concurrent `Close()` while renders run leaves post-close entries in cache (`MathEntries: 1`).
- **Fix Plan**: Guard cache writes/clears against closed state (`s.mu` or RWMutex / closed flag recheck before `Put` + clear under lock after closing).
- **Acceptance**: Concurrent `Close()` + render stress leaves zero post-close cache entries and passes `-race` cleanly.
- **Status**: [x] Fixed (`TestBatch3_PR04_3_CloseRacesWithInFlightRenders` red->green; added `closeMu sync.RWMutex` synchronizing cache `Put` with `Close()`/`ClearCache()`).

### 3.12 `PR-04.4` `[P2]` — `MermaidRenderer.RenderUncached` returns `IsFallback: false` on `NaN`/`Inf` pies and `U+0000` SVGs
- **Location**: [`internal/render/mermaid.go:31-69`](../../internal/render/mermaid.go#L31-L69)
- **Reproduction**: `pie` with `NaN`/`Inf` emits broken geometry with `IsFallback: false`; `U+0000` in diagram emits invalid XML crashing `ui.ParseSVG`.
- **Fix Plan**: Validate rendered SVG output (reject/sanitize NUL bytes, reject `NaN`/`Inf` SVG path/transform tokens) and downgrade offending output cleanly to `DiagramArtifact{IsFallback: true}`.
- **Acceptance**: Both degenerate inputs return `IsFallback: true` with safe fallback rendering.
- **Status**: [x] Fixed (`TestBatch3_PR04_4_MermaidRejectsNaNInfAndNUL` red->green; added `validatePieSource`, `validateMermaidSVG` (`encoding/xml` + NUL + finite geometry attrs), and finite positive dimension validation).

### Batch 3 Gate Checklist
- [x] Branch created from `master` (`9b8ccbc`): `fix/batch-3-render-math-cache-mermaid`
- [x] Strict TDD Red -> Green (all 12 `TestBatch3_PR03_1`..`TestBatch3_PR04_4` in `internal/render/interrogate_batch3_test.go` failed before fixes and pass after)
- [x] `CGO_ENABLED=0 go test -v -count=1 ./internal/render` (`0.523s`, 0 failures/skips) & `CGO_ENABLED=1 go test -race -count=1 ./internal/render` (`4.874s`) PASS
- [x] `BenchmarkPrecheck_*` (`0 B/op, 0 allocs/op`), `BenchmarkRender_CacheHit` (`773.8–781.1 ns/op`, `2 allocs/op`), `BenchmarkMermaid_FlowchartCJK` (`100.7–107.1 µs/op`), `./scripts/verify-render-rss.sh` (`post_100_rss_mib=11.34 <= 20 MiB`, `errors=0`) PASS
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, 7/7 pure-Go & `-race`, `bin/spanmd 17.82 MiB` / `bin/spanmd.exe 18.63 MiB` / `bin/spanmd-darwin-arm64 16.71 MiB` / `bin/spmdctl 3.30 MiB`, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.18`, `references/math-render-pipeline.md`)
- [x] **Batch 3 Review Gate** (approved & merged to `master` as `0bbf488`; progress `24/50`)

---

## Batch 4 — `internal/doc` Session Consistency & LivePreview Projection (`4 items`, all `P2`)

Branch: `fix/batch-4-doc-session-livepreview` (after Batch 1 merged into `master`)

### 4.1 `PR-05.1` `[P2]` — Direct `Buffer`/`State` edits before `ApplyEdit`/`ToggleBold` desync AST or panic
- **Location**: [`internal/doc/session.go:135-203`](../../internal/doc/session.go#L135-L203)
- **Reproduction**: Mutate `sess.Buffer.Edit(...)` or `sess.State.Insert(...)` then call `ApplyEdit` / `ToggleBold` (`SyncASTIfNeeded=false AST stale` or `panic: slice bounds out of range`).
- **Fix Plan**: Call `s.SyncASTIfNeeded()` at entry to `ApplyEdit` and range-clamping helpers before using `s.AST` / computing byte-to-Point edit records so out-of-band buffer mutations always reconcile AST cleanly first.
- **Acceptance**: Interleaved `State.Insert` / `Buffer.Edit` + `ApplyEdit` / `ToggleBold` never panic or leave AST stale.
- **Status**: [x] Fixed (`TestBatch4_PR05_1_DirectBufferAndStateEditsBeforeApplyEditAndToggleBold` red->green; `ApplyEdit` calls `SyncASTIfNeeded` and checks `len(s.AST.Source()) != beforeLen`, and `ApplyExternalReload` syncs AST on no-op path).

### 4.2 `PR-06.1` `[P2]` — Table `editor.Block` closure captures mutable `s.AST` + stale `tableIdx`
- **Location**: [`internal/doc/live_preview.go:289-304`](../../internal/doc/live_preview.go#L289-L304), [`internal/doc/table_block.go:109-120`](../../internal/doc/table_block.go#L109-L120)
- **Reproduction**: Mutating/deleting blocks after projecting tables invokes stale closure hitting `panic: runtime error: index out of range [13] with length 10` (or vanished table on AST shift).
- **Fix Plan**: Pre-extract immutable table cell/alignment snapshot struct (strings + column widths) during `Project()`, capturing only the immutable snapshot value inside `editor.Block.Content` instead of `*parser.Document` + `tableIdx`.
- **Acceptance**: Concurrent AST mutation never panics inside table callbacks or loses projected tables across AST shifts.
- **Status**: [x] Fixed (`TestBatch4_PR06_1_TableBlockUsesImmutableSnapshot` red->green; added `TableSnapshot` / `ExtractTableSnapshot` / `BuildFixedWidthTableSnapshot` and isolated local `*parser.Document` for custom `RenderTable` hooks so closures never touch `s.AST`).

### 4.3 `PR-06.2` `[P2]` — EOF `Table`, `MathBlock`, and `Mermaid` blocks without trailing `\n` fail to project
- **Location**: [`internal/doc/live_preview.go:557-569`](../../internal/doc/live_preview.go#L557-L569)
- **Reproduction**: Ending document directly on `| a | b |` / `$$` / ```` ``` ```` without `\n` leaves `blocks=0 repls=0`.
- **Fix Plan**: Update `blockHideRange` so EOF blocks lacking trailing `\n` clamp `end = len(src)` cleanly (instead of failing on `strings.IndexByte < 0`).
- **Acceptance**: All three block kinds project `blocks=1` both with and without trailing EOF `\n`.
- **Status**: [x] Fixed (`TestBatch4_PR06_2_EOFBlocksWithoutTrailingNewline` red->green; `blockHideRange` clamps `end = len(src)` when `nlRel < 0`).

### 4.4 `PR-06.3` `[P2]` — List/task items starting with nested `MathBlock`/`Mermaid`/`Table` emit overlapping replacements
- **Location**: [`internal/doc/live_preview.go:386-441`](../../internal/doc/live_preview.go#L386-L441)
- **Reproduction**: `- $$x$$` or `- [x] $$x$$` emits both list/checkbox replacement and child block-hide replacement on the same line (`projected=2 kept=1`).
- **Fix Plan**: Clamp or coordinate replacement ranges so list marker / task checkbox `[start, boxEnd]` never overlaps child block fold ranges `[boxEnd+1, ...]` (allowing both checkbox/bullet replacement and block hide/render without collision).
- **Acceptance**: Both task/bullet replacement and nested block render survive `editor.State.SetReplacements`.
- **Status**: [x] Fixed (`TestBatch4_PR06_3_ListAndTaskNestedBlocksNonOverlappingReplacements` red->green; `blockHideRange` distinguishes `fullLine` vs nested start `bStart` + stops before trailing `\n`, and `Item` anchors markers at `b.Start`).

### Batch 4 Gate Checklist
- [x] Branch created from `master` (`51f20a6`): `fix/batch-4-doc-session-livepreview`
- [x] Strict TDD Red -> Green (all 4 tests `TestBatch4_PR05_1`..`TestBatch4_PR06_3` in `internal/doc/interrogate_batch4_test.go` failed before fixes and pass after)
- [x] `CGO_ENABLED=0 go test -v -count=1 ./internal/doc` (`0.216s`, 0 failures/skips) & `CGO_ENABLED=1 go test -race -count=1 ./internal/doc` (`2.275s`) PASS
- [x] `BenchmarkDocIncrementalEdit200KB` (`0.645–0.666 ms/op`, `29 allocs/op`), `BenchmarkLivePreviewProject200KB` (`2.182–3.519 ms/op`), `BenchmarkDense200KB_UIFrameProfile` (`6.750–8.410 ms/op`, median `7.071 ms/op`) PASS
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, 7/7 pure-Go & `-race`, `bin/spanmd 17.83 MiB` / `bin/spanmd.exe 18.63 MiB` / `bin/spanmd-darwin-arm64 16.71 MiB` / `bin/spmdctl 3.30 MiB`, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.20`, `references/api/internal-contracts.md`)
- [x] **Batch 4 Review Gate** (approved & merged to `master` as `73893b9`; progress `28/50`)

---

## Batch 5 — `internal/ui` M1/M2 Actions, Navigation, Search Focus & File Watching (`8 items`, all `P2`)

Branch: `fix/batch-5-ui-actions-search-focus-nav` (after Batch 1 & Batch 2 merged into `master`)

### 5.1 `PR-08.1` `[P2]` — Unwired Open dialog (`Ctrl+O` / `file.open_dialog`) and `ActionEditorCut` (`editor.cut`)
- **Location**: [`internal/ui/actions.go`](../../internal/ui/actions.go), [`internal/ui/clipboard.go`](../../internal/ui/clipboard.go), [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go), [`cmd/spanmd/main.go`](../../cmd/spanmd/main.go)
- **Pre-Check**: Verified `mygo@v1.0.0-beta.10` (`dialog.go:143`) natively exposes `mygo.Dialog.Open(mygo.OpenDialogOptions) ([]string, error)` (blocks calling goroutine dispatching `ShowOpenDialog` to main thread; zero new dependencies).
- **Fix Plan**: Wire `ActionEditorCut` (`editor.cut`) to cut active selection through `Controller`/`ClipboardProvider`, and wire `ActionFileOpenDialog` (`file.open_dialog`, menu item + `Cmd/Ctrl+O` shortcut).
- **Acceptance**: `Ctrl+O`, File menu Open, and `editor.cut` all execute via canonical Actions cleanly.
- **Status**: [x] Fixed (`TestBatch5_PR08_1_OpenDialogMenuShortcutAndEditorCut` red->green; added `ActionFileOpenDialog`, `BuildAppMenu` Open item + `CmdOrCtrl+O`, `ClipboardWriter`, `CutSelection`, `OpenFileDialogFunc`/`OpenFromDialog`, `Ctrl+O`/`Ctrl+X` shortcuts, and off-main-thread `mygo.Dialog.Open` in `cmd/spanmd`).

### 5.2 `PR-08.3` `[P2]` — `EditorController.SelectAndRefresh` splits multi-byte UTF-8 rune offsets
- **Location**: [`internal/ui/editor_controller.go`](../../internal/ui/editor_controller.go)
- **Reproduction**: `SelectAndRefresh(1, 4)` inside CJK text inserts mid-rune, producing invalid UTF-8 (`utf8.ValidString=false`).
- **Fix Plan**: Snap `[start, end]` onto valid UTF-8 rune boundaries using `sess`/buffer chunk helpers (mirroring `ClampByte` / rune boundary alignment) before calling `st.Select`.
- **Acceptance**: Arbitrary byte inputs to `SelectAndRefresh` always align cleanly to UTF-8 rune boundaries.
- **Status**: [x] Fixed (`TestBatch5_PR08_3_SelectAndRefreshAlignsUTF8Boundaries` red->green; added `clampUTF8Offset` in `SelectAndRefresh` and `CaretRect`).

### 5.3 `PR-08.4` `[P2]` — `decodeDataURIImage` rejects uppercase `DATA:` scheme accepted by `WorkspaceFs.ResolveAsset`
- **Location**: [`internal/ui/render_bridge.go`](../../internal/ui/render_bridge.go)
- **Reproduction**: `DATA:image/png;base64,...` returns `not a data URI`.
- **Fix Plan**: Match scheme prefix case-insensitively (`len(rawURI) >= 5 && strings.EqualFold(rawURI[:5], "data:")`).
- **Acceptance**: Uppercase/mixed-case `DATA:` URIs decode identically to `WorkspaceFs.ResolveAsset`.
- **Status**: [x] Fixed (`TestBatch5_PR08_4_DecodeDataURIImageUppercaseScheme` red->green; `strings.EqualFold(rawURI[:5], "data:")`).

### 5.4 `PR-09.1` `[P2]` — Read-mode search locates matches in hidden editor without scrolling preview
- **Location**: [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go), [`internal/ui/render_bridge.go`](../../internal/ui/render_bridge.go)
- **Reproduction**: Searching in Read mode moves `cursor_line=94` (`"1 / 1"`) while `preview_scroll_y=0.0`.
- **Fix Plan**: Map `match.Start` to its enclosing `BlockIndex` + heading anchor / `ReadScrollTargetSig`, scrolling virtualized `ReadPane` list (`listEl.ScrollTo`) or small-doc Read `markdown.View`/`ReadScroll` into view on search update/next/prev.
- **Acceptance**: Read-mode search brings every match's block into viewport (`ReadScroll.Y > 0`).
- **Status**: [x] Fixed (`TestBatch5_PR09_1_ReadModeSearchScrollsPreview` red->green for both `<=64` CRLF and `>64` virtualized Read docs; added `resolveSpanMDAnchorBlock` (`AnchorBlock` + CRLF-safe `lineStartByteOffset`) and `scrollReadPreviewToMatch` in `UpdateSearchQuery`/`SearchNext`/`SearchPrev`).

### 5.5 `PR-09.2` `[P2]` — `OutlineJump` slug mismatch on `_`/`—` headings fails `ScrollToAnchor` in Read mode
- **Location**: [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go), [`internal/doc/outline.go`](../../internal/doc/outline.go)
- **Reproduction**: Headings like `## editor.paste_image_b64` and `## Phase 1 — Setup` yield `ScrollToAnchor=false ReadScroll.Y=0.00`.
- **Fix Plan**: Align `SlugifyHeading` in `internal/doc/outline.go` strictly with `mygo/ui/markdown`'s `markdown.Slug` algorithm (including punctuation/underscore/em-dash normalization and duplicate suffixes).
- **Acceptance**: `mv.ScrollToAnchor(h.AnchorID)` succeeds (`true`, `ReadScroll.Y > 0`) for `_`, `—`, `-`, `/` and CJK headings.
- **Status**: [x] Fixed (`TestBatch5_PR09_2_SlugifyHeadingMatchesMyGoMarkdownSlug` + `TestBatch5_PR09_2_OutlineJumpScrollsUnderscoreAndEmDashHeadings` red->green; `SlugifyHeading`, `parser.PlainText`, and collision-skipping dedup match `markdown.Slug`/`headingNamed` verbatim).

### 5.6 `PR-09.3` `[P2]` — `WatchCoordinator` (`syncWatchTarget`) skips external active files outside initial `workspaceRoot`
- **Location**: [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go)
- **Reproduction**: With open folder `rootA`, opening `ext/other.md` leaves `target=rootA`; disk edits to `other.md` never trigger reload/warning.
- **Fix Plan**: Maintain separate/dual watch targets (or per-active-file watcher when active document lies outside `workspaceRoot`) so active files outside `workspaceRoot` are always watched alongside tree refreshes.
- **Acceptance**: Active external files trigger clean hot-reload and dirty conflict warnings regardless of open sidebar folder.
- **Status**: [x] Fixed (`TestBatch5_PR09_3_WatchCoordinatorWatchesExternalFileOutsideWorkspaceRoot` red->green; split watcher into `rootWatch` + `fileWatch` `watchSlot`s with `reconcileWatchSlot` and `isPathWithinDir`).

### 5.7 `PR-09.4` `[P2]` — `CloseSearch` (`Ctrl+F` -> `Esc`) focuses `root` instead of returning focus to active editor
- **Location**: [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go), [`internal/ui/source_pane.go`](../../internal/ui/source_pane.go), [`internal/ui/split_pane.go`](../../internal/ui/split_pane.go), [`internal/ui/live_preview_pane.go`](../../internal/ui/live_preview_pane.go)
- **Reproduction**: `Ctrl+F -> Esc` leaves subsequent typing ignored (`content="# Focus\n\nAlpha beta\n"`).
- **Fix Plan**: Return focus to the active `editor.View` when in Source/Split/LivePreview modes (`focusEditorFn` / mode-aware refocus callback), keeping `root.Focus()` for Read mode.
- **Acceptance**: Pressing `Esc` in SearchBar immediately restores typing caret & IME input in editable modes.
- **Status**: [x] Fixed (`TestBatch5_PR09_4_CloseSearchRestoresEditorFocus` red->green across Source/Split/LivePreview + Read fallback; added `SetFocusEditorCallback`/`ClearFocusEditorCallback` with `ui.OnCleanup`).

### 5.8 `PR-09.5` `[P2]` — `CloseTabIndex` resets active tab scroll even when closing an inactive background tab
- **Location**: [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go)
- **Reproduction**: Closing background tab resets foreground `ReadScroll.Y 300.00 -> 0.00`.
- **Fix Plan**: Only reset `ReadScroll` / `ReadScrollTargetSig` when `removed == prevActive` (or when tab book resets to `Welcome.md`).
- **Acceptance**: Closing inactive tabs leaves active scroll position completely undisturbed.
- **Status**: [x] Fixed (`TestBatch5_PR09_5_CloseInactiveTabPreservesActiveScroll` red->green; gated scroll reset and watcher/signal resync in `CloseTabIndex` behind `activeChanged`).

### Batch 5 Gate Checklist
- [x] Branch created from `master` (`34a2f27`, Batch 4 merged): `fix/batch-5-ui-actions-search-focus-nav`
- [x] Pre-check `PR-08.1`: `mygo@v1.0.0-beta.10` natively exposes `mygo.Dialog.Open` (`dialog.go:143`); zero extra dependencies
- [x] Strict TDD Red -> Green (all 9 tests `TestBatch5_PR08_1`..`PR09_5` in `internal/doc/interrogate_batch5_test.go` & `internal/ui/interrogate_batch5_test.go` failed before fixes and pass after)
- [x] `CGO_ENABLED=0 go test -count=1 ./internal/doc ./internal/ui` (`0.249s` / `2.383s`) & `-race` (`2.563s` / `10.662s`) PASS
- [x] `BenchmarkOpenWorkspace500Files` (`2.916–3.148 ms/op`, `5909–5910 allocs/op`) & `BenchmarkSearchUpdate200KB` (`1.910–1.981 ms/op`, `3849–3852 allocs/op`, 3 rounds each) PASS with zero regression
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, 7/7 pure-Go & `-race`, `bin/spanmd 17.89 MiB` / `bin/spanmd.exe 18.70 MiB` / `bin/spanmd-darwin-arm64 16.78 MiB` / `bin/spmdctl 3.30 MiB`, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.22`, `references/commands.md`, `references/api/internal-contracts.md`, `references/mygo-pitfalls.md`)
- [x] **Batch 5 Review Gate** (approved & merged to `master` as `c5d133d`; progress `36/50`)

---

## Batch 6 — `internal/ui` M3 Split, Virtualization, Image Paste & LivePreview Bounds (`10 items`, all `P2`)

Branch: `fix/batch-6-ui-split-virtualization-paste-bounds` (after Batch 1 & Batch 5 merged into `master`)

### 6.1 `PR-10.2` `[P2]` — Virtualized (`>64` blocks) Read/Split breaks document-wide link reference definitions
- **Location**: [`internal/ui/read_pane.go:51-82`](../../internal/ui/read_pane.go#L51-L82), [`internal/ui/split_pane.go:228-264`](../../internal/ui/split_pane.go#L228-L264)
- **Reproduction**: 70-paragraph doc renders `[Click me][target]` literally instead of resolving `[target]: https://...`.
- **Fix Plan**: Extract document-level link reference definitions once from AST/source and append or inject active reference map / block suffix for virtualized block rendering when a block contains reference links.
- **Acceptance**: Reference links resolve identically in `<=64` and `>64` block Read/Split modes.
- **Status**: [x] Fixed (`TestBatch6_PR10_2_VirtualizedReadAndSplitResolveReferenceLinks` red->green in `Read` & `Split`; `extractLinkRefDefsBlock` + `appendLinkRefDefsIfNeeded` in `split_pane.go` reused via `buildPreviewBlockItems` for `ui.List` & `<=64` Split loop, skipping `CodeBlock`/`MathBlock`/`HTMLBlock`/`Frontmatter` and `[^footnote]:`).

### 6.2 `PR-10.3` `[P2]` — `SaveCurrent` + immediate typing triggers spurious conflict warning
- **Location**: [`internal/ui/workspace_model.go:1391-1416,1802-1810`](../../internal/ui/workspace_model.go#L1391-L1416)
- **Reproduction**: Late fsnotify event from own write arrives after `savingPaths` decrements while buffer has newer edit, raising false `last_error="file changed on disk while buffer has unsaved changes"`.
- **Fix Plan**: Track `lastSavedDiskContent` / hash (plus recent self-write timestamp/grace window) per saved path so WatchCoordinator recognizes disk content matching our own recent save rather than flagging external modification.
- **Acceptance**: Rapid Save + immediate typing never raises self-conflict errors.
- **Status**: [x] Fixed (`TestBatch6_PR10_3_SaveCurrentPlusImmediateTypingNoSpuriousConflict` red->green; added `lastSavedDisk` map in `WorkspaceModel` recorded on load/reload/watch/save and cleaned on tab close so watch echo matching own saved bytes suppresses spurious conflict while external changes still trigger).

### 6.3 `PR-10.4` `[P2]` — `SplitPane` lacks bidirectional scroll sync (`<=64` block ScrollY sync & Preview->Source sync)
- **Location**: [`internal/ui/split_pane.go:274-295`](../../internal/ui/split_pane.go#L274-L295)
- **Reproduction**: Scrolling Source/changing block in `<=64` Split leaves `ReadScroll.Y=0.00`; scrolling Preview keeps `Source.ScrollY=1718.00`.
- **Fix Plan**: Sync active block / proportional scroll onto `ReadScroll` in non-virtualized Split, and wire Preview scroll changes (`ReadScroll` observer outside loop recursion via loop guard) back to Source line visibility.
- **Acceptance**: Moving Source cursor/scroll moves Preview smoothly, and scrolling Preview syncs Source line offset.
- **Status**: [x] Fixed (`TestBatch6_PR10_4_SplitPaneBidirectionalScrollSync` red->green; added `splitScrollSync` coordinator in `split_pane.go` with `DrawOver->ctx.Post` Source->Preview and `ReadScroll.Y()` `ui.Effect->ctx.Post` Preview->Source proportional sync, one-shot echo suppression, and `<=64` `ScrollIntoView` block sync).

### 6.4 `PR-10.5` `[P2]` — Growing `Read`/`Split` doc from `<=64` to `>64` blocks stays unvirtualized
- **Location**: [`internal/ui/split_pane.go:207-222,313-370`](../../internal/ui/split_pane.go#L207-L222), [`internal/ui/read_pane.go:42-49`](../../internal/ui/read_pane.go#L42-L49)
- **Reproduction**: Editing a document across the `64`-block boundary fails to remount `ui.List` because `splitPreviewModeKey`/`readPaneKey` never re-evaluates on content/block-count changes.
- **Fix Plan**: Maintain a lightweight `LargeDocSig *ui.Signal[bool]` (`BlockCount() > splitPerBlockThreshold`) updated by `WorkspaceModel` on AST sync so crossing the threshold cleanly flips between unvirtualized and virtualized `ui.List` without rebuilding on normal edits.
- **Acceptance**: Crossing 64 blocks upward/downward dynamically toggles `ui.List` virtualization.
- **Status**: [x] Fixed (`TestBatch6_PR10_5_Crossing64BlocksDynamicallyTogglesVirtualization` red->green; added `WorkspaceModel.LargeDocSig *ui.Signal[bool]` synced on snapshot updates and wired `ReadPane`/`SplitPane` `DynamicOn` keys so crossing 64 blocks dynamically flips `ui.List`).

### 6.5 `PR-10.6` `[P2]` — Global `Cmd/Ctrl+B` leaks from `SearchBar` into document bolding
- **Location**: [`internal/ui/actions.go:171-177`](../../internal/ui/actions.go#L171-L177)
- **Reproduction**: Pressing `Ctrl+B` while `SearchBar` has focus toggles `**Alpha**` inside document.
- **Fix Plan**: Scope editable formatting/paste shortcuts (`Cmd+B`, `Cmd+I`, `Cmd+E`, `Cmd+V`, `Cmd+Z`, `Cmd+Y`) so they do not mutate the document when `SearchBar` / chrome widgets hold focus.
- **Acceptance**: `Ctrl+B` / `Ctrl+V` inside `SearchBar` or toolbar chrome never mutates the underlying document.
- **Status**: [x] Fixed (`TestBatch6_PR10_6_SearchBarShortcutsDoNotMutateDocument` red->green; added `RegisterRootShortcutsWithScope` in `actions.go` and wired `canvasEl.Valid() && canvasEl.FocusWithin()` in `shell.go`).

### 6.6 `PR-11.1` `[P2]` — Async image paste inserts at completion-time selection rather than invocation-time selection
- **Location**: [`internal/ui/workspace_model.go:2000-2003,2035-2041`](../../internal/ui/workspace_model.go#L2000-L2003)
- **Reproduction**: Moving caret while PNG write runs changes insertion/replacement offset.
- **Fix Plan**: Capture invocation selection `[anchor, head]` and expected buffer version inside `PreparePasteImage()`, applying via adjusted/tracked edit or `SelectAndRefresh` if buffer unchanged since invocation.
- **Acceptance**: Async PNG save inserts at invocation-time caret/selection regardless of intervening cursor movement.
- **Status**: [x] Fixed (`TestBatch6_PR11_1_AsyncImagePasteUsesInvocationSelection` red->green; captured clamped `Selection` + `ExpectedVersion` outside lock in `PreparePasteImage` and applied at invocation selection in `CompletePasteImage`).

### 6.7 `PR-11.2` `[P2]` — `FormatPastedImageMarkdown` on blank line before paragraph merges image into paragraph as alt text
- **Location**: [`internal/ui/clipboard.go:144-178`](../../internal/ui/clipboard.go#L144-L178)
- **Reproduction**: Pasting PNG onto blank line preceding `Para 2` omits trailing `\n\n`, yielding `Split tealPx=0`, `LivePreview blocks=0 tealPx=0`.
- **Fix Plan**: Ensure `prefix` and `suffix` enforce blank-line isolation whenever preceding/following text is non-empty after trimming line ends — including when cursor sits on an empty line immediately before non-image paragraph text (`normAfter` starting with `\nPara 2`).
- **Acceptance**: Pasting on empty line above paragraph isolates `![](...)` with blank lines so Split and LivePreview both render PNG pixels.
- **Status**: [x] Fixed (`TestBatch6_PR11_2_FormatPastedImageOnBlankLineBeforeParagraph` red->green in `Split` & `LivePreview`; updated `FormatPastedImageMarkdown` in `clipboard.go` to check first line & following paragraph so blank-line paste adds isolating `\n`).

### 6.8 `PR-11.3` `[P2]` — `BuildImageBlock` caches by `{docPath, rawLink}` ignoring asset edits & stale async cross-tab writes
- **Location**: [`internal/ui/render_bridge.go:697-737`](../../internal/ui/render_bridge.go#L697-L737)
- **Reproduction**: Rapid tab switching stores `docB`'s decoded image under `a.md` key (`attempt 24: cache[a.md, "./assets/fig.png"] stores docB's 90x30 image`).
- **Fix Plan**: Capture `b.DocPath()` and current `assetRev` inside `BuildImageBlock` / loader goroutine BEFORE spawning goroutine; include `assetRev` (or local `mtime`) in `imageCacheKey`, and load relative to captured `docPath` rather than `b.DocPath()` at async completion time.
- **Acceptance**: Switching tabs mid-load never cross-contaminates `b.images`, and on-disk PNG overwrites always invalidate stale cached bitmaps.
- **Status**: [x] Fixed (`TestBatch6_PR11_3_BuildImageBlockNoCrossTabPoisonAndInvalidatesOnAssetEdit` red->green; added `assetRev` to `imageCacheKey` + `imageEpoch` + `LoadMarkdownImageForDoc` in `render_bridge.go` capturing `(docPath, epoch)` before goroutine spawn).

### 6.9 `PR-11.4` `[P2]` — Global `Cmd+V` triggers document image/text paste when chrome chrome button holds focus
- **Location**: [`internal/ui/actions.go:185`](../../internal/ui/actions.go#L185)
- **Reproduction**: Outline button focused + `Ctrl+V` creates `./assets/*.png` and sets `dirty=true`.
- **Fix Plan**: Guard `ActionEditorPaste` keyboard shortcut so it only fires when the active editor canvas (`EditorCanvas` / `editor.View`) holds focus (`FocusWithin`), routing `SearchBar` `Ctrl+V` cleanly through SearchBar input.
- **Acceptance**: `Ctrl+V` while chrome buttons are focused does not mutate document or save PNG assets.
- **Status**: [x] Fixed (`TestBatch6_PR11_4_ChromeFocusCtrlVDoesNotPasteIntoDocument` red->green; scoped `ActionEditorPaste` / editable shortcuts in `RegisterRootShortcutsWithScope` to `canvasEl.FocusWithin()`).

### 6.10 `PR-12.1` `[P2]` — `LivePreview` `editor.preview.block.*` bounds overflow width, report local coords, pre-layout heights, and negative `Y`
- **Location**: [`internal/ui/live_preview_pane.go:192-238`](../../internal/ui/live_preview_pane.go#L192-L238)
- **Reproduction**: Narrow pane publishes `W=640.0 > activeRect.W=260.0`; publishes editor-local coords (`56.0,0.0` outside pane `240.0,70.0`); initial switch reports raw line height (`H1=20.2`); stale negative `Y=-2231.0` after top scroll.
- **Fix Plan**: Compute block bounds anchored to active editor canvas/viewport screen bounds (`ed` container origin), clamp width to viewport width, skip/re-sample offscreen fallback negative/pre-layout rects cleanly after layout settles.
- **Acceptance**: `spmdctl bounds` returns window-relative, viewport-clamped, post-layout positive bounds matching on-screen geometry.
- **Status**: [x] Fixed (`TestBatch6_PR12_1_LivePreviewBlockBoundsWindowClampedPostLayoutPositive` red->green; added `publishLivePreviewBounds` + fingerprint-deduplicated `DrawOver->ctx.Post` in `live_preview_pane.go` using window-relative origin, viewport-clamped width/height, half-open `[StartLine, EndLine)` `LineTop`, and offscreen culling).

### Batch 6 Gate Checklist
- [x] Branch created from `master` (`ce623cf`, Batch 5 merged): `fix/batch-6-ui-split-virtualization-paste-bounds`
- [x] Strict TDD Red -> Green (all 10 tests `TestBatch6_PR10_2`..`PR12_1` in `internal/ui/interrogate_batch6_test.go` failed before fixes and pass 10/10 in `1.527s` after)
- [x] `CGO_ENABLED=0 go test -count=1 ./internal/ui` (`4.082s`) & `CGO_ENABLED=1 go test -race -count=1 ./internal/ui` (`13.032s`) PASS with zero reactive violations (`Untracked`/`OwnedWrites`/`StaticEffects` all empty)
- [x] Batch 6 UI benchmarks (`count=3`, `CGO_ENABLED=0`) PASS: `BenchmarkPaste2MiBPNGEndToEnd` `10.005–10.090 ms/op` (`2.319 png_MiB/op`), `BenchmarkDense200KB_UIFrameProfile` median `7.619 ms/op` (`7.618–10.536 ms/op`), `BenchmarkModeCycleAndEdit200KB` `8.696–8.942 ms/op`
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, `go vet`, 7/7 pure-Go & `-race`, `bin/spanmd 17.93 MiB`, `bin/spanmd.exe 18.75 MiB`, `bin/spanmd-darwin-arm64 16.81 MiB`, `bin/spmdctl 3.30 MiB`, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.24`, `references/api/internal-contracts.md`, `references/mygo-pitfalls.md`)
- [x] **Batch 6 Review Gate** (approved & merged to `master` as `267620c`; progress `46/50`)

---

## Batch 7 — `internal/automation` IPC & PR-13 Hyprland IME/DPI Gates (`4 items`, all `P2`)

Branch: `fix/batch-7-automation-ime-verification` (after Batches 1–6 merged into `master`)

### 7.1 `PR-07.1` `[P2]` — `BootstrapMyGoEnv` spawns `MYGO_AUTOMATION` without `os.MkdirAll` on parent dir
- **Location**: [`internal/automation/bootstrap_unix.go:19-58`](../../internal/automation/bootstrap_unix.go#L19-L58)
- **Reproduction**: Missing parent dir fails `mygo: automation: listen unix .../spanmd.mygo.sock: bind: no such file or directory`.
- **Fix Plan**: Call `os.MkdirAll(filepath.Dir(mygoSock), 0o700)` before `syscall.Exec` whenever `mygoSock` has a non-empty parent directory.
- **Acceptance**: Passing `--automation-sock /tmp/newdir/a.sock` creates parent dir and attaches automation cleanly.
- **Status**: [x] Fixed (`TestBatch7_PR07_1_BootstrapCreatesMissingParentDir` red->green including real subprocess exec; `bootstrapMyGoEnv` in `internal/automation/bootstrap_unix.go` creates `filepath.Dir(derived)` with `0o700` for filesystem socket paths before `execFn`).

### 7.2 `PR-07.2` `[P2]` — Plain endpoint resolves CWD-relative and non-Unix lacks Windows Named Pipe support
- **Location**: [`internal/automation/protocol.go:196-225`](../../internal/automation/protocol.go#L196-L225), [`internal/automation/bootstrap_other.go:12-18`](../../internal/automation/bootstrap_other.go#L12-L18)
- **Reproduction**: Endpoint `spanmd-99999` binds `dirA/spanmd-99999` unreachable from `dirB`; Windows/non-Unix targets fall back to Unix socket files instead of Named Pipes (`spanmd-<pid>`), while upholding `CGO_ENABLED=0` and zero bloat gate `I7`.
- **Fix Plan**: Normalize bare endpoint names onto `os.TempDir()` (Unix) / `\\.\pipe\<name>` (Windows), and split `protocol_unix.go` vs `protocol_windows.go` (using pure-Go `golang.org/x/sys/windows` or pure syscall Named Pipe listener/dialer without forbidden JS/CGO deps — verify `go list -deps ./cmd/spanmd` remains gate-clean!).
- **Acceptance**: Cross-directory clients resolve bare endpoints consistently on Linux, and Windows `GOOS=windows` cross-compile links Named Pipe transport under `CGO_ENABLED=0`.
- **Status**: [x] Fixed (`TestBatch7_PR07_2_BareEndpointCrossDirAndWindowsPipe` red->green; added `defaultSocketEndpointForOS` / `normalizeEndpointForOS` / `deriveMyGoSocketPathForOS` in `protocol.go`, split `protocol_unix.go` (`!windows`) + pure-Go stdlib `syscall`/`unsafe` overlapped `winPipeListener`/`winPipeConn` in `protocol_windows.go` (`windows`) with zero `go.mod` additions, stored `boundAddr` on `Bridge`, and verified `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet` + `go test -c` + `go list -deps`).

### 7.3 `PR-13.1` `[P2]` — `verify_ime_popup.py` clips scan at `y_start = int((ry+rh)*scale)-1`, passing upward popup misalignment
- **Location**: [`scripts/verify-ime-dpi-hyprland.sh:205`](../../scripts/verify-ime-dpi-hyprland.sh#L205)
- **Reproduction**: Synthetic `-15 DIP` upward popup logs `dy_rect=-1.00`, `exit=0`.
- **Fix Plan**: Expand vertical scan window above caret (`y_start = max(0, int((ry - 120) * scale))`) while restricting to window/editor region so upward popup displacement (`dy_rect < -4.0`) is caught and fails the gate.
- **Acceptance**: Synthetic `-15 DIP` upward popup fails non-zero; aligned live run passes `<= 4.0 px`.
- **Status**: [x] Fixed (`TestBatch7_PR13_1_VerifyIMEPopupCatchesUpwardMisalignment` red->green; `verify_ime_popup.py` scans `y_start = max(int(68*scale), int((ry-120)*scale))`, filters rows via `max_run >= int(30*scale)` against sparse preedit glyphs, uses strict `y == cur[-1] + 1` adjacency, and trims narrow 1–2px touching underline whiskers; live Hyprland run passes at `1.0x`/`1.5x`/`2.0x` within `0.00–1.33 px`).

### 7.4 `PR-13.2` `[P2]` — LivePreview IME `[6/7]` checks Step `[5/7]` saved `"你好"` bytes instead of LivePreview commit
- **Location**: [`scripts/verify-ime-dpi-hyprland.sh:732`](../../scripts/verify-ime-dpi-hyprland.sh#L732)
- **Reproduction**: `tail -n 2 "${DOC_PATH}" | grep -q "你好"` matches `"Target line: 你好"` written before LivePreview step, passing with 0 LivePreview commit bytes.
- **Fix Plan**: Require distinct expected text committed specifically in Step `[6/7]` (e.g., append unique marker token via `fcitx5` / assert line diff against Step `[5/7]` file snapshot before Save).
- **Acceptance**: Zero LivePreview commit exits non-zero; real LivePreview IME commit passes end-to-end.
- **Status**: [x] Fixed (`TestBatch7_PR13_2_LivePreviewCommitGateRejectsStaleSourceBytes` red->green; added `DOC_BEFORE_LP` pre-Step-[6/7] snapshot and `verify_lp_commit.py` rejecting unchanged bytes and CRLF while requiring newly committed CJK ideographs on `Target line:` — live run verified `LP_COMMIT_OK: target='Target line: 你好中文隐喻测试时' delta='中文隐喻测试时'`).

### Batch 7 Gate Checklist
- [x] Branch created from `master` (`e32b68a`, Batch 6 merged): `fix/batch-7-automation-ime-verification`
- [x] Strict TDD Red -> Green (all 4 tests `TestBatch7_PR07_1`, `TestBatch7_PR07_2`, `TestBatch7_PR13_1`, `TestBatch7_PR13_2` in `internal/automation/interrogate_batch7_test.go` & `interrogate_batch7_unix_test.go` failed before fixes and pass 4/4 in `3.352s` after)
- [x] `CGO_ENABLED=0` (`go.mod` unchanged) `GOOS=windows GOARCH=amd64 go vet ./internal/automation ./cmd/spanmd ./cmd/spmdctl`, `go test -c -o /dev/null ./internal/automation`, and Windows zero-bloat `go list -deps` checks PASS
- [x] `./scripts/verify-spmdctl-live.sh` 7/7 PASS
- [x] `HYPRUSE_BACKGROUND=1 ./scripts/verify-ime-dpi-hyprland.sh` 7/7 PASS (`Source 1.0x` `dx=+0.00 dy=+0.00`, `LivePreview 1.0x` `dx=+0.00 dy=+0.00`, `LivePreview 1.5x` `dx=+0.33 dy=+0.33`, `LivePreview 2.0x` `dx=+0.00 dy=+0.00`, `PREEDIT_PERF` `active_median=0.600ms`, `LP_COMMIT_OK`)
- [x] `./scripts/check-gates.sh` (`6/6 PASS`: zero banned deps, DAG/guardrails, `go vet`, 7/7 pure-Go & `-race`, `bin/spanmd 17.93 MiB`, `bin/spanmd.exe 18.77 MiB`, `bin/spanmd-darwin-arm64 16.81 MiB`, `bin/spmdctl 3.31 MiB`, Rust archive clean)
- [x] `kb u` write-back (`SKILL.md` `v1.0.26`, `references/api/internal-contracts.md`)
- [x] **Batch 7 Review Gate** (approved & merged to `master` as `dfbaebd`; progress `50/50`)
