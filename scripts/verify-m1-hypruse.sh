#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib-hyprland-l3.sh
source "${SCRIPT_DIR}/lib-hyprland-l3.sh"

l3_init_paths
l3_require_cmds

TMPDIR_M1="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-l3-m1-XXXXXX")"
SHOT_DIR="${SPANMD_SHOT_DIR:-${TMPDIR_M1}/shots}"
SOCK_PATH="${TMPDIR_M1}/spanmd.sock"
LOG_PATH="${TMPDIR_M1}/spanmd.log"
FIXTURE_NAME="m1-fixture.md"
WS_DIR="${TMPDIR_M1}/workspace"
FIXTURE_MD="${WS_DIR}/${FIXTURE_NAME}"

mkdir -p "${SHOT_DIR}" "${WS_DIR}"

L3_WIN_PID=""
L3_WIN_ADDR=""
CLEANED=0

cleanup() {
	if [[ "${CLEANED}" -eq 0 ]]; then
		CLEANED=1
		l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}" || true
	fi
	rm -rf "${TMPDIR_M1}"
}
trap cleanup EXIT

echo "[1/7] Ensuring CGO_ENABLED=0 spanmd + spmdctl binaries..."
l3_ensure_bins

printf '# M1 Verification\n\nInline math $E=mc^2$ and GFM table:\n\n| Col A | Col B |\n| --- | --- |\n| ok | 123 |\n' > "${FIXTURE_MD}"

echo "[2/7] Launching spanmd in isolated background workspace 99..."
l3_launch_spanmd "${SOCK_PATH}" "${FIXTURE_MD}" "${LOG_PATH}"

echo "[3/7] Asserting native Wayland (xwayland == false, class == spanmd) & zero focus steal..."
l3_assert_no_focus_steal

echo "[4/7] Waiting for ${FIXTURE_NAME} async load and verifying window.force_repaint..."
LOADED=0
for _ in {1..60}; do
	INIT_STATE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
	if echo "${INIT_STATE}" | jq -e --arg fname "${FIXTURE_NAME}" \
		'.active_file != null and (.active_file | endswith($fname)) and .line_ending == "LF" and .editor_mode == "read" and .block_count >= 2' >/dev/null 2>&1; then
		LOADED=1
		break
	fi
	sleep 0.05
done
if [[ "${LOADED}" -ne 1 ]]; then
	echo "FAIL [M1]: fixture ${FIXTURE_NAME} did not finish loading: ${INIT_STATE:-<empty>}" >&2
	cat "${LOG_PATH}" >&2 || true
	exit 1
fi

BEFORE_SEQ="$(echo "${INIT_STATE}" | jq -r '.frame_seq')"
REPAINT_JSON="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint")"
AFTER_SEQ="$(echo "${REPAINT_JSON}" | jq -r '.frame_seq')"
if (( AFTER_SEQ <= BEFORE_SEQ )); then
	echo "FAIL [M1]: window.force_repaint did not increment frame_seq (${BEFORE_SEQ} -> ${AFTER_SEQ})" >&2
	exit 1
fi

echo "[5/7] Verifying semantic element bounds (editor.canvas > 100x100) and capturing Read screenshot..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" bounds editor.canvas | jq -e '.bounds.width > 100 and .bounds.height > 100' >/dev/null
SHOT_M1="${SHOT_DIR}/m1-read.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_M1}"

echo "[6/7] Sending background shortcuts (Ctrl+Shift+E -> source, Ctrl+1 -> read)..."
l3_send_key "${L3_WIN_ADDR}" "ctrl+shift+e"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode != "read"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
NEXT_MODE="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -r '.editor_mode')"
if [[ "${NEXT_MODE}" == "read" ]]; then
	echo "FAIL [M1]: Ctrl+Shift+E did not switch editor_mode away from read" >&2
	exit 1
fi

l3_send_key "${L3_WIN_ADDR}" "ctrl+1"
for _ in {1..40}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "read"' >/dev/null

echo "[7/7] Closing spanmd cleanly and auditing MYGO_FRAME_STATS..."
l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}"
CLEANED=1
l3_analyze_frame_stats "${LOG_PATH}" "M1" "8.3" "${SPANMD_FRAME_STATS_OUT:-}" "" "5.0" "20.0"

echo "PASS: M1 automated verification succeeded (shot=${SHOT_M1})"
