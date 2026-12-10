#!/usr/bin/env bash
set -euo pipefail

# Enforce isolated background workspace & confined window scope — never steal focus or mouse.
export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export HYPRUSE_JOURNAL=1

RUN_ID="m3-$(date +%s)-$$"
RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp}"
SOCK_PATH="${RUNTIME_DIR}/spanmd-${RUN_ID}.sock"
WORKSPACE_DIR="${RUNTIME_DIR}/spanmd-m3-ws-${RUN_ID}"
SHOT_DIR="${RUNTIME_DIR}/spanmd-m3-shots-${RUN_ID}"
WIN_ADDR=""

cleanup() {
    if [[ -n "${WIN_ADDR}" ]]; then
        hypruse hypr close_window "${WIN_ADDR}" >/dev/null 2>&1 || true
    fi
    rm -rf "${SOCK_PATH}" "${WORKSPACE_DIR}"
}
trap cleanup EXIT

mkdir -p "${WORKSPACE_DIR}" "${SHOT_DIR}"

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

echo "[1/10] Checking hypruse environment and building spanmd + spmdctl..."
hypruse doctor >/dev/null
cargo build --bins --quiet

APP_BIN="$(realpath target/debug/spanmd)"
CTL_BIN="$(realpath target/debug/spmdctl)"

# Create LF fixture & CRLF fixture with custom untouched syntax
printf '# SpanMD M3 编辑器验收\n\nAlpha target line.\n\n## Second Section\n\nUntouched {{custom_directive}} syntax.\n' > "${WORKSPACE_DIR}/lf-doc.md"
printf '# CRLF Fidelity Doc\r\n\r\nEditable line here.\r\n\r\nUntouched CRLF {{directive}} line.\r\n' > "${WORKSPACE_DIR}/crlf-doc.md"

echo "[2/10] Launching spanmd on LF fixture in isolated background workspace..."
LAUNCH_JSON=$(hypruse launch --json -- "${APP_BIN}" --automation-sock "${SOCK_PATH}" "${WORKSPACE_DIR}/lf-doc.md")
WIN_ADDR=$(echo "${LAUNCH_JSON}" | jq -r '.result.address // .address // empty')
if [[ -z "${WIN_ADDR}" ]]; then
    echo "FAIL: Could not extract window address from hypruse launch: ${LAUNCH_JSON}" >&2
    exit 1
fi

echo "[3/10] Verifying native Wayland (xwayland == false, class == spanmd)..."
CLIENT_JSON=$(hyprctl clients -j | jq -c --arg addr "${WIN_ADDR}" '.[] | select(.address == $addr)')
IS_XWAYLAND=$(echo "${CLIENT_JSON}" | jq -r '.xwayland')
WIN_CLASS=$(echo "${CLIENT_JSON}" | jq -r '.class')
if [[ "${IS_XWAYLAND}" != "false" || "${WIN_CLASS}" != "spanmd" ]]; then
    echo "FAIL: Expected native Wayland class='spanmd', got xwayland=${IS_XWAYLAND} class=${WIN_CLASS}" >&2
    exit 1
fi

for _ in {1..60}; do
    "${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1 && break
    sleep 0.1
done
for _ in {1..60}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file != null and (.active_file | endswith("lf-doc.md")) and .line_ending == "LF"' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done

echo "[4/10] Verifying Read-mode IPC mutation guard, then Source mode (Ctrl+2): typing, Ctrl+B, Undo/Redo, Ctrl+S..."
if "${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert:blocked" >/dev/null 2>&1; then
    echo "FAIL: Expected Read mode to reject mutating IPC action editor.insert:blocked" >&2
    exit 1
fi
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read" and .dirty == false' >/dev/null

hypruse keyboard key "ctrl+2" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.source_pane" | jq -e '.bounds.width > 100 and .bounds.height > 100' >/dev/null

# Compute exact UTF-8 byte offsets in lf-doc.md dynamically (handles multi-byte CJK header)
read -r LINE2_END TARGET_START TARGET_END < <(python3 - "${WORKSPACE_DIR}/lf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
t_start = raw.index(b"target")
t_end = t_start + len(b"target")
l2_end = raw.index(b"line.") + len(b"line.")
print(l2_end, t_start, t_end)
PY
)

# Place cursor at end of line 2 ("Alpha target line.") and type " OK" via real hypruse keyboard keys
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:${LINE2_END}" >/dev/null
for k in space O K; do
    hypruse keyboard key "${k}" --window "${WIN_ADDR}" >/dev/null
    sleep 0.05
done
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

# Select "target" and bold via real Ctrl+B
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.select_range:${TARGET_START}:${TARGET_END}" >/dev/null
hypruse keyboard key "ctrl+b" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == true and .can_undo == true and (.window_title | contains("*"))' >/dev/null

# Test Undo (Ctrl+Z) then Redo (Ctrl+Shift+Z)
hypruse keyboard key "ctrl+z" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.can_redo == true' >/dev/null

hypruse keyboard key "ctrl+shift+z" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

# Save via Ctrl+S and verify LF + untouched syntax byte fidelity on disk
hypruse keyboard key "ctrl+s" --window "${WIN_ADDR}" >/dev/null
for _ in {1..40}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false and (.window_title | contains("*") | not)' >/dev/null

python3 - "${WORKSPACE_DIR}/lf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
assert b"\r\n" not in raw, f"LF file corrupted with CRLF: {raw!r}"
assert b"Alpha **target** line. OK\n" in raw, f"Expected edited line in LF doc: {raw!r}"
assert b"Untouched {{custom_directive}} syntax.\n" in raw, f"Untouched line altered: {raw!r}"
PY

SHOT_SOURCE="${SHOT_DIR}/m3-source-edited.png"
capture_settled "${SHOT_SOURCE}"

echo "[5/10] Testing Split mode (Ctrl+3): live bidirectional sync, per-block bounds & CJK IME preedit/commit..."
hypruse keyboard key "ctrl+3" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.source_pane" | jq -e '.bounds.width > 100' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview_pane" | jq -e '.bounds.width > 100' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview.block.0" | jq -e '.bounds.width > 50 and .bounds.height > 10' >/dev/null

# Activate block 2 from preview side -> syncs source cursor to line 4+
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.activate_block:2" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.preview_sync_block == 2 and .cursor_line >= 4' >/dev/null

# Exercise CJK IME preedit + commit on live Split surface
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.ime_preedit:实时同步" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.ime_marked_text == "实时同步"' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.ime_commit:实时同步 " >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.ime_marked_text == null' >/dev/null

SHOT_SPLIT="${SHOT_DIR}/m3-split-sync.png"
capture_settled "${SHOT_SPLIT}"

echo "[6/10] Testing LivePreview mode (Ctrl+4): active-block expansion, Enter blank line & Up/Down block stepping..."
hypruse keyboard key "ctrl+4" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "live_preview" and .active_block_index == 2' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.active_block" | jq -e '.bounds.width > 100 and .bounds.height > 20' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview.block.0" | jq -e '.bounds.width > 50 and .bounds.height > 10' >/dev/null

# Press End then Return inside active block -> caret moves onto newly created blank line and active block stays mounted
hypruse keyboard key "End" --window "${WIN_ADDR}" >/dev/null
sleep 0.06
LINE_BEFORE_ENTER=$("${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -r '.cursor_line')
hypruse keyboard key "Return" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e --argjson prev "${LINE_BEFORE_ENTER}" '.cursor_line == ($prev + 1)' >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.active_block" | jq -e '.bounds.width > 100 and .bounds.height > 20' >/dev/null
# Undo the newline so block stepping tests clean block 2 -> block 1
hypruse keyboard key "ctrl+z" --window "${WIN_ADDR}" >/dev/null
sleep 0.08
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

# Step up via real Up key -> folds block 2 and expands block 1
hypruse keyboard key "Up" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_block_index == 1' >/dev/null

SHOT_LIVE="${SHOT_DIR}/m3-live-preview.png"
capture_settled "${SHOT_LIVE}"

echo "[7/10] Testing non-destructive hot-reload protection on dirty buffer..."
# lf-doc.md currently has unsaved IME commit ("dirty == true"); externally modify disk file and confirm buffer is NOT clobbered
printf '# External Disk Write\n\nShould not clobber dirty buffer.\n' > "${WORKSPACE_DIR}/lf-doc.md"
for _ in {1..40}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.last_error != null' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == true and .can_undo == true and (.last_error | tostring | contains("unsaved changes"))' >/dev/null

echo "[8/10] Testing clipboard image paste pipeline (./assets/*.png creation + live GPU render)..."
# Generate a crisp 160x48 teal PNG encoded as base64
TEAL_B64=$(python3 - <<'PY'
import base64, struct, zlib
w, h = 160, 48
raw = b"".join(b"\x00" + bytes([35, 195, 175, 255]) * w for _ in range(h))
def chunk(tag, data):
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
print(base64.b64encode(png).decode("ascii"))
PY
)

hypruse keyboard key "ctrl+3" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert: " >/dev/null
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.paste_image_b64:${TEAL_B64}" >/dev/null

PASTED_FILE=""
for _ in {1..50}; do
    PASTED_FILE=$(ls "${WORKSPACE_DIR}/assets/"paste-*.png 2>/dev/null | head -n 1 || true)
    if [[ -n "${PASTED_FILE}" ]]; then
        break
    fi
    sleep 0.1
done
if [[ -z "${PASTED_FILE}" || ! -s "${PASTED_FILE}" ]]; then
    echo "FAIL: Pasted PNG file was not created in ${WORKSPACE_DIR}/assets/" >&2
    exit 1
fi
sleep 0.4
SHOT_PASTE="${SHOT_DIR}/m3-image-paste.png"
capture_settled "${SHOT_PASTE}"

echo "[9/10] Testing CRLF line-ending preservation on edit + Ctrl+S..."
"${CTL_BIN}" --sock "${SOCK_PATH}" action "file.open:${WORKSPACE_DIR}/crlf-doc.md" >/dev/null
for _ in {1..50}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.active_file | endswith("crlf-doc.md")) and .line_ending == "CRLF"' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done
read -r EDIT_START EDIT_END < <(python3 - "${WORKSPACE_DIR}/crlf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
s = raw.index(b"Editable")
print(s, s + len(b"Editable"))
PY
)
hypruse keyboard key "ctrl+2" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.select_range:${EDIT_START}:${EDIT_END}" >/dev/null
hypruse keyboard key "ctrl+b" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
hypruse keyboard key "ctrl+s" --window "${WIN_ADDR}" >/dev/null
for _ in {1..50}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null 2>&1; then
        break
    fi
    sleep 0.1
done

python3 - "${WORKSPACE_DIR}/crlf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
assert b"\r\n" in raw, f"Expected CRLF endings: {raw!r}"
stripped = raw.replace(b"\r\n", b"")
assert b"\n" not in stripped, f"Found bare LF inside CRLF file: {raw!r}"
assert b"**Editable** line here.\r\n" in raw, f"Expected bold edit in CRLF file: {raw!r}"
assert b"Untouched CRLF {{directive}} line.\r\n" in raw, f"Untouched CRLF line altered: {raw!r}"
PY

echo "[10/10] All M3 automated black-box gates passed!"
echo "PASS: M3 automated verification succeeded"
echo "SCREENSHOT_M3_SOURCE=${SHOT_SOURCE}"
echo "SCREENSHOT_M3_SPLIT=${SHOT_SPLIT}"
echo "SCREENSHOT_M3_LIVE=${SHOT_LIVE}"
echo "SCREENSHOT_M3_PASTE=${SHOT_PASTE}"
