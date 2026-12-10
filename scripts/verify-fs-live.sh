#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

TMPD="$(mktemp -d)"
PROBE_PID=""
cleanup() {
	if [[ -n "${PROBE_PID}" ]] && kill -0 "${PROBE_PID}" >/dev/null 2>&1; then
		kill "${PROBE_PID}" >/dev/null 2>&1 || true
		wait "${PROBE_PID}" >/dev/null 2>&1 || true
	fi
	rm -rf "${TMPD}"
}
trap cleanup EXIT

WS="${TMPD}/ws"
mkdir -p "${WS}/.git" "${WS}/node_modules/pkg"

printf '# LF Doc\nalpha\nbeta\n' > "${WS}/lf.md"
printf '# CRLF Doc\r\nalpha\r\n' > "${WS}/crlf.md"
printf '# Mixed Doc\r\nline-lf\nline-crlf\r\n' > "${WS}/mixed.md"
printf '# Real symlink target\n' > "${WS}/real.md"
ln -s "${WS}/real.md" "${WS}/link.md"
printf '# Polled WSL simulation\n' > "${WS}/polled.md"

cp "${WS}/lf.md" "${TMPD}/lf.orig"
cp "${WS}/crlf.md" "${TMPD}/crlf.orig"
cp "${WS}/mixed.md" "${TMPD}/mixed.orig"

echo "[1/4] Compiling standalone internal/fs live test binary..."
CGO_ENABLED=0 go test -c -o "${TMPD}/fs-live.test" ./internal/fs

READY_FILE="${TMPD}/ready"
DONE_FILE="${TMPD}/done"

echo "[2/4] Starting live fs harness..."
SPANMD_FS_LIVE_DIR="${WS}" \
SPANMD_FS_LIVE_READY="${READY_FILE}" \
SPANMD_FS_LIVE_DONE="${DONE_FILE}" \
	"${TMPD}/fs-live.test" -test.v -test.run '^TestLiveFsExternalHarness$' &
PROBE_PID=$!

for _ in {1..100}; do
	if [[ -f "${READY_FILE}" ]]; then
		break
	fi
	if ! kill -0 "${PROBE_PID}" >/dev/null 2>&1; then
		wait "${PROBE_PID}"
		echo "FAIL: fs-live probe exited before signaling ready" >&2
		exit 1
	fi
	sleep 0.05
done
if [[ ! -f "${READY_FILE}" ]]; then
	echo "FAIL: timed out waiting for fs-live ready signal" >&2
	exit 1
fi

echo "[3/4] Driving external filesystem mutations (ignored dirs, in-place write, atomic rename, poll target)..."
printf 'git-ignored\n' > "${WS}/.git/index"
printf '{"ignored":true}\n' > "${WS}/node_modules/pkg/a.js"

sleep 0.08
printf '# LF Doc\nexternal in-place edit\n' > "${WS}/lf.md"
sleep 0.25

printf '# LF Doc\nexternal atomic rename edit\n' > "${WS}/.lf.md.atomic"
mv "${WS}/.lf.md.atomic" "${WS}/lf.md"

sleep 0.1
printf '# Polled WSL simulation updated externally\n' > "${WS}/polled.md"

wait "${PROBE_PID}"
PROBE_PID=""

if [[ ! -f "${DONE_FILE}" ]]; then
	echo "FAIL: harness did not produce done marker" >&2
	exit 1
fi

echo "[4/4] Verifying byte fidelity, symlink preservation, and zero temp leftovers..."
python3 - "${WS}" "${TMPD}" <<'PY'
import os
import sys

ws, tmpd = sys.argv[1], sys.argv[2]

for root, _, files in os.walk(ws):
    for fname in files:
        if fname.startswith(".spanmd-tmp-"):
            raise SystemExit(f"FAIL: leftover temp file found: {os.path.join(root, fname)}")

link_path = os.path.join(ws, "link.md")
if not os.path.islink(link_path):
    raise SystemExit(f"FAIL: symlink was broken at {link_path}")

with open(os.path.join(ws, "real.md"), "rb") as f:
    real_data = f.read()
if real_data != b"# symlink updated\n":
    raise SystemExit(f"FAIL: real.md symlink target unexpected content: {real_data!r}")

for name in ("crlf", "mixed"):
    with open(os.path.join(ws, f"{name}.md"), "rb") as f_cur, open(os.path.join(tmpd, f"{name}.orig"), "rb") as f_orig:
        cur, orig = f_cur.read(), f_orig.read()
        if cur != orig:
            raise SystemExit(f"FAIL: {name}.md round-trip bytes drifted: {cur!r} != {orig!r}")

with open(os.path.join(ws, "lf.md"), "rb") as f:
    lf_data = f.read()
if b"\r\n" in lf_data or b"external atomic rename edit" not in lf_data:
    raise SystemExit(f"FAIL: lf.md final bytes invalid: {lf_data!r}")

print("PASS: live external fs mutations, symlink preservation, and LF/CRLF/MIXED byte fidelity verified.")
PY
