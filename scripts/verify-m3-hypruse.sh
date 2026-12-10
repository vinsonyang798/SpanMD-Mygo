#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib-hyprland-l3.sh
source "${SCRIPT_DIR}/lib-hyprland-l3.sh"

l3_init_paths
l3_require_cmds

TMPDIR_M3="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-l3-m3-XXXXXX")"
SHOT_DIR="${SPANMD_SHOT_DIR:-${TMPDIR_M3}/shots}"
WS_DIR="${TMPDIR_M3}/workspace"
SOCK_PATH="${TMPDIR_M3}/spanmd.sock"
LOG_PATH="${TMPDIR_M3}/spanmd.log"
COLD_RANGES="${TMPDIR_M3}/cold-ranges.tsv"

mkdir -p "${WS_DIR}" "${SHOT_DIR}"

L3_WIN_PID=""
L3_WIN_ADDR=""
CLEANED=0

cleanup() {
	if [[ "${CLEANED}" -eq 0 ]]; then
		CLEANED=1
		l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}" || true
	fi
	rm -rf "${TMPDIR_M3}"
}
trap cleanup EXIT

echo "[1/10] Preparing M3 LF + CRLF fixtures and ensuring CGO_ENABLED=0 binaries..."
l3_ensure_bins

printf '# SpanMD M3 编辑器验收\n\nAlpha target line.\n\n## Second Section\n\nUntouched {{custom_directive}} syntax.\n' > "${WS_DIR}/lf-doc.md"
printf '# CRLF Fidelity Doc\r\n\r\nEditable line here.\r\n\r\nUntouched CRLF {{directive}} line.\r\n' > "${WS_DIR}/crlf-doc.md"

echo "[2/10] Launching spanmd on lf-doc.md silently in background..."
l3_launch_spanmd "${SOCK_PATH}" "${WS_DIR}/lf-doc.md" "${LOG_PATH}"

echo "[3/10] Asserting native Wayland (xwayland == false, class == spanmd) & waiting for load..."
l3_assert_no_focus_steal
for _ in {1..60}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file != null and (.active_file | endswith("lf-doc.md")) and .line_ending == "LF"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.active_file | endswith("lf-doc.md")) and .line_ending == "LF"' >/dev/null

echo "[4/10] Verifying Read-mode mutation guard & Source mode (Ctrl+2): typing, Ctrl+B, Undo/Redo, Ctrl+S..."
if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert:blocked" >/dev/null 2>&1; then
	echo "FAIL [M3]: Read mode did not reject mutating IPC action editor.insert:blocked" >&2
	exit 1
fi
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read" and .dirty == false' >/dev/null

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SRC_START="$(l3_last_logged_frame "${LOG_PATH}")"
l3_send_key "${L3_WIN_ADDR}" "ctrl+2"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.source_pane" | jq -e '.bounds.width > 100 and .bounds.height > 100' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SRC_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m3_cold_source_mount" "${M3_SRC_START}" "${M3_SRC_END}"

read -r LINE2_END TARGET_START TARGET_END < <(python3 - "${WS_DIR}/lf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
t_start = raw.index(b"target")
t_end = t_start + len(b"target")
l2_end = raw.index(b"line.") + len(b"line.")
print(l2_end, t_start, t_end)
PY
)

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:${LINE2_END}" >/dev/null
for k in space O K; do
	l3_send_key "${L3_WIN_ADDR}" "${k}"
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.select_range:${TARGET_START}:${TARGET_END}" >/dev/null
l3_send_key "${L3_WIN_ADDR}" "ctrl+b"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == true and .can_undo == true and (.window_title | contains("*"))' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+z"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.can_redo == true' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+z"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+s"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false and (.window_title | contains("*") | not)' >/dev/null

python3 - "${WS_DIR}/lf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
assert b"\r\n" not in raw, f"LF file corrupted with CRLF: {raw!r}"
assert b"Alpha **target** line. OK\n" in raw, f"Expected edited line in LF doc: {raw!r}"
assert b"Untouched {{custom_directive}} syntax.\n" in raw, f"Untouched line altered: {raw!r}"
PY

SHOT_SOURCE="${SHOT_DIR}/m3-source-edited.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_SOURCE}"

echo "[5/10] Testing Split mode (Ctrl+3): bidirectional sync, block bounds, & CJK IME preedit/commit..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SPL_START="$(l3_last_logged_frame "${LOG_PATH}")"
l3_send_key "${L3_WIN_ADDR}" "ctrl+3"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SPL_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m3_cold_split_mount" "${M3_SPL_START}" "${M3_SPL_END}"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.source_pane" | jq -e '.bounds.width > 100' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview_pane" | jq -e '.bounds.width > 100' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview.block.0" | jq -e '.bounds.width > 50 and .bounds.height > 10' >/dev/null

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.activate_block:2" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.preview_sync_block == 2 and .cursor_line >= 4' >/dev/null

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.ime_preedit:实时同步" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.ime_marked_text == "实时同步"' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.ime_commit:实时同步 " >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.ime_marked_text == null and .dirty == true' >/dev/null

SHOT_SPLIT="${SHOT_DIR}/m3-split-sync.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_SPLIT}"

echo "[6/10] Testing LivePreview mode (Ctrl+4): active_block, End+Return blank line, & Up block stepping..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_LP_START="$(l3_last_logged_frame "${LOG_PATH}")"
l3_send_key "${L3_WIN_ADDR}" "ctrl+4"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "live_preview"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_LP_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m3_cold_live_preview_mount" "${M3_LP_START}" "${M3_LP_END}"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "live_preview" and .active_block_index == 2' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.active_block" | jq -e '.bounds.width > 100 and .bounds.height > 20' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.preview.block.0" | jq -e '.bounds.width > 50 and .bounds.height > 10' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "End"
sleep 0.06
LINE_BEFORE_ENTER="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -r '.cursor_line')"
l3_send_key "${L3_WIN_ADDR}" "Return"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e --argjson prev "${LINE_BEFORE_ENTER}" '.cursor_line == ($prev + 1)' >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds "editor.active_block" | jq -e '.bounds.width > 100 and .bounds.height > 20' >/dev/null

l3_send_key "${L3_WIN_ADDR}" "ctrl+z"
sleep 0.08
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

l3_send_key "${L3_WIN_ADDR}" "Up"
sleep 0.1
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_block_index == 1 and .dirty == true' >/dev/null

SHOT_LIVE="${SHOT_DIR}/m3-live-preview.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_LIVE}"

echo "[7/10] Testing non-destructive hot-reload protection on dirty buffer..."
printf '# External Disk Write\n\nShould not clobber dirty buffer.\n' > "${WS_DIR}/lf-doc.md"
for _ in {1..50}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.last_error | tostring | contains("unsaved changes"))' >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == true and .can_undo == true and (.last_error | tostring | contains("unsaved changes"))' >/dev/null

echo "[8/10] Testing image paste pipeline (editor.paste_image_b64 -> ./assets/*.png + Split preview)..."
TEAL_PNG="${TMPDIR_M3}/teal.png"
TEAL_B64="$(python3 - "${TEAL_PNG}" <<'PY'
import base64, struct, sys, zlib
w, h = 160, 48
raw = b"".join(b"\x00" + bytes([35, 195, 175, 255]) * w for _ in range(h))
def chunk(tag, data):
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
open(sys.argv[1], "wb").write(png)
print(base64.b64encode(png).decode("ascii"))
PY
)"

"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SPL2_START="$(l3_last_logged_frame "${LOG_PATH}")"
l3_send_key "${L3_WIN_ADDR}" "ctrl+3"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_SPL2_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m3_cold_split_remount" "${M3_SPL2_START}" "${M3_SPL2_END}"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:999999" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert: " >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.paste_image_b64:${TEAL_B64}" | jq -e '.kind == "image_png" and .changed == true' >/dev/null

PASTED_FILE=""
for _ in {1..50}; do
	PASTED_FILE="$(ls "${WS_DIR}/assets/"paste-*.png 2>/dev/null | head -n1 || true)"
	if [[ -n "${PASTED_FILE}" ]]; then
		break
	fi
	sleep 0.05
done
if [[ -z "${PASTED_FILE}" ]] || ! cmp -s "${PASTED_FILE}" "${TEAL_PNG}"; then
	echo "FAIL [M3]: pasted PNG missing or mismatched in ${WS_DIR}/assets/" >&2
	exit 1
fi
sleep 0.4
SHOT_PASTE="${SHOT_DIR}/m3-image-paste.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_PASTE}"
read -r P_W P_H _ _ _ TEAL_PX < <(l3_count_png_colors "${SHOT_PASTE}")
echo "m3-image-paste.png: ${P_W}x${P_H} teal_px=${TEAL_PX}"
if (( TEAL_PX < 500 )); then
	echo "FAIL [M3]: expected teal_px>=500 in m3-image-paste.png, got ${TEAL_PX}" >&2
	exit 1
fi

echo "[9/10] Testing CRLF line-ending preservation on edit + Ctrl+S..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_CRLF_START="$(l3_last_logged_frame "${LOG_PATH}")"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "file.open:${WS_DIR}/crlf-doc.md" >/dev/null
for _ in {1..50}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.active_file | endswith("crlf-doc.md")) and .line_ending == "CRLF"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.active_file | endswith("crlf-doc.md")) and .line_ending == "CRLF"' >/dev/null

read -r EDIT_START EDIT_END < <(python3 - "${WS_DIR}/crlf-doc.md" <<'PY'
import sys
# editor.Buffer normalizes line endings to LF internally and restores CRLF on save.
raw = open(sys.argv[1], "rb").read().replace(b"\r\n", b"\n")
s = raw.index(b"Editable")
print(s, s + len(b"Editable"))
PY
)
l3_send_key "${L3_WIN_ADDR}" "ctrl+2"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "source"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
M3_CRLF_END="$(l3_last_logged_frame "${LOG_PATH}")"
l3_record_cold_mount_range "${COLD_RANGES}" "m3_cold_crlf_tab_open" "${M3_CRLF_START}" "${M3_CRLF_END}"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.select_range:${EDIT_START}:${EDIT_END}" >/dev/null
l3_send_key "${L3_WIN_ADDR}" "ctrl+b"
sleep 0.1
l3_send_key "${L3_WIN_ADDR}" "ctrl+s"
for _ in {1..50}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null

python3 - "${WS_DIR}/crlf-doc.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
assert b"\r\n" in raw, f"Expected CRLF endings: {raw!r}"
stripped = raw.replace(b"\r\n", b"")
assert b"\n" not in stripped, f"Found bare LF inside CRLF file: {raw!r}"
assert b"**Editable** line here.\r\n" in raw, f"Expected bold edit in CRLF file: {raw!r}"
assert b"Untouched CRLF {{directive}} line.\r\n" in raw, f"Untouched CRLF line altered: {raw!r}"
PY

echo "[10/10] Closing spanmd cleanly and auditing MYGO_FRAME_STATS..."
l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}"
CLEANED=1
l3_analyze_frame_stats "${LOG_PATH}" "M3" "8.3" "${SPANMD_FRAME_STATS_OUT:-}" "${COLD_RANGES}" "5.0" "20.0"

echo "PASS: M3 automated verification succeeded (shots in ${SHOT_DIR})"
