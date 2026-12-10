#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

RUN_PERF=0
if [[ "${1:-}" == "--perf" ]]; then
	RUN_PERF=1
elif [[ -n "${1:-}" ]]; then
	echo "usage: $0 [--perf]" >&2
	exit 2
fi

TMPDIR_LIVE="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-pr07-XXXXXX")"
SOCK_PATH="${TMPDIR_LIVE}/spanmd-live.sock"
HELPER_BIN="${TMPDIR_LIVE}/spmd-bridge-helper"
HELPER_LOG="${TMPDIR_LIVE}/helper.log"
OUT_PNG="${TMPDIR_LIVE}/capture.png"
MISSING_ERR="${TMPDIR_LIVE}/missing.err"
CTL_BIN="${ROOT_DIR}/bin/spmdctl"
HELPER_PID=""

cleanup() {
	if [[ -n "${HELPER_PID}" ]] && kill -0 "${HELPER_PID}" 2>/dev/null; then
		kill -TERM "${HELPER_PID}" 2>/dev/null || true
		wait "${HELPER_PID}" 2>/dev/null || true
	fi
	rm -rf "${TMPDIR_LIVE}"
}
trap cleanup EXIT

echo "[1/7] Building spmdctl and automation live helper (CGO_ENABLED=0)..."
mkdir -p "${ROOT_DIR}/bin"
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${CTL_BIN}" ./cmd/spmdctl
CGO_ENABLED=0 go test -c -o "${HELPER_BIN}" ./internal/automation

echo "[2/7] Starting live Bridge + mock MYGO_AUTOMATION server on ${SOCK_PATH}..."
SPANMD_RUN_LIVE_BRIDGE_HELPER=1 SPANMD_SOCK="${SOCK_PATH}" \
	"${HELPER_BIN}" -test.run='^TestLiveBridgeHelper$' >"${HELPER_LOG}" 2>&1 &
HELPER_PID=$!

READY=0
for _ in {1..50}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1; then
		READY=1
		break
	fi
	if ! kill -0 "${HELPER_PID}" 2>/dev/null; then
		echo "FAIL: live helper exited early:" >&2
		cat "${HELPER_LOG}" >&2
		exit 1
	fi
	sleep 0.1
done
if [[ "${READY}" -ne 1 ]]; then
	echo "FAIL: timed out waiting for spmdctl ping on ${SOCK_PATH}" >&2
	cat "${HELPER_LOG}" >&2
	exit 1
fi

echo "[3/7] Verifying spmdctl ping (CLI flag & SPANMD_SOCK env fallback)..."
"${CTL_BIN}" --sock "${SOCK_PATH}" ping | jq -e '.pong == true and .protocol_version == 1' >/dev/null
SPANMD_SOCK="${SOCK_PATH}" "${CTL_BIN}" ping | jq -e '.pong == true' >/dev/null

echo "[4/7] Verifying spmdctl state schema against 23-key Golden Oracle..."
STATE_JSON="$("${CTL_BIN}" --sock "${SOCK_PATH}" state)"
echo "${STATE_JSON}" | jq -e '
	(keys | length) == 23 and
	has("window_title") and has("active_file") and has("line_ending") and
	has("editor_mode") and has("cursor_line") and has("cursor_col") and
	has("block_count") and has("dirty") and has("frame_seq") and
	has("last_error") and has("open_tabs") and has("outline_count") and
	has("scroll_offset_y") and has("search_open") and has("search_query") and
	has("search_match_count") and has("search_active_match") and has("selection_len") and
	has("can_undo") and has("can_redo") and has("active_block_index") and
	has("ime_marked_text") and has("preview_sync_block") and
	.window_title == "README.md [Read] - SpanMD" and
	.active_file == "/workspace/README.md" and
	.line_ending == "LF" and
	.editor_mode == "read" and
	(.open_tabs | length) == 1 and
	.block_count == 12
' >/dev/null

echo "[5/7] Verifying spmdctl bounds (--sock after subcommand & missing-id failure)..."
ALL_BOUNDS="$("${CTL_BIN}" --sock "${SOCK_PATH}" bounds)"
echo "${ALL_BOUNDS}" | jq -e '
	length >= 5 and
	(map(.semantic_id) == (map(.semantic_id) | sort)) and
	any(.semantic_id == "editor.canvas") and
	any(.semantic_id == "statusbar.root")
' >/dev/null

"${CTL_BIN}" bounds editor.canvas --sock "${SOCK_PATH}" | jq -e '
	.semantic_id == "editor.canvas" and
	.bounds.width == 1040 and
	.bounds.height == 736
' >/dev/null

if "${CTL_BIN}" --sock "${SOCK_PATH}" bounds missing.id >/dev/null 2>"${MISSING_ERR}"; then
	echo "FAIL: expected non-zero exit for bounds missing.id" >&2
	exit 1
fi
if ! grep -q "missing.id" "${MISSING_ERR}"; then
	echo "FAIL: expected missing.id in error output, got:" >&2
	cat "${MISSING_ERR}" >&2
	exit 1
fi

echo "[6/7] Verifying action window.force_repaint and capture PNG..."
BEFORE_SEQ="$(echo "${STATE_JSON}" | jq -r '.frame_seq')"
REPAINT_JSON="$("${CTL_BIN}" --sock "${SOCK_PATH}" action window.force_repaint)"
AFTER_SEQ="$(echo "${REPAINT_JSON}" | jq -r '.frame_seq')"
echo "${REPAINT_JSON}" | jq -e '.settled == true' >/dev/null
if (( AFTER_SEQ <= BEFORE_SEQ )); then
	echo "FAIL: window.force_repaint did not increment frame_seq (${BEFORE_SEQ} -> ${AFTER_SEQ})" >&2
	exit 1
fi
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e --argjson seq "${AFTER_SEQ}" '.frame_seq == $seq' >/dev/null

CAPTURE_JSON="$("${CTL_BIN}" --sock "${SOCK_PATH}" capture "${OUT_PNG}")"
echo "${CAPTURE_JSON}" | jq -e '.width == 32 and .height == 24 and .bytes > 8' >/dev/null
python3 - "${OUT_PNG}" <<'PY'
import sys
path = sys.argv[1]
with open(path, "rb") as f:
    sig = f.read(8)
want = b"\x89PNG\r\n\x1a\n"
if sig != want:
    raise SystemExit(f"FAIL: invalid PNG signature {sig!r}, want {want!r}")
print(f"Verified PNG signature on {path}: {sig.hex(' ')}")
PY

if [[ "${RUN_PERF}" -eq 1 ]]; then
	echo "[perf] Measuring 5 runs of 100 consecutive state and bounds CLI calls..."
	python3 - "${CTL_BIN}" "${SOCK_PATH}" <<'PY'
import statistics
import subprocess
import sys
import time

ctl, sock = sys.argv[1], sys.argv[2]

def bench(cmd_args, runs=5, iters=100):
    per_run_ms = []
    errors = 0
    for r in range(runs):
        t0 = time.perf_counter()
        for _ in range(iters):
            res = subprocess.run(
                [ctl, "--sock", sock, *cmd_args],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.PIPE,
            )
            if res.returncode != 0:
                errors += 1
        dt_ms = (time.perf_counter() - t0) * 1000.0 / iters
        per_run_ms.append(dt_ms)
        print(f"  run {r+1}/{runs} ({' '.join(cmd_args)}): {dt_ms:.3f} ms/op")
    med = statistics.median(per_run_ms)
    print(
        f"RESULT {cmd_args}: median={med:.3f} ms/op, "
        f"range={min(per_run_ms):.3f}..{max(per_run_ms):.3f} ms/op, errors={errors}"
    )
    if errors > 0:
        raise SystemExit(f"FAIL: {errors} errors during perf run")
    if med > 5.0:
        raise SystemExit(f"FAIL: median {med:.3f} ms/op exceeds 5.000 ms/op SLA")

bench(["state"])
bench(["bounds"])
PY
fi

echo "[7/7] Verifying clean Bridge shutdown and Unix socket cleanup..."
kill -TERM "${HELPER_PID}"
wait "${HELPER_PID}"
HELPER_PID=""
if [[ -e "${SOCK_PATH}" ]]; then
	echo "FAIL: socket ${SOCK_PATH} still exists after shutdown" >&2
	exit 1
fi

echo "PASS: PR-07 spmdctl live verification succeeded."
