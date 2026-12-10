#!/usr/bin/env bash
set -euo pipefail

export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

for cmd in Hyprland hyprctl jq python3 wl-copy wl-paste go; do
	if ! command -v "${cmd}" >/dev/null 2>&1; then
		echo "FAIL: required command missing: ${cmd}" >&2
		exit 1
	fi
done

if [[ -z "${XDG_RUNTIME_DIR:-}" ]]; then
	echo "FAIL: XDG_RUNTIME_DIR is unset" >&2
	exit 1
fi

INITIAL_ACTIVE_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
TMPDIR_E2E="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-pr11-e2e-XXXXXX")"
SHOT_DIR="${SPANMD_SHOT_DIR:-${TMPDIR_E2E}/shots}"
WS_DIR="${TMPDIR_E2E}/workspace"
SOCK_PATH="${TMPDIR_E2E}/spanmd.sock"
APP_BIN="${ROOT_DIR}/bin/spanmd"
CTL_BIN="${ROOT_DIR}/bin/spmdctl"
WRITER_BIN="${TMPDIR_E2E}/spanmd-clip-writer"

mkdir -p "${ROOT_DIR}/bin" "${SHOT_DIR}" "${WS_DIR}"

APP_PID=""
WRITER_PID=""
WL_COPY_PID=""
NESTED_PID=""
NESTED_SIG=""
NESTED_WL=""

list_hypr_sigs() {
	local p
	for p in "${XDG_RUNTIME_DIR}/hypr"/*; do
		[[ -d "${p}" ]] || continue
		basename "${p}"
	done | sort
}

list_wl_sockets() {
	local p base
	for p in "${XDG_RUNTIME_DIR}"/wayland-*; do
		[[ -S "${p}" ]] || continue
		base="$(basename "${p}")"
		[[ "${base}" == *.lock ]] && continue
		echo "${base}"
	done | sort
}

wait_pid_exit() {
	local pid="$1"
	local iters="${2:-20}"
	if [[ -z "${pid}" ]]; then
		return 0
	fi
	for _ in $(seq 1 "${iters}"); do
		kill -0 "${pid}" 2>/dev/null || return 0
		sleep 0.05
	done
	return 1
}

terminate_pid() {
	local pid="$1"
	if [[ -z "${pid}" ]] || ! kill -0 "${pid}" 2>/dev/null; then
		return 0
	fi
	kill -TERM "${pid}" >/dev/null 2>&1 || true
	if ! wait_pid_exit "${pid}" 20; then
		kill -KILL "${pid}" >/dev/null 2>&1 || true
		wait_pid_exit "${pid}" 10 || true
	fi
}

cleanup() {
	if [[ -S "${SOCK_PATH}" && -x "${CTL_BIN}" ]]; then
		"${CTL_BIN}" --sock "${SOCK_PATH}" action app.quit >/dev/null 2>&1 || true
		wait_pid_exit "${APP_PID}" 20 || true
	fi
	terminate_pid "${APP_PID}"
	terminate_pid "${WRITER_PID}"
	terminate_pid "${WL_COPY_PID}"
	if [[ -n "${NESTED_SIG}" ]]; then
		HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.dispatch(hl.dsp.exit())" >/dev/null 2>&1 || true
		if [[ -n "${NESTED_PID}" ]]; then
			wait_pid_exit "${NESTED_PID}" 40 || true
		else
			sleep 0.2
		fi
	fi
	terminate_pid "${NESTED_PID}"
	rm -rf "${TMPDIR_E2E}"
}
trap cleanup EXIT

echo "[1/8] Building spanmd, spmdctl, and MyGo clipboard writer probe (CGO_ENABLED=0)..."
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${APP_BIN}" ./cmd/spanmd
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${CTL_BIN}" ./cmd/spmdctl
CGO_ENABLED=0 go build -o "${WRITER_BIN}" ./scripts/clipboard_write_probe.go

TEAL_PNG="${TMPDIR_E2E}/teal.png"
ORANGE_PNG="${TMPDIR_E2E}/orange.png"
TEAL_B64="$(python3 - "${TEAL_PNG}" "${ORANGE_PNG}" <<'PY'
import base64, struct, sys, zlib

def make_png(path, rgba):
    w, h = 160, 48
    raw = b"".join(b"\x00" + bytes(rgba) * w for _ in range(h))
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
    with open(path, "wb") as f:
        f.write(png)
    return png

teal = make_png(sys.argv[1], [35, 195, 175, 255])
make_png(sys.argv[2], [245, 130, 35, 255])
print(base64.b64encode(teal).decode("ascii"))
PY
)"

DOC_PATH="${WS_DIR}/paste-doc.md"
printf '# SpanMD PR-11 Clipboard E2E\n\nAlpha line.\n\n' > "${DOC_PATH}"

echo "[2/8] Launching isolated nested Hyprland silently on host workspace 98 (initial active_ws=${INITIAL_ACTIVE_WS})..."
BEFORE_SIGS="$(list_hypr_sigs)"
BEFORE_WL="$(list_wl_sockets)"

cat > "${TMPDIR_E2E}/hypr.lua" <<'EOF'
hl.monitor({ output = "", mode = "preferred", position = "auto", scale = 1.0 })
hl.config({
  xwayland = {
    enabled = false,
  },
  animations = {
    enabled = false,
  },
  general = {
    gaps_in = 0,
    gaps_out = 0,
    border_size = 0,
  },
  misc = {
    disable_hyprland_logo = true,
    disable_splash_rendering = true,
  },
})
EOF

cat > "${TMPDIR_E2E}/run-nested-hypr.sh" <<EOF
#!/usr/bin/env bash
echo \$\$ > "${TMPDIR_E2E}/nested.pid"
exec env -u HYPRLAND_INSTANCE_SIGNATURE AQ_BACKENDS=wayland Hyprland -c "${TMPDIR_E2E}/hypr.lua" >"${TMPDIR_E2E}/nested-hypr.log" 2>&1
EOF
chmod +x "${TMPDIR_E2E}/run-nested-hypr.sh"

hyprctl eval "hl.dispatch(hl.dsp.exec_cmd('[workspace 98 silent] ${TMPDIR_E2E}/run-nested-hypr.sh'))" >/dev/null

for _ in {1..60}; do
	if [[ -z "${NESTED_PID}" && -s "${TMPDIR_E2E}/nested.pid" ]]; then
		NESTED_PID="$(cat "${TMPDIR_E2E}/nested.pid")"
	fi
	if [[ -z "${NESTED_SIG}" ]]; then
		AFTER_SIGS="$(list_hypr_sigs)"
		CAND_SIG="$(comm -13 <( [[ -n "${BEFORE_SIGS}" ]] && printf '%s\n' "${BEFORE_SIGS}" ) <( [[ -n "${AFTER_SIGS}" ]] && printf '%s\n' "${AFTER_SIGS}" ) | head -n1 || true)"
		if [[ -n "${CAND_SIG}" ]] && HYPRLAND_INSTANCE_SIGNATURE="${CAND_SIG}" hyprctl monitors -j >/dev/null 2>&1; then
			NESTED_SIG="${CAND_SIG}"
		fi
	fi
	if [[ -z "${NESTED_WL}" ]]; then
		AFTER_WL="$(list_wl_sockets)"
		CAND_WL="$(comm -13 <( [[ -n "${BEFORE_WL}" ]] && printf '%s\n' "${BEFORE_WL}" ) <( [[ -n "${AFTER_WL}" ]] && printf '%s\n' "${AFTER_WL}" ) | head -n1 || true)"
		if [[ -n "${CAND_WL}" && -S "${XDG_RUNTIME_DIR}/${CAND_WL}" ]]; then
			NESTED_WL="${CAND_WL}"
		fi
	fi
	if [[ -n "${NESTED_PID}" && -n "${NESTED_SIG}" && -n "${NESTED_WL}" ]]; then
		break
	fi
	sleep 0.1
done

if [[ -z "${NESTED_PID}" || -z "${NESTED_SIG}" || -z "${NESTED_WL}" ]]; then
	echo "FAIL: isolated nested Hyprland did not become ready (pid=${NESTED_PID} sig=${NESTED_SIG} wl=${NESTED_WL})" >&2
	cat "${TMPDIR_E2E}/nested-hypr.log" >&2 || true
	exit 1
fi

CUR_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${CUR_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: host active workspace changed from ${INITIAL_ACTIVE_WS} to ${CUR_WS}" >&2
	exit 1
fi
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl monitors -j | jq -e 'length >= 1 and .[0].scale == 1 and .[0].width >= 1200' >/dev/null

echo "[3/8] Verifying real mygo.Clipboard.Write(transfer.PNG + transfer.Text, Concealed: true) in isolated ${NESTED_WL}..."
GDK_SCALE=1 WAYLAND_DISPLAY="${NESTED_WL}" HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" \
	"${WRITER_BIN}" "${ORANGE_PNG}" "text-should-lose-to-png" >"${TMPDIR_E2E}/writer.log" 2>&1 &
WRITER_PID=$!

WRITER_ADDR=""
for _ in {1..60}; do
	WRITER_ADDR="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl clients -j | jq -r --argjson pid "${WRITER_PID}" '.[] | select(.pid == $pid) | .address' | head -n1)"
	if [[ -n "${WRITER_ADDR}" ]]; then
		break
	fi
	sleep 0.1
done
if [[ -z "${WRITER_ADDR}" ]]; then
	echo "FAIL: spanmd-clip-writer window did not appear in nested compositor" >&2
	cat "${TMPDIR_E2E}/writer.log" >&2 || true
	exit 1
fi

sleep 0.2
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL SHIFT', key = 'c', window = 'address:${WRITER_ADDR}' }))" >/dev/null
for _ in {1..40}; do
	if grep -q "CLIPBOARD_WRITTEN" "${TMPDIR_E2E}/writer.log" 2>/dev/null; then
		break
	fi
	sleep 0.05
done
if ! grep -q "CLIPBOARD_WRITTEN" "${TMPDIR_E2E}/writer.log"; then
	echo "FAIL: mygo.Clipboard.Write probe did not print CLIPBOARD_WRITTEN:" >&2
	cat "${TMPDIR_E2E}/writer.log" >&2 || true
	exit 1
fi

CLIP_TYPES="$(WAYLAND_DISPLAY="${NESTED_WL}" timeout 2s wl-paste --list-types 2>/dev/null || true)"
if ! grep -qx "image/png" <<<"${CLIP_TYPES}"; then
	echo "FAIL: isolated clipboard does not advertise image/png (types=${CLIP_TYPES})" >&2
	exit 1
fi
if ! grep -qx "x-kde-passwordManagerHint" <<<"${CLIP_TYPES}"; then
	echo "FAIL: isolated clipboard missing x-kde-passwordManagerHint for Concealed:true (types=${CLIP_TYPES})" >&2
	exit 1
fi
WAYLAND_DISPLAY="${NESTED_WL}" timeout 2s wl-paste --type image/png > "${TMPDIR_E2E}/clip-readback.png"
if ! cmp -s "${TMPDIR_E2E}/clip-readback.png" "${ORANGE_PNG}"; then
	echo "FAIL: isolated Wayland clipboard image/png payload mismatch against orange.png" >&2
	exit 1
fi

# Park writer silently on nested workspace 2 so spanmd gets the entire workspace 1 viewport
# while spanmd-clip-writer keeps serving the Wayland selection offer.
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.window.move({ workspace = '2', follow = false, window = 'address:${WRITER_ADDR}' }))" >/dev/null

echo "[4/8] Launching spanmd inside ${NESTED_WL} and verifying Invariant I1..."
GDK_SCALE=1 WAYLAND_DISPLAY="${NESTED_WL}" HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" \
	"${APP_BIN}" --automation-sock "${SOCK_PATH}" "${DOC_PATH}" >"${TMPDIR_E2E}/spanmd.log" 2>&1 &
APP_PID=$!

APP_ADDR=""
for _ in {1..60}; do
	APP_ADDR="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl clients -j | jq -r --argjson pid "${APP_PID}" '.[] | select(.pid == $pid) | .address' | head -n1)"
	if [[ -n "${APP_ADDR}" ]]; then
		break
	fi
	sleep 0.1
done
if [[ -z "${APP_ADDR}" ]]; then
	echo "FAIL: spanmd window did not appear in nested compositor (pid=${APP_PID})" >&2
	cat "${TMPDIR_E2E}/spanmd.log" >&2 || true
	exit 1
fi

CLIENT_JSON="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl clients -j | jq -c --arg addr "${APP_ADDR}" '.[] | select(.address == $addr)')"
IS_XWAYLAND="$(echo "${CLIENT_JSON}" | jq -r '.xwayland')"
WIN_CLASS="$(echo "${CLIENT_JSON}" | jq -r '.class')"
if [[ "${IS_XWAYLAND}" != "false" || "${WIN_CLASS}" != "spanmd" ]]; then
	echo "FAIL: expected native Wayland class='spanmd', got xwayland=${IS_XWAYLAND} class=${WIN_CLASS}" >&2
	exit 1
fi

for _ in {1..60}; do
	"${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1 && break
	sleep 0.1
done
for _ in {1..60}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file != null and (.active_file | endswith("paste-doc.md"))' >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done

HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.focus({ window = 'address:${APP_ADDR}' }))" >/dev/null
NESTED_ACTIVE_ADDR="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl activewindow -j | jq -r '.address')"
if [[ "${NESTED_ACTIVE_ADDR}" != "${APP_ADDR}" ]]; then
	echo "FAIL: expected nested activewindow=${APP_ADDR}, got ${NESTED_ACTIVE_ADDR}" >&2
	exit 1
fi

CUR_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${CUR_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: host active workspace changed from ${INITIAL_ACTIVE_WS} to ${CUR_WS}" >&2
	exit 1
fi

echo "[5/8] Verifying ModeSplit via Ctrl+3 and unattended editor.paste_image_b64 (teal.png)..."
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = '3', window = 'address:${APP_ADDR}' }))" >/dev/null
for _ in {1..40}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "split"' >/dev/null

DOC_END="$(wc -c < "${DOC_PATH}")"
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:${DOC_END}" >/dev/null
B64_RES="$("${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.paste_image_b64:${TEAL_B64}")"
echo "${B64_RES}" | jq -e '.kind == "image_png" and .changed == true and .dirty == true' >/dev/null

B64_PNG="$(ls "${WS_DIR}/assets/"paste-*.png 2>/dev/null | head -n1 || true)"
if [[ -z "${B64_PNG}" ]] || ! cmp -s "${B64_PNG}" "${TEAL_PNG}"; then
	echo "FAIL: editor.paste_image_b64 did not produce byte-identical PNG in assets/" >&2
	exit 1
fi

"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.35
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
SHOT_B64="${SHOT_DIR}/pr11-b64-split.png"
"${CTL_BIN}" --sock "${SOCK_PATH}" capture "${SHOT_B64}" >/dev/null

python3 - "${SHOT_B64}" <<'PY'
import struct, sys, zlib

data = open(sys.argv[1], "rb").read()
assert data[:8] == b"\x89PNG\r\n\x1a\n"
pos = 8
idat = bytearray()
w = h = ct = 0
while pos < len(data):
    ln = struct.unpack(">I", data[pos:pos+4])[0]
    tag = data[pos+4:pos+8]
    chunk = data[pos+8:pos+8+ln]
    pos += 12 + ln
    if tag == b"IHDR":
        w, h, _, ct, _, _, _ = struct.unpack(">IIBBBBB", chunk)
    elif tag == b"IDAT":
        idat.extend(chunk)
    elif tag == b"IEND":
        break
assert ct in (2, 6), f"unexpected color type {ct}"
bpp = 4 if ct == 6 else 3
raw = zlib.decompress(bytes(idat))
stride = w * bpp
prev = bytes(stride)
teal = 0
idx = 0
for _ in range(h):
    ft = raw[idx]; idx += 1
    row = bytearray(raw[idx:idx+stride]); idx += stride
    if ft == 1:
        for i in range(bpp, stride): row[i] = (row[i] + row[i-bpp]) & 0xff
    elif ft == 2:
        for i in range(stride): row[i] = (row[i] + prev[i]) & 0xff
    elif ft == 3:
        for i in range(stride):
            a = row[i-bpp] if i >= bpp else 0
            row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xff
    elif ft == 4:
        for i in range(stride):
            a = row[i-bpp] if i >= bpp else 0
            b = prev[i]
            c = prev[i-bpp] if i >= bpp else 0
            p = a + b - c
            pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
            pr = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
            row[i] = (row[i] + pr) & 0xff
    for x in range(0, stride, bpp):
        r, g, b = row[x], row[x+1], row[x+2]
        if g > 150 and b > 140 and (g - r) > 80:
            teal += 1
    prev = bytes(row)
print(f"pr11-b64-split.png: {w}x{h} teal_px={teal}")
assert teal >= 500, f"expected >= 500 teal pixels, got {teal}"
PY

echo "[6/8] Sending real cross-process Ctrl+V in Split mode (orange PNG beats text) and capturing Split & LivePreview..."
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:999999" >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = 'v', window = 'address:${APP_ADDR}' }))" >/dev/null

SECOND_PNG=""
for _ in {1..50}; do
	SECOND_PNG="$(ls "${WS_DIR}/assets/"paste-*.png 2>/dev/null | grep -v -F "${B64_PNG}" | head -n1 || true)"
	if [[ -n "${SECOND_PNG}" ]]; then
		break
	fi
	sleep 0.1
done
if [[ -z "${SECOND_PNG}" ]]; then
	echo "FAIL: real cross-process Ctrl+V did not create second PNG in ${WS_DIR}/assets/" >&2
	"${CTL_BIN}" --sock "${SOCK_PATH}" state >&2 || true
	cat "${TMPDIR_E2E}/spanmd.log" >&2 || true
	cat "${TMPDIR_E2E}/writer.log" >&2 || true
	exit 1
fi
if ! cmp -s "${SECOND_PNG}" "${ORANGE_PNG}"; then
	echo "FAIL: pasted PNG ${SECOND_PNG} does not match orange.png byte-for-byte" >&2
	exit 1
fi
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.last_error == null' >/dev/null

terminate_pid "${WRITER_PID}"
WRITER_PID=""

sleep 0.35
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
SHOT_SPLIT="${SHOT_DIR}/pr11-real-ctrlv-split.png"
"${CTL_BIN}" --sock "${SOCK_PATH}" capture "${SHOT_SPLIT}" >/dev/null

HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = '4', window = 'address:${APP_ADDR}' }))" >/dev/null
for _ in {1..40}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "live_preview"' >/dev/null 2>&1; then
		break
	fi
	sleep 0.05
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.editor_mode == "live_preview"' >/dev/null
sleep 0.35
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
SHOT_LIVE="${SHOT_DIR}/pr11-livepreview-paste.png"
"${CTL_BIN}" --sock "${SOCK_PATH}" capture "${SHOT_LIVE}" >/dev/null

python3 - "${SHOT_SPLIT}" "${SHOT_LIVE}" <<'PY'
import struct, sys, zlib

def analyze(path):
    data = open(path, "rb").read()
    assert data[:8] == b"\x89PNG\r\n\x1a\n"
    pos = 8
    idat = bytearray()
    w = h = ct = 0
    while pos < len(data):
        ln = struct.unpack(">I", data[pos:pos+4])[0]
        tag = data[pos+4:pos+8]
        chunk = data[pos+8:pos+8+ln]
        pos += 12 + ln
        if tag == b"IHDR":
            w, h, _, ct, _, _, _ = struct.unpack(">IIBBBBB", chunk)
        elif tag == b"IDAT":
            idat.extend(chunk)
        elif tag == b"IEND":
            break
    assert ct in (2, 6), f"unexpected color type {ct}"
    bpp = 4 if ct == 6 else 3
    raw = zlib.decompress(bytes(idat))
    stride = w * bpp
    prev = bytes(stride)
    teal = orange = 0
    idx = 0
    for _ in range(h):
        ft = raw[idx]; idx += 1
        row = bytearray(raw[idx:idx+stride]); idx += stride
        if ft == 1:
            for i in range(bpp, stride): row[i] = (row[i] + row[i-bpp]) & 0xff
        elif ft == 2:
            for i in range(stride): row[i] = (row[i] + prev[i]) & 0xff
        elif ft == 3:
            for i in range(stride):
                a = row[i-bpp] if i >= bpp else 0
                row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xff
        elif ft == 4:
            for i in range(stride):
                a = row[i-bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i-bpp] if i >= bpp else 0
                p = a + b - c
                pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
                pr = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                row[i] = (row[i] + pr) & 0xff
        for x in range(0, stride, bpp):
            r, g, b = row[x], row[x+1], row[x+2]
            if g > 150 and b > 140 and (g - r) > 80:
                teal += 1
            if r > 180 and 80 < g < 180 and (r - b) > 100:
                orange += 1
        prev = bytes(row)
    print(f"{path}: {w}x{h} teal_px={teal} orange_px={orange}")
    assert teal >= 500 and orange >= 500, f"{path}: expected >= 500 teal and orange pixels, got teal={teal} orange={orange}"

for p in sys.argv[1:]:
    analyze(p)
PY

echo "[7/8] Verifying cross-process plain-text Ctrl+V fallback and Ctrl+S saved buffer contents..."
WAYLAND_DISPLAY="${NESTED_WL}" wl-copy --foreground --sensitive --type text/plain <<< "plain-text-paste-ok" >/dev/null 2>&1 &
WL_COPY_PID=$!

for _ in {1..40}; do
	TEXT_TYPES="$(WAYLAND_DISPLAY="${NESTED_WL}" timeout 2s wl-paste --list-types 2>/dev/null || true)"
	if grep -q "text/plain" <<<"${TEXT_TYPES}"; then
		break
	fi
	sleep 0.05
done

"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:999999" >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = 'v', window = 'address:${APP_ADDR}' }))" >/dev/null
sleep 0.25
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
	"hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = 's', window = 'address:${APP_ADDR}' }))" >/dev/null
for _ in {1..50}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done
"${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.dirty == false' >/dev/null

terminate_pid "${WL_COPY_PID}"
WL_COPY_PID=""

PNG_COUNT="$(ls "${WS_DIR}/assets/"paste-*.png 2>/dev/null | wc -l)"
if [[ "${PNG_COUNT}" -ne 2 ]]; then
	echo "FAIL: expected exactly 2 PNG files in assets/, got ${PNG_COUNT}" >&2
	exit 1
fi
SAVED_TXT="$(cat "${DOC_PATH}")"
B64_NAME="$(basename "${B64_PNG}")"
SECOND_NAME="$(basename "${SECOND_PNG}")"
if grep -q "text-should-lose-to-png" <<<"${SAVED_TXT}"; then
	echo "FAIL: fallback text leaked into buffer despite PNG priority" >&2
	exit 1
fi
if ! grep -q "./assets/${B64_NAME}" <<<"${SAVED_TXT}" || ! grep -q "./assets/${SECOND_NAME}" <<<"${SAVED_TXT}"; then
	echo "FAIL: expected both ./assets/paste-*.png links in saved file, got:\n${SAVED_TXT}" >&2
	exit 1
fi
if ! grep -q "plain-text-paste-ok" <<<"${SAVED_TXT}"; then
	echo "FAIL: plain-text Ctrl+V fallback missing from saved file, got:\n${SAVED_TXT}" >&2
	exit 1
fi

echo "[8/8] Closing spanmd and isolated nested compositor cleanly, and asserting zero leak/focus steal..."
"${CTL_BIN}" --sock "${SOCK_PATH}" action app.quit >/dev/null
if ! wait_pid_exit "${APP_PID}" 40; then
	echo "FAIL: spanmd did not exit cleanly after app.quit" >&2
	exit 1
fi
APP_PID=""

HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.dispatch(hl.dsp.exit())" >/dev/null 2>&1 || true
if ! wait_pid_exit "${NESTED_PID}" 40; then
	echo "FAIL: nested Hyprland did not exit cleanly after hl.dsp.exit()" >&2
	exit 1
fi
SAVED_NESTED_PID="${NESTED_PID}"
NESTED_PID=""
NESTED_SIG=""

FINAL_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${FINAL_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: active workspace changed during run (${INITIAL_ACTIVE_WS} -> ${FINAL_WS})" >&2
	exit 1
fi
if [[ -e "${SOCK_PATH}" ]]; then
	echo "FAIL: automation socket left behind: ${SOCK_PATH}" >&2
	exit 1
fi
if [[ -e "${XDG_RUNTIME_DIR}/${NESTED_WL}" ]]; then
	echo "FAIL: isolated Wayland socket left behind: ${XDG_RUNTIME_DIR}/${NESTED_WL}" >&2
	exit 1
fi
if hyprctl clients -j | jq -e --argjson npid "${SAVED_NESTED_PID}" 'any(.[]; .pid == $npid)' >/dev/null 2>&1; then
	echo "FAIL: host Hyprland still shows nested compositor window" >&2
	exit 1
fi
HOST_TYPES="$(timeout 1s wl-paste --list-types 2>/dev/null || true)"
if grep -q "text/plain" <<<"${HOST_TYPES}"; then
	HOST_TEXT="$(timeout 1s wl-paste --type text/plain 2>/dev/null || true)"
	if grep -qE 'plain-text-paste-ok|text-should-lose-to-png' <<<"${HOST_TEXT}"; then
		echo "FAIL: isolated test text leaked into host clipboard" >&2
		exit 1
	fi
fi

echo "PASS: PR-11 isolated Wayland clipboard E2E succeeded (shots in ${SHOT_DIR})."
