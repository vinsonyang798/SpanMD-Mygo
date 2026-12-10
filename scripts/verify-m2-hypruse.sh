#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib-hyprland-l3.sh
source "${SCRIPT_DIR}/lib-hyprland-l3.sh"

l3_init_paths
l3_require_cmds

TMPDIR_M2="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-l3-m2-XXXXXX")"
SHOT_DIR="${SPANMD_SHOT_DIR:-${TMPDIR_M2}/shots}"
WS_DIR="${TMPDIR_M2}/workspace"
SOCK_PATH="${TMPDIR_M2}/spanmd.sock"
LOG_PATH="${TMPDIR_M2}/spanmd.log"
COLD_RANGES="${TMPDIR_M2}/cold-ranges.tsv"
ORANGE_SRC="${TMPDIR_M2}/orange_updated.png"

mkdir -p "${WS_DIR}/assets" "${WS_DIR}/ignored_dir" "${WS_DIR}/node_modules/pkg" "${SHOT_DIR}"

L3_WIN_PID=""
L3_WIN_ADDR=""
CLEANED=0

cleanup() {
	if [[ "${CLEANED}" -eq 0 ]]; then
		CLEANED=1
		l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}" || true
	fi
	rm -rf "${TMPDIR_M2}"
}
trap cleanup EXIT

echo "[1/9] Preparing M2 workspace fixtures and ensuring CGO_ENABLED=0 binaries..."
l3_ensure_bins

GREEN_DATA_URI="$(python3 - "${WS_DIR}/assets/sample.png" "${ORANGE_SRC}" <<'PY'
import base64, struct, sys, zlib

def make_png(w, h, rgba):
    raw = b"".join(b"\x00" + bytes(rgba) * w for _ in range(h))
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")

open(sys.argv[1], "wb").write(make_png(160, 48, [45, 125, 235, 255]))
open(sys.argv[2], "wb").write(make_png(160, 48, [235, 130, 45, 255]))
green = make_png(96, 24, [45, 200, 95, 255])
print("data:image/png;base64," + base64.b64encode(green).decode("ascii"))
PY
)"

cat > "${WS_DIR}/.gitignore" <<'EOF'
ignored_dir/
*.secret.md
EOF

printf '# Secret\n' > "${WS_DIR}/hidden.secret.md"
printf '# Ignored\n' > "${WS_DIR}/ignored_dir/skip.md"
printf '# NodeModule\n' > "${WS_DIR}/node_modules/pkg/skip.md"

cat > "${WS_DIR}/README.md" <<EOF
# SpanMD M2 全面渲染验收[^fn1]

中英文混排测试：**Bold 粗体**、*Italic 斜体*、~~Strikethrough~~、\`inline_code\` 与嵌套数学 \$E=mc^2\$ 及 \$a^2+b^2=c^2\$。

## Task List & GFM Table

- [x] 原生 Wayland + Vulkan 渲染（零 WebView）
- [x] Mermaid YAML frontmatter 与原生公式矢量渲染
- [ ] M3 LivePreview 实时编辑

| Feature | Action | Description |
| :--- | :---: | :--- |
| **Viewer** | \`editor.mode.read\` | High-speed Markdown viewer with clean wrapping across columns |
| **Mermaid** | \`LIVE\` | Pure Go Mermaid diagram pipeline with CJK node labels |

## Code, Math & Mermaid

\`\`\`go
func spanmdGreet(name string) string {
    return "Hello, " + name + "!"
}
\`\`\`

\$\$
\\sum_{i=1}^{n} i = \\frac{n(n+1)}{2}
\$\$

\`\`\`mermaid
---
title: SpanMD Pipeline
---
flowchart LR
    A[Rope 源码] --> B[Mermaid 渲染]
    B --> C[Vulkan 画布]
\`\`\`

## Local & Data URI Images

![Local Blue PNG](assets/sample.png) ![Inline Green Data URI](${GREEN_DATA_URI})

[^fn1]: 结构化脚注定义（Structured footnote definition）。
EOF

cat > "${WS_DIR}/second.md" <<'EOF'
# Second Document (第二篇文档)

Multi-tab and split-pane verification document.

## Overview

- Tab switching and split pane rendering check.
EOF

echo "[2/9] Launching spanmd on M2 workspace silently in background..."
l3_launch_spanmd "${SOCK_PATH}" "${WS_DIR}" "${LOG_PATH}"

echo "[3/9] Asserting native Wayland (xwayland == false, class == spanmd) & zero focus steal..."
l3_assert_no_focus_steal

echo "[4/9] Waiting for README.md async load & asserting 13 Go semantic bounds..."
LOADED=0
for _ in {1..60}; do
	STATE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
	if echo "${STATE}" | jq -e '.active_file != null and (.active_file | endswith("README.md")) and .outline_count == 4 and .last_error == null' >/dev/null 2>&1; then
		LOADED=1
		break
	fi
	sleep 0.05
done
if [[ "${LOADED}" -ne 1 ]]; then
	echo "FAIL [M2]: README.md did not finish loading: ${STATE:-<empty>}" >&2
	cat "${LOG_PATH}" >&2 || true
	exit 1
fi

sleep 0.5
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M2_INIT_END="$(l3_last_logged_frame "${LOG_PATH}")"
if (( M2_INIT_END > 2 )); then
	l3_record_cold_mount_range "${COLD_RANGES}" "m2_cold_initial_read_load" "2" "${M2_INIT_END}"
fi

ALL_BOUNDS="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds)"
for sid in \
	"workspace.sidebar" "workspace.outline" "tabs.bar" "editor.canvas" \
	"editor.mode_badge" "statusbar.root" "tabs.item.0" \
	"toolbar.toggle_sidebar" "toolbar.search" "toolbar.toggle_split" "toolbar.toggle_outline" \
	"workspace.sidebar.item.0" "workspace.outline.item.0"; do
	echo "${ALL_BOUNDS}" | jq -e --arg id "${sid}" \
		'any(.[]; .semantic_id == $id and .bounds.width > 0 and .bounds.height > 0)' >/dev/null \
		|| { echo "FAIL [M2]: missing or zero bounds for semantic_id '${sid}'" >&2; exit 1; }
done

SIDEBAR_COUNT="$(echo "${ALL_BOUNDS}" | jq '[.[] | select(.semantic_id | startswith("workspace.sidebar.item."))] | length')"
if (( SIDEBAR_COUNT > 4 )); then
	echo "FAIL [M2]: ignored files leaked into sidebar (count=${SIDEBAR_COUNT}, expected <=4)" >&2
	exit 1
fi

read -r PV_X0 PV_Y0 PV_X1 PV_Y1 < <(echo "${ALL_BOUNDS}" | jq -r '.[] | select(.semantic_id == "editor.preview_pane") | "\(.bounds.x | floor) \(.bounds.y | floor) \((.bounds.x + .bounds.width) | ceil) \((.bounds.y + .bounds.height) | ceil)"' | head -n1)
SHOT_VIEWER="${SHOT_DIR}/m2-viewer.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_VIEWER}"
read -r M2_W M2_H BLUE_PX GREEN_PX _ _ < <(l3_count_png_colors "${SHOT_VIEWER}" "${PV_X0}" "${PV_Y0}" "${PV_X1}" "${PV_Y1}")
echo "m2-viewer.png (preview_pane ${PV_X0}..${PV_X1}x${PV_Y0}..${PV_Y1}): ${M2_W}x${M2_H} blue_px=${BLUE_PX} green_px=${GREEN_PX}"
if (( BLUE_PX < 500 || GREEN_PX < 200 )); then
	echo "FAIL [M2]: expected blue_px>=500 and green_px>=200 in m2-viewer.png" >&2
	exit 1
fi

echo "[5/9] Verifying drawer toggles (Ctrl+Shift+B/O) and real keyboard SearchBar (Ctrl+F, BackSpace, Return, F3, Shift+F3, Esc)..."
l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+b"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "workspace.sidebar" >/dev/null 2>&1; then
	echo "FAIL [M2]: Ctrl+Shift+B did not close sidebar" >&2
	exit 1
fi
l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+b"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "workspace.sidebar" | jq -e '.bounds.width > 50' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+o"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "workspace.outline" >/dev/null 2>&1; then
	echo "FAIL [M2]: Ctrl+Shift+O did not close outline" >&2
	exit 1
fi
l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+o"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "workspace.outline" | jq -e '.bounds.width > 50' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+f"
sleep 0.15
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_open == true' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "search.bar" | jq -e '.bounds.width > 100 and .bounds.height > 10' >/dev/null

for ch in M e r m a i d x; do
	l3_send_key "${L3_WIN_ADDR}" "${ch}"
	sleep 0.04
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
TYPED_STATE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
echo "After typing 'Mermaidx': $(echo "${TYPED_STATE}" | jq -c '{search_open,search_query,search_match_count,search_active_match}')"
echo "${TYPED_STATE}" | jq -e '(.search_query | ascii_downcase) == "mermaidx" and .search_match_count == 0' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "BackSpace"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
BS_STATE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
echo "After BackSpace: $(echo "${BS_STATE}" | jq -c '{search_open,search_query,search_match_count,search_active_match}')"
echo "${BS_STATE}" | jq -e '(.search_query | ascii_downcase) == "mermaid" and .search_match_count >= 2 and .search_active_match == 0' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "Return"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_active_match == 1' >/dev/null

SHOT_SEARCH="${SHOT_DIR}/m2-search-typed.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_SEARCH}"

l3_send_key "${L3_WIN_ADDR}" "shift+Return"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_active_match == 0' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "F3"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_active_match == 1' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "shift+F3"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_active_match == 0' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "Escape"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_open == false and .search_query == ""' >/dev/null
if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "search.bar" >/dev/null 2>&1; then
	echo "FAIL [M2]: search.bar bounds not pruned after Escape" >&2
	exit 1
fi

echo "[6/9] Verifying Ctrl+2 (Source), outline.jump:2, and Ctrl+1 (Read)..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M2_SRC_START="$(l3_last_logged_frame "${LOG_PATH}")"
l3_send_key "${L3_WIN_ADDR}" "ctrl+2"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M2_SRC_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m2_cold_source_mount" "${M2_SRC_START}" "${M2_SRC_END}"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:2" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source" and .cursor_line >= 10' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+1"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read"' >/dev/null

echo "[7/9] Verifying multi-tab open and split pane..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M2_TAB_START="$(l3_last_logged_frame "${LOG_PATH}")"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "file.open:${WS_DIR}/second.md" >/dev/null
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.open_tabs | length) == 2' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.open_tabs | length) == 2' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "pane.toggle_split" >/dev/null
SHOT_SPLIT="${SHOT_DIR}/m2-split.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_SPLIT}"
sleep 0.05
M2_TAB_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m2_cold_second_tab_split" "${M2_TAB_START}" "${M2_TAB_END}"

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "pane.toggle_split" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "tabs.prev" >/dev/null
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file | endswith("README.md")' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done

echo "[8/9] Verifying external disk hot-reload (Markdown + overwritten local PNG)..."
cp "${ORANGE_SRC}" "${WS_DIR}/assets/sample.png"
cat > "${WS_DIR}/README.md" <<'EOF'
# SpanMD Hot-Reload Verified (热刷新成功)

External disk modification reloaded automatically with updated orange PNG asset:

![Updated Orange PNG](assets/sample.png)

## Reload Confirmed

- [x] Watcher detected disk change without losing window state
EOF

RELOADED=0
for _ in {1..60}; do
	HR_STATE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
	if echo "${HR_STATE}" | jq -e '.outline_count == 2 and .last_error == null' >/dev/null 2>&1; then
		RELOADED=1
		break
	fi
	sleep 0.1
done
if [[ "${RELOADED}" -ne 1 ]]; then
	echo "FAIL [M2]: external hot-reload did not update state: ${HR_STATE:-<empty>}" >&2
	exit 1
fi
sleep 0.4
read -r HR_X0 HR_Y0 HR_X1 HR_Y1 < <("${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview_pane" | jq -r '"\(.bounds.x | floor) \(.bounds.y | floor) \((.bounds.x + .bounds.width) | ceil) \((.bounds.y + .bounds.height) | ceil)"')
SHOT_HOTRELOAD="${SHOT_DIR}/m2-hotreload.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_HOTRELOAD}"
read -r HR_W HR_H HR_BLUE _ HR_ORANGE _ < <(l3_count_png_colors "${SHOT_HOTRELOAD}" "${HR_X0}" "${HR_Y0}" "${HR_X1}" "${HR_Y1}")
echo "m2-hotreload.png (preview_pane ${HR_X0}..${HR_X1}x${HR_Y0}..${HR_Y1}): ${HR_W}x${HR_H} blue_px=${HR_BLUE} orange_px=${HR_ORANGE}"
if (( HR_BLUE != 0 || HR_ORANGE < 500 )); then
	echo "FAIL [M2]: expected blue_px=0 and orange_px>=500 after hot-reload, got blue=${HR_BLUE} orange=${HR_ORANGE}" >&2
	exit 1
fi

echo "[9/9] Closing spanmd cleanly and auditing MYGO_FRAME_STATS..."
l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}"
CLEANED=1
l3_analyze_frame_stats "${LOG_PATH}" "M2" "8.3" "${SPANMD_FRAME_STATS_OUT:-}" "${COLD_RANGES}" "5.0" "20.0"

echo "PASS: M2 automated verification succeeded (shots in ${SHOT_DIR})"
