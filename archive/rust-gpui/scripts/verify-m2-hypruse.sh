#!/usr/bin/env bash
set -euo pipefail

# Enforce isolated background workspace & confined window scope — never steal focus or mouse.
export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export HYPRUSE_JOURNAL=1

RUN_ID="m2-$(date +%s)-$$"
RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp}"
SOCK_PATH="${RUNTIME_DIR}/spanmd-${RUN_ID}.sock"
WORKSPACE_DIR="${RUNTIME_DIR}/spanmd-m2-ws-${RUN_ID}"
SHOT_DIR="${RUNTIME_DIR}/spanmd-m2-shots-${RUN_ID}"
WIN_ADDR=""

cleanup() {
    if [[ -n "${WIN_ADDR}" ]]; then
        hypruse hypr close_window "${WIN_ADDR}" >/dev/null 2>&1 || true
    fi
    rm -rf "${SOCK_PATH}" "${WORKSPACE_DIR}"
}
trap cleanup EXIT

mkdir -p "${WORKSPACE_DIR}/assets" "${WORKSPACE_DIR}/ignored_dir" "${WORKSPACE_DIR}/node_modules/pkg" "${SHOT_DIR}"

# Capture a settled lossless Vulkan frame from a hidden Hyprland workspace.
# First capture delivers wl_callback::Done so GPUI presents the freshly drawn buffer;
# second capture records the settled frame.
capture_settled() {
    local out_path="$1"
    "${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
    hypruse screenshot --window "${WIN_ADDR}" >/dev/null
    sleep 0.25
    hypruse screenshot --lossless --window "${WIN_ADDR}" --out "${out_path}" >/dev/null
    if [[ ! -s "${out_path}" ]]; then
        echo "FAIL: Screenshot missing or empty: ${out_path}" >&2
        exit 1
    fi
}

echo "[1/9] Checking hypruse environment and building spanmd + spmdctl..."
hypruse doctor >/dev/null
cargo build --bins --quiet

APP_BIN="$(realpath target/debug/spanmd)"
CTL_BIN="$(realpath target/debug/spmdctl)"

# Create deterministic PNG assets (blue initial, orange updated) + inline green data URI PNG
python3 - "${WORKSPACE_DIR}/assets/sample.png" "${WORKSPACE_DIR}/assets/sample_updated.png" <<'PY'
import sys, struct, zlib

def make_png(path, r, g, b):
    w, h = 160, 48
    raw = b"".join(b"\x00" + bytes([r, g, b, 255]) * w for _ in range(h))
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
    with open(path, "wb") as f:
        f.write(png)

make_png(sys.argv[1], 45, 125, 235)   # Crisp blue PNG
make_png(sys.argv[2], 235, 130, 45)   # Crisp orange PNG
PY

GREEN_DATA_URI="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAEAAAAAQCAIAAAASs6+QAAAALElEQVR42u3NMQEAAAwCoNm/9HI4eAEE3I6e7i4AAAAAAAAAAAAAAAAAAADgG6yAAQFVx96qAAAAAElFTkSuQmCC"

cat > "${WORKSPACE_DIR}/.gitignore" <<'EOF'
ignored_dir/
*.secret.md
EOF

printf '# Secret\n' > "${WORKSPACE_DIR}/hidden.secret.md"
printf '# Ignored\n' > "${WORKSPACE_DIR}/ignored_dir/skip.md"
printf '# NodeModule\n' > "${WORKSPACE_DIR}/node_modules/pkg/skip.md"

cat > "${WORKSPACE_DIR}/README.md" <<EOF
# SpanMD M2 全面渲染验收[^fn1]

中英文混排测试：**Bold 粗体**、*Italic 斜体*、~~Strikethrough~~、\`inline_code\` 与嵌套数学 **[公式 \$E=mc^2\$](https://example.com)** 及 **\$a^2+b^2=c^2\$**。

## Task List & GFM Table

- [x] 原生 Wayland + Vulkan 渲染（零 WebView）
- [x] Mermaid YAML frontmatter 与 Typst 公式矢量渲染
- [ ] M3 LivePreview 实时编辑

| Feature | Action | Description |
| :--- | :---: | :--- |
| **Viewer** | \`editor.mode.read\` | High-speed Markdown viewer with clean wrapping across columns |
| **Mermaid** | \`LIVE\` | Pure Rust Mermaid diagram pipeline with CJK node labels |

## Code, Math & Mermaid

\`\`\`rust
fn spanmd_greet(name: &str) -> String {
    format!("Hello, {name}!")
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

[![Local Blue PNG](assets/sample.png)](https://example.com) ![Inline Green Data URI](${GREEN_DATA_URI})

[^fn1]: 结构化脚注定义（Structured footnote definition, never leaks to root）.
EOF

cat > "${WORKSPACE_DIR}/second.md" <<'EOF'
# Second Document (第二篇文档)

Multi-tab and split-pane verification document with Mermaid reference.

## Overview

- Tab switching and split pane rendering check.
EOF

echo "[2/9] Launching spanmd on multi-file workspace in background..."
LAUNCH_JSON=$(hypruse launch --json -- "${APP_BIN}" --automation-sock "${SOCK_PATH}" "${WORKSPACE_DIR}")
WIN_ADDR=$(echo "${LAUNCH_JSON}" | jq -r '.result.address // .address // empty')
if [[ -z "${WIN_ADDR}" ]]; then
    echo "FAIL: Could not extract window address from hypruse launch: ${LAUNCH_JSON}" >&2
    exit 1
fi

echo "[3/9] Verifying native Wayland (xwayland == false, class == spanmd)..."
CLIENT_JSON=$(hyprctl clients -j | jq -c --arg addr "${WIN_ADDR}" '.[] | select(.address == $addr)')
IS_XWAYLAND=$(echo "${CLIENT_JSON}" | jq -r '.xwayland')
WIN_CLASS=$(echo "${CLIENT_JSON}" | jq -r '.class')
if [[ "${IS_XWAYLAND}" != "false" || "${WIN_CLASS}" != "spanmd" ]]; then
    echo "FAIL: Expected native Wayland class='spanmd', got xwayland=${IS_XWAYLAND} class=${WIN_CLASS}" >&2
    exit 1
fi

echo "[4/9] Waiting for SPANMD_SOCK + README.md async load & asserting interactive bounds..."
READY=0
for _ in {1..60}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1; then
        READY=1
        break
    fi
    sleep 0.1
done
if [[ "${READY}" -ne 1 ]]; then
    echo "FAIL: spmdctl ping timed out" >&2
    exit 1
fi

LOADED=0
for _ in {1..60}; do
    STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
    if echo "${STATE}" | jq -e '.active_file != null and (.active_file | endswith("README.md")) and .outline_count == 4 and .last_error == null' >/dev/null 2>&1; then
        LOADED=1
        break
    fi
    sleep 0.1
done
if [[ "${LOADED}" -ne 1 ]]; then
    echo "FAIL: README.md did not finish loading: ${STATE:-<empty>}" >&2
    exit 1
fi

# Give background Typst/Mermaid/PNG rendering tasks a moment to complete before capturing
sleep 0.8
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

# Verify all 6 core surfaces + interactive toolbar, tab, sidebar, and outline bounds
ALL_BOUNDS=$("${CTL_BIN}" --sock "${SOCK_PATH}" bounds)
for sid in \
    "workspace.sidebar" "workspace.outline" "tabs.bar" "editor.canvas" \
    "editor.mode_badge" "statusbar.root" "tabs.item.0" \
    "toolbar.toggle_sidebar" "toolbar.open_file" "toolbar.search" \
    "toolbar.toggle_split" "toolbar.toggle_outline" \
    "workspace.sidebar.item.0" "workspace.outline.item.0"; do
    echo "${ALL_BOUNDS}" | jq -e --arg id "${sid}" \
        'any(.[]; .semantic_id == $id and .bounds.width > 0 and .bounds.height > 0)' >/dev/null \
        || { echo "FAIL: Missing or zero bounds for semantic_id '${sid}'" >&2; exit 1; }
done

SHOT_VIEWER="${SHOT_DIR}/m2-viewer.png"
capture_settled "${SHOT_VIEWER}"

echo "[5/9] Verifying real hypruse keyboard input on Ctrl+F search bar (type, BackSpace, Return, Shift+Return, Escape)..."
hypruse keyboard key "ctrl+f" --window "${WIN_ADDR}" >/dev/null
sleep 0.15
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
SEARCH_OPEN_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "${SEARCH_OPEN_STATE}" | jq -e '.search_open == true' >/dev/null \
    || { echo "FAIL: Ctrl+F did not open search bar: ${SEARCH_OPEN_STATE}" >&2; exit 1; }
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "search.bar" | jq -e '.bounds.width > 100 and .bounds.height > 10' >/dev/null

# Send real keystrokes via hypruse keyboard key (works deterministically on background Wayland windows)
for ch in M e r m a i d x; do
    hypruse keyboard key "${ch}" --window "${WIN_ADDR}" >/dev/null
    sleep 0.04
done
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
TYPED_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "After typing 'Mermaidx': $(echo "${TYPED_STATE}" | jq -c '{search_open,search_query,search_match_count,search_active_match}')"
echo "${TYPED_STATE}" | jq -e '(.search_query | ascii_downcase) == "mermaidx" and .search_match_count == 0' >/dev/null \
    || { echo "FAIL: Real keyboard typing did not reach search bar: ${TYPED_STATE}" >&2; exit 1; }

# BackSpace deletes trailing 'x' -> matches live "mermaid" occurrences
hypruse keyboard key "BackSpace" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
BS_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "After BackSpace: $(echo "${BS_STATE}" | jq -c '{search_open,search_query,search_match_count,search_active_match}')"
echo "${BS_STATE}" | jq -e '(.search_query | ascii_downcase) == "mermaid" and .search_match_count >= 2 and .search_active_match == 0' >/dev/null \
    || { echo "FAIL: BackSpace did not update query/matches: ${BS_STATE}" >&2; exit 1; }

# Return advances active match to 1
hypruse keyboard key "Return" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
ENTER_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "After Return: $(echo "${ENTER_STATE}" | jq -c '{search_open,search_query,search_match_count,search_active_match}')"
echo "${ENTER_STATE}" | jq -e '.search_active_match == 1' >/dev/null \
    || { echo "FAIL: Return did not advance active match: ${ENTER_STATE}" >&2; exit 1; }

SHOT_SEARCH="${SHOT_DIR}/m2-search-typed.png"
capture_settled "${SHOT_SEARCH}"

# Shift+Return moves back to 0, then Escape closes search bar cleanly
hypruse keyboard key "shift+Return" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.search_active_match == 0' >/dev/null \
    || { echo "FAIL: Shift+Return did not move to previous match" >&2; exit 1; }

hypruse keyboard key "Escape" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
ESC_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "${ESC_STATE}" | jq -e '.search_open == false and .search_query == ""' >/dev/null \
    || { echo "FAIL: Escape did not close search bar: ${ESC_STATE}" >&2; exit 1; }
if "${CTL_BIN}" --sock "${SOCK_PATH}" bounds "search.bar" >/dev/null 2>&1; then
    echo "FAIL: search.bar bounds were not pruned after Escape" >&2
    exit 1
fi

echo "[6/9] Verifying Ctrl+2 (Source mode), line-accurate outline jump, and Ctrl+1 (Read mode)..."
hypruse keyboard key "ctrl+2" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null

"${CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:2" >/dev/null
SRC_JUMP_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "${SRC_JUMP_STATE}" | jq -e '.editor_mode == "source" and .cursor_line >= 10' >/dev/null \
    || { echo "FAIL: Source mode outline jump failed: ${SRC_JUMP_STATE}" >&2; exit 1; }

hypruse keyboard key "ctrl+1" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read"' >/dev/null

echo "[7/9] Verifying multi-tab open and split pane..."
"${CTL_BIN}" --sock "${SOCK_PATH}" action "file.open:${WORKSPACE_DIR}/second.md" >/dev/null
for _ in {1..40}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.open_tabs | length) == 2' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.open_tabs | length) == 2' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" action "pane.toggle_split" >/dev/null
SHOT_SPLIT="${SHOT_DIR}/m2-split.png"
capture_settled "${SHOT_SPLIT}"

# Unsplit and switch back to README.md for hot-reload check
"${CTL_BIN}" --sock "${SOCK_PATH}" action "pane.toggle_split" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" action "tabs.prev" >/dev/null
sleep 0.1

echo "[8/9] Verifying external disk hot-reload (Markdown + overwritten local PNG)..."
cp "${WORKSPACE_DIR}/assets/sample_updated.png" "${WORKSPACE_DIR}/assets/sample.png"
cat > "${WORKSPACE_DIR}/README.md" <<'EOF'
# SpanMD Hot-Reload Verified (热刷新成功)

External disk modification reloaded automatically with updated orange PNG asset:

![Updated Orange PNG](assets/sample.png)

## Reload Confirmed

- [x] Watcher detected disk change without losing window state
EOF

RELOADED=0
for _ in {1..60}; do
    HR_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
    if echo "${HR_STATE}" | jq -e '.outline_count == 2 and .last_error == null' >/dev/null 2>&1; then
        RELOADED=1
        break
    fi
    sleep 0.1
done
if [[ "${RELOADED}" -ne 1 ]]; then
    echo "FAIL: External hot-reload did not update state: ${HR_STATE:-<empty>}" >&2
    exit 1
fi
sleep 0.4
SHOT_HOTRELOAD="${SHOT_DIR}/m2-hotreload.png"
capture_settled "${SHOT_HOTRELOAD}"

echo "[9/9] All M2 automated black-box gates passed!"
echo "PASS: M2 automated verification succeeded"
echo "SCREENSHOT_M2_VIEWER=${SHOT_VIEWER}"
echo "SCREENSHOT_M2_SEARCH=${SHOT_SEARCH}"
echo "SCREENSHOT_M2_SPLIT=${SHOT_SPLIT}"
echo "SCREENSHOT_M2_HOTRELOAD=${SHOT_HOTRELOAD}"
