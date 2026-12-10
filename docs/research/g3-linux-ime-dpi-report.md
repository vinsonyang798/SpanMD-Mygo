# Phase G3 Report — Linux Hyprland `fcitx5` IME & Heterogeneous DPI Verification (`PR-13`)

**Date:** 2026-12-10  
**Branch:** `pr/13-linux-ime-dpi` (from `master` @ `79c9e81`)  
**Closes:** [`docs/research/mygo-pure-go-spike-report.md`](mygo-pure-go-spike-report.md) §9.4 Deferred Verification Gap #4  
**Status:** Verified in unit tests (`CGO_ENABLED=0` and `-race`) and isolated live Hyprland + `fcitx5` + multi-monitor DPI E2E (awaiting PR-13 Review Gate)

---

## 1. Executive Verdict

**PASS.** SpanMD's Go + MyGo 1.0 stack (`CGO_ENABLED=0`) accurately tracks the editor caret via `TextInputClient.BoundsForRange` -> `engine.windowInput` -> GTK4 `gtk_im_context_set_cursor_location` -> Wayland `zwp_text_input_v3.set_cursor_rectangle` across Source, Split, and LivePreview modes, including soft line wraps, vertical scrolling, unfolded/folded math & Mermaid blocks, live `fcitx5` preedit/commit, and heterogeneous monitor DPI transitions (`1.0x -> 1.5x -> 2.0x -> 1.0x` via `wp_fractional_scale_v1`):

- **Live `fcitx5` popup alignment:** **`0.00–1.00 px`** across `Source 1.0x`, `LivePreview 1.0x`, `LivePreview 1.5x`, and `LivePreview 2.0x` (gate: `<= 4.0 px`).
- **20 consecutive preedit frame latency (`MYGO_FRAME_STATS=all`):** `active_median = 0.500 ms`, `active_p95 = 0.600 ms`, `active_max = 0.700 ms`, `gc_frames = 0` (gate: `median <= 8.3 ms`; PR-12 M3 trunk baseline: `p50 = 0.200–0.300 ms`, `interactive_max = 3.100–3.400 ms`).
- **Heterogeneous DPI transitions:** `wp_fractional_scale_v1.preferred_scale` delivered `120` (`1.0x`), `180` (`1.5x`), `240` (`2.0x`); physical framebuffer sizes scaled cleanly (`1440x900`, `1800x1080`, `2400x1440`) while UI layout stayed strictly in logical DIPs (`1440x900` on `1.0x`, `1200x720` on `1.5x`/`2.0x`) with zero blurry upscaling.

---

## 2. Test Environment & Isolation Methodology

| Component | Details |
| :--- | :--- |
| Host OS / Compositor | Omarchy (Arch Linux) + Hyprland `0.57.2` (`eDP-1` `1920x1080@1.0x`, `activeworkspace=2`) |
| Input Method | `fcitx5 5.1.23` (`pinyin` + `keyboard-us`, `default-dark` theme, `Noto Sans CJK SC 12`, `PerScreenDPI=True`) |
| Toolkit / Runtime | Go `1.27.4` (`CGO_ENABLED=0`), MyGo `v1.0.0-beta.10`, GTK4 `4.24.2` (`zwp_text_input_v3` + `wp_fractional_scale_v1`) |
| Isolation Setup | Nested `AQ_BACKENDS=wayland Hyprland` launched silently on host workspace `98`, exposing 3 unoccluded headless outputs (`HL-100` `1440x900@1.0x`, `HL-150` `1800x1080@1.5x`, `HL-200` `2400x1440@2.0x`) + isolated `dbus-launch` session + `fcitx5` inside nested `WAYLAND_DISPLAY` |
| Host Impact | Zero focus steals (`activeworkspace` stayed `2`), zero monitor config mutations, zero host clipboard or IME contamination |

---

## 3. Code Hardening & Unit Test Coverage (`internal/ui/`)

### 3.1 Code Changes
1. [`internal/ui/editor_controller.go`](../../internal/ui/editor_controller.go):
   - Added `EditorController.CaretRect() (ui.Rect, bool)` exposing the clamped editor-local logical caret rectangle (`st.Rect(st.Cursor())`).
   - Updated `EditorController.ScrollToLine(line int)` to call `c.state.Refresh()` immediately after `c.state.ScrollTo(...)` so programmatic scrolls flush editor layout and `SetTextInput` coordinates on the next frame.

### 3.2 Headless Unit Verification (`internal/ui/ime_dpi_test.go`)
Executed with `CGO_ENABLED=0 go test -v -count=1 -run TestIMEDPI ./internal/ui` (`0.644s`, PASS) and `CGO_ENABLED=1 go test -race -count=1 -run TestIMEDPI ./internal/ui` (`5.092s`, PASS):

| Test Case | Verified Behavior | Result (`-count=1`) |
| :--- | :--- | :---: |
| `TestIMEDPI_ReadModeDisablesTextInputAndSourceTracksCaret` | Read mode disables `TextInputActive`; Source enables IME; caret tracks line start/mid/EOL, >= 3 soft-wrapped rows, CJK preedit (`Compose`), LF-clean `你好` commit (`Type`), and `Ctrl+Z` undo within `<= 1.5 DIP` of `Source Pane + CaretRect()` | **PASS (`0.11s`)** |
| `TestIMEDPI_SourceVerticalScrollUpdatesCaretRect` | Jumping to line `055` (`ScrollY > 0`) and scrolling back via `ScrollToLine(2)` keeps `tt.TextCaret()` inside `Source Pane` bounds within `<= 1.5 DIP` | **PASS (`0.07s`)** |
| `TestIMEDPI_LivePreviewCaretTrackingAnd20PreeditUpdates` | H1 + inline math + display math + Mermaid block offsets shift `Target line` Y vs Source; jumping inside math block unfolds block #2 and tracks caret; 20 consecutive `Compose` steps advance monotonically and commit `"中文测试"` | **PASS (`0.14s`)** |
| `TestIMEDPI_SplitModeCaretTracking` | Split mode restricts active `TextCaret()` inside left `Source Pane` (`< Preview Pane.X`) within `<= 1.5 DIP` | **PASS (`0.02s`)** |
| `TestIMEDPI_ScaleTransitionsPreserveLogicalCaretAndPhysicalPixels` (`Source` & `LivePreview`) | `tt.SetScale(1.0 -> 1.5 -> 2.0 -> 1.0)` resizes physical framebuffer (`1200x800`, `1800x1200`, `2400x1600`) while keeping `Editor Canvas` and `TextCaret()` in invariant logical DIPs | **PASS (`0.29s`)** |

Zero reactive warnings (`Untracked()`, `OwnedWrites()`, `StaticEffects()`) across all tests.

---

## 4. Live Hyprland `fcitx5` Alignment (`zwp_text_input_v3`)

Measured by [`scripts/verify-ime-dpi-hyprland.sh`](../../scripts/verify-ime-dpi-hyprland.sh) using `WAYLAND_DEBUG=1` wire inspection (`zwp_text_input_v3.set_cursor_rectangle`) and `grim` physical-pixel frame diffs (`during - before`) across unoccluded headless outputs:

| Scenario | Monitor / Scale | `set_cursor_rectangle` (DIP) | Rendered Caret (DIP) | Measured `fcitx5` Popup (DIP) | Delta vs Wayland Rect (`dx`, `dy`) | Delta vs Caret (`dx`, `dy`) | Gate (`<= 4.0 px`) |
| :--- | :--- | :--- | :--- | :--- | :---: | :---: | :---: |
| Source (`nihao` -> `你好`) | `HL-100` (`1.0x`, `1440x900`) | `(387, 350, 1, 20)` | `(386.00, 350.00, h=20.00)` | `(387.00, 370.00, 373.0x38.0)` | **`+0.00`, `+0.00`** | `+1.00`, `+0.00` | **PASS** |
| LivePreview (`zhongwen...` -> `你好中文隐喻测试时`) | `HL-100` (`1.0x`, `1440x900`) | `(415, 468, 1, 20)` | `(414.00, 468.00, h=20.00)` | `(415.00, 488.00, 673.0x38.0)` | **`+0.00`, `+0.00`** | `+1.00`, `+0.00` | **PASS** |
| LivePreview (`ceshi` @ `1.5x`) | `HL-150` (`1.5x`, `1800x1080`) | `(513, 467, 1, 20)` | `blink-off` | `(513.33, 486.00, 448.7x39.3)` | **`+0.33`, `-1.00`** | `+0.33`, `-1.00` | **PASS** |
| LivePreview (`gaofen` @ `2.0x`) | `HL-200` (`2.0x`, `2400x1440`) | `(513, 472, 1, 21)` | `(512.00, 472.50, h=20.50)` | `(513.00, 493.00, 353.0x38.0)` | **`+0.00`, `+0.00`** | `+1.00`, `+0.00` | **PASS** |

Additional Wayland protocol trajectory on `HL-100` Source -> LivePreview:
- Source `1.0x`: line 0 col 0 `(296, 70, 1, 20)` -> EOF `(296, 370, 1, 20)` -> `Target line` EOL `(387, 350, 1, 20)`.
- Switching Source -> LivePreview shifted `Target line` EOL downward by `+118 DIP` (`(387, 350)` -> `(415, 468)`) because rendered H1, inline math, display math (`x^2 + y^2 = 1`), and Mermaid diagram cards occupy non-uniform block heights above the trailing paragraph.

---

## 5. Heterogeneous Multi-Monitor DPI Transitions (`1.0x -> 1.5x -> 2.0x -> 1.0x`)

| Step / Monitor | Physical Output & Scale | `wp_fractional_scale_v1` Event | `spmdctl capture` PNG | `editor.canvas` Bounds (DIP) | Layout Total (DIP) | Crop Size (px) | Bright Pixels / Sharp Edges / Mean Edge |
| :--- | :--- | :--- | :---: | :---: | :---: | :---: | :---: |
| 1. `HL-100` (baseline) | `1440x900 @ 1.0x` | `preferred_scale(120)` | `1440x900` | `(240, 70, 980x802)` | `1440x900` | `620x350` | `6071` / `7817` / `118.2` |
| 2. `HL-150` (fractional) | `1800x1080 @ 1.5x` | `preferred_scale(180)` | `1800x1080` | `(240, 70, 740x622)` | `1200x720` | `930x525` | `13137` / `12552` / `116.4` |
| 3. `HL-200` (HiDPI 2x) | `2400x1440 @ 2.0x` | `preferred_scale(240)` | `2400x1440` | `(240, 70, 740x622)` | `1200x720` | `1240x700` | `21223` / `14962` / `113.0` |
| 4. `HL-100` (return 1x) | `1440x900 @ 1.0x` | restored `1.0x` | `1440x900` | `(240, 70, 980x802)` | `1440x900` | `620x350` | `6071` / `7817` / `118.2` |

All 5 checked semantic regions (`workspace.sidebar`, `editor.canvas`, `editor.active_block`, `workspace.outline`, `statusbar.root`) maintained non-empty logical DIP bounds summing to exact viewport geometry (`1440x900` on `HL-100`, `1200x720` on `HL-150`/`HL-200`). When moving from `1440`-wide `HL-100` to `1200`-wide `HL-150`, the long paragraph cleanly soft-wrapped from 2 visual rows to 3 visual rows while `spmdctl capture` re-rasterized GPU surfaces at crisp `1.5x`/`2.0x` device pixels.

---

## 6. 20-Preedit Composition Frame Latency (`MYGO_FRAME_STATS=all`)

Measured across 20 consecutive Pinyin keystrokes (`"zhongwenyinyuceshish"`) in **LivePreview** mode on `HL-100 (1.0x)` (the heaviest interactive view with H1 `LineStyle`, inline/display math SVGs, Mermaid SVG, and reactive `WatchFunc` projection):

- **Captured events/frames:** `preedit_events=40`, `active_frames=20` (dirty/repainted GPU damage frames), `total_frames=40` (including alternating idle settle frames), `gc_frames=0`.
- **Active preedit frame distribution:**
  - `active_min = 0.500 ms`
  - **`active_median = 0.500 ms`** (`<= 8.3 ms` SLA — **16.6x margin**)
  - `active_p95 = 0.600 ms`
  - `active_max = 0.700 ms` (`frame 23`: `layout=0.4`, `paint=0.1`, `present=0.3`)
  - `all_median = 0.350 ms`
- **Comparison against PR-12 trunk baseline:** PR-12 M3 steady-state baseline was `p50 = 0.200–0.300 ms` (`interactive_max = 3.100–3.400 ms`). Live preedit updates in LivePreview add negligible overhead (`+0.2–0.3 ms` vs M3 idle/typing baseline, zero GC pauses, partial single-line GPU damage).

---

## 7. Operational Finding (Pitfall 14): Occluded Output `GdkFrameClock` Pacing

Initial diagnostics in nested Hyprland surfaced an important Wayland behavior: when `spanmd` was initially placed on an occluded workspace inside nested Hyprland, GTK4 suspended tick-callback frame scheduling (`surface` occluded), so programmatic cursor moves or `wtype` events updated internal editor state without running `engine.frame` -> `e.updateTextInput()` -> `gtk_im_context_set_cursor_location()`, leaving `zwp_text_input_v3.set_cursor_rectangle` at its last flushed coordinate.

Once moved to unoccluded virtual headless outputs (`HL-100`, `HL-150`, `HL-200`), GTK4 ran full 60 Hz frame pacing and every caret move, wrap, preedit keystroke, and monitor scale change flushed updated `set_cursor_rectangle` coordinates immediately. Verification scripts requiring live `zwp_text_input_v3` or compositor popup layout MUST run on an exposed output (either an active workspace or headless monitors inside an isolated nested compositor).

---

## 8. Visual Inspection Provenance

All 7 screenshots captured during the passing run (`SPANMD_SHOT_DIR=.../pr13-ime-dpi-shots`) were directly inspected:
1. `ime-source-100-preedit.png`: Source line 14 preedit `ni hao` underlined at blue caret with `fcitx5` popup (`1. 你好 ...`) flush at `(387, 370)`.
2. `ime-livepreview-100-preedit.png`: LivePreview line 14 preedit `zhong wen yin yu ce shi sh` underlined below rendered math/Mermaid blocks with `fcitx5` popup flush at `(415, 488)`.
3. `ime-livepreview-150-preedit.png`: `1800x1080 @ 1.5x` with wrapped line 12 paragraph and `fcitx5` popup (`1. 测试 ...`) aligned under `ce shi`.
4. `ime-livepreview-200-preedit.png`: `2400x1440 @ 2.0x` Retina capture with sharp CJK/math/IME popup (`1. 高分 ...`) aligned under `gao fen`.
5. `dpi-crop-100.png`, `dpi-crop-150.png`, `dpi-crop-200.png`: Heading (`PR-13 IME & HiDPI Live Verification`), inline math (`E = mc^2`, `速度 v = s/t`), display math (`x^2 + y^2 = 1`), and Mermaid flowchart (`Input -> fcitx5`) confirm sharp native vector/glyph rasterization across `1.0x`, `1.5x`, and `2.0x`.

---

## 9. Gate & L3 Regression Verification Summary

| Suite | Result | Key Verbatim Metrics |
| :--- | :---: | :--- |
| `./scripts/check-gates.sh` (`23s`) | **6/6 PASS** | `I7` banned deps = 0; DAG / static `I3`/`I6`/Pitfall checks = PASS; `CGO_ENABLED=0` all 7 packages PASS (`internal/ui 1.526s`); `CGO_ENABLED=1 -race` all 7 packages PASS (`internal/ui 8.422s`); `bin/spanmd` **`17.73 MiB`** (`18,596,103 B`), `bin/spanmd.exe` **`18.53 MiB`** (`19,434,496 B`), `bin/spanmd-darwin-arm64` **`16.63 MiB`** (`17,438,962 B`), `bin/spmdctl` **`3.30 MiB`** (`3,461,280 B`); `archive/rust-gpui/` untouched |
| `./scripts/verify-all-l3.sh` (`30,856 ms`) | **PASS (Option A)** | M1 `steady_n=2 p50=0.700ms max=0.800ms`; M2 `steady_n=18 p50=0.450ms interactive_max=2.200ms max=3.300ms` (0 frames `> 8.3ms`); M3 `steady_n=39 p50=0.100ms interactive_max=1.400ms max=3.900ms` (0 frames `> 8.3ms`); 0 focus steals, 0 leftover windows |

