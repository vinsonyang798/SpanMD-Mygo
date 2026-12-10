#!/usr/bin/env bash
set -euo pipefail

# Enforce isolated background workspace & confined window scope — never steal focus or mouse.
export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export HYPRUSE_JOURNAL=1

RUN_ID="m1-$(date +%s)-$$"
RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp}"
SOCK_PATH="${RUNTIME_DIR}/spanmd-${RUN_ID}.sock"
FIXTURE_DIR="${RUNTIME_DIR}/spanmd-fixture-${RUN_ID}"
FIXTURE_NAME="m1-fixture.md"
FIXTURE_MD="${FIXTURE_DIR}/${FIXTURE_NAME}"
WIN_ADDR=""

cleanup() {
    if [[ -n "${WIN_ADDR}" ]]; then
        hypruse hypr close_window "${WIN_ADDR}" >/dev/null 2>&1 || true
    fi
    rm -rf "${SOCK_PATH}" "${FIXTURE_DIR}"
}
trap cleanup EXIT

mkdir -p "${FIXTURE_DIR}"

echo "[1/7] Checking hypruse environment and building spanmd + spmdctl..."
hypruse doctor >/dev/null
cargo build --bins --quiet

APP_BIN="$(realpath target/debug/spanmd)"
CTL_BIN="$(realpath target/debug/spmdctl)"

# Generate a deterministic LF fixture document with headings, inline math, and GFM table
printf '# M1 Verification\n\nInline math $E=mc^2$ and GFM table:\n\n| Col A | Col B |\n| --- | --- |\n| ok | 123 |\n' > "${FIXTURE_MD}"

echo "[2/7] Launching spanmd in isolated background workspace via hypruse..."
LAUNCH_JSON=$(hypruse launch --json -- "${APP_BIN}" --automation-sock "${SOCK_PATH}" "${FIXTURE_MD}")
WIN_ADDR=$(echo "${LAUNCH_JSON}" | jq -r '.result.address // .address // empty')
if [[ -z "${WIN_ADDR}" ]]; then
    echo "FAIL: Could not extract window address from hypruse launch: ${LAUNCH_JSON}" >&2
    exit 1
fi

echo "[3/7] Verifying native Wayland client (xwayland == false, class == spanmd)..."
CLIENT_JSON=$(hyprctl clients -j | jq -c --arg addr "${WIN_ADDR}" '.[] | select(.address == $addr)')
IS_XWAYLAND=$(echo "${CLIENT_JSON}" | jq -r '.xwayland')
WIN_CLASS=$(echo "${CLIENT_JSON}" | jq -r '.class')
if [[ "${IS_XWAYLAND}" != "false" ]]; then
    echo "FAIL: Window running under XWayland (xwayland=${IS_XWAYLAND}), violates invariant I1" >&2
    exit 1
fi
if [[ "${WIN_CLASS}" != "spanmd" ]]; then
    echo "FAIL: Expected Wayland app_id/class 'spanmd', got '${WIN_CLASS}'" >&2
    exit 1
fi

echo "[4/7] Waiting for SPANMD_SOCK IPC bridge and asserting fixture AppStateSnapshot..."
READY=0
for _ in {1..50}; do
    if "${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1; then
        READY=1
        break
    fi
    sleep 0.1
done
if [[ "${READY}" -ne 1 ]]; then
    echo "FAIL: spmdctl ping timed out on ${SOCK_PATH}" >&2
    exit 1
fi

# Wait specifically for the CLI fixture (not Welcome.md) to finish async loading
LOADED=0
for _ in {1..50}; do
    INIT_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
    if echo "${INIT_STATE}" | jq -e --arg fname "${FIXTURE_NAME}" \
        '.active_file != null and (.active_file | endswith($fname)) and .line_ending == "LF" and .block_count >= 2' >/dev/null 2>&1; then
        LOADED=1
        break
    fi
    sleep 0.1
done
if [[ "${LOADED}" -ne 1 ]]; then
    echo "FAIL: Fixture '${FIXTURE_NAME}' did not finish loading: ${INIT_STATE:-<empty>}" >&2
    exit 1
fi

BEFORE_SEQ=$(echo "${INIT_STATE}" | jq -r '.frame_seq')
REPAINT_JSON=$("${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint")
AFTER_SEQ=$(echo "${REPAINT_JSON}" | jq -r '.frame_seq')
if (( AFTER_SEQ <= BEFORE_SEQ )); then
    echo "FAIL: window.force_repaint did not increment frame_seq (${BEFORE_SEQ} -> ${AFTER_SEQ})" >&2
    exit 1
fi

INIT_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "Initial state: ${INIT_STATE}"
echo "${INIT_STATE}" | jq -e --arg fname "${FIXTURE_NAME}" \
    '.active_file != null and (.active_file | endswith($fname)) and .line_ending == "LF" and .block_count >= 2 and .frame_seq >= 1' >/dev/null

echo "[5/7] Verifying semantic element bounds (editor.canvas > 100x100)..."
BOUNDS_JSON=$("${CTL_BIN}" --sock "${SOCK_PATH}" bounds editor.canvas)
echo "editor.canvas bounds: ${BOUNDS_JSON}"
echo "${BOUNDS_JSON}" | jq -e '.bounds.width > 100 and .bounds.height > 100' >/dev/null

echo "[6/7] Sending background mode-switch shortcut (Ctrl+Shift+E) via hypruse..."
hypruse keyboard key "ctrl+shift+e" --window "${WIN_ADDR}" >/dev/null
sleep 0.1
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null

NEXT_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "Post-shortcut state: ${NEXT_STATE}"
NEW_MODE=$(echo "${NEXT_STATE}" | jq -r '.editor_mode')
if [[ "${NEW_MODE}" == "read" ]]; then
    echo "FAIL: Ctrl+Shift+E did not switch editor_mode away from 'read'" >&2
    exit 1
fi

echo "[7/7] Capturing settled real GPU-rendered background window screenshot..."
# On hidden Hyprland workspaces, the first window capture delivers `wl_callback::Done` so GPUI
# presents the freshly drawn Vulkan buffer; the second capture records that settled frame.
SHOT_FILE="${RUNTIME_DIR}/spanmd-m1-shot-${RUN_ID}.png"
hypruse screenshot --window "${WIN_ADDR}" >/dev/null
sleep 0.2
hypruse screenshot --lossless --window "${WIN_ADDR}" --out "${SHOT_FILE}" >/dev/null
if [[ ! -s "${SHOT_FILE}" ]]; then
    echo "FAIL: Screenshot file missing or empty: ${SHOT_FILE}" >&2
    exit 1
fi

echo "PASS: M1 automated verification succeeded"
echo "SCREENSHOT_PATH=${SHOT_FILE}"
