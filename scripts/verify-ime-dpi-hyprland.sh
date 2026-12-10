#!/usr/bin/env bash
set -euo pipefail

export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

for cmd in Hyprland hyprctl jq python3 fcitx5 fcitx5-remote dbus-launch wtype grim go; do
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
TMPDIR_E2E="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-pr13-e2e-XXXXXX")"
SHOT_DIR="${SPANMD_SHOT_DIR:-${TMPDIR_E2E}/shots}"
WS_DIR="${TMPDIR_E2E}/workspace"
CFG_HOME="${TMPDIR_E2E}/cfg"
DATA_HOME="${TMPDIR_E2E}/data"
CACHE_HOME="${TMPDIR_E2E}/cache"
SOCK_PATH="${TMPDIR_E2E}/spanmd.sock"
SPANMD_ERR="${TMPDIR_E2E}/spanmd.err"
SPANMD_OUT="${TMPDIR_E2E}/spanmd.out"
APP_BIN="${ROOT_DIR}/bin/spanmd"
CTL_BIN="${ROOT_DIR}/bin/spmdctl"

mkdir -p "${ROOT_DIR}/bin" "${SHOT_DIR}" "${WS_DIR}" "${CFG_HOME}/fcitx5/conf" "${DATA_HOME}" "${CACHE_HOME}"

APP_PID=""
FCITX_PID=""
DBUS_PID=""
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
	terminate_pid "${FCITX_PID}"
	terminate_pid "${DBUS_PID}"
	if [[ -n "${NESTED_SIG}" ]]; then
		HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.dispatch(hl.dsp.exit())" >/dev/null 2>&1 || true
		if [[ -n "${NESTED_PID}" ]]; then
			wait_pid_exit "${NESTED_PID}" 40 || true
		else
			sleep 0.25
		fi
	fi
	terminate_pid "${NESTED_PID}"
	rm -f "${SOCK_PATH%.sock}.mygo.sock" "${SOCK_PATH}" 2>/dev/null || true
	rm -rf "${TMPDIR_E2E}"
}
trap cleanup EXIT

last_cursor_rect() {
	grep "zwp_text_input_v3#" "${SPANMD_ERR}" | grep "set_cursor_rectangle(" | tail -n1 | sed -n 's/.*set_cursor_rectangle(\([^)]*\)).*/\1/p'
}

wait_for_cursor_rect_stable() {
	local r1 r2
	for _ in {1..15}; do
		r1="$(last_cursor_rect)"
		sleep 0.08
		r2="$(last_cursor_rect)"
		if [[ -n "${r2}" && "${r1}" == "${r2}" ]]; then
			echo "${r2}"
			return 0
		fi
	done
	last_cursor_rect
}

move_window_to_mon() {
	local mon="$1"
	local ws
	ws="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl monitors -j | jq -r --arg m "${mon}" '.[] | select(.name == $m) | .activeWorkspace.id')"
	if [[ -z "${ws}" || "${ws}" == "null" ]]; then
		echo "FAIL: monitor ${mon} not found in nested Hyprland" >&2
		exit 1
	fi
	HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
		"hl.dispatch(hl.dsp.window.move({ workspace = '${ws}', follow = true, window = 'address:${APP_ADDR}' }))" >/dev/null
	HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval \
		"hl.dispatch(hl.dsp.focus({ window = 'address:${APP_ADDR}' }))" >/dev/null
	sleep 0.45
}

cat > "${TMPDIR_E2E}/verify_ime_popup.py" <<'PY'
import sys, struct, zlib

def load_png(path):
    data = open(path, "rb").read()
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        raise AssertionError(f"{path}: invalid PNG signature")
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
    if ct not in (2, 6):
        raise AssertionError(f"{path}: unexpected color type {ct}")
    bpp = 4 if ct == 6 else 3
    raw = zlib.decompress(bytes(idat))
    stride = w * bpp
    prev = bytes(stride)
    rows = []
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
        rows.append(bytes(row))
        prev = rows[-1]
    return w, h, bpp, rows

before_path, during_path, scale_s, rx_s, ry_s, rw_s, rh_s, label = sys.argv[1:]
scale = float(scale_s)
rx, ry, rw, rh = int(rx_s), int(ry_s), int(rw_s), int(rh_s)

w1, h1, bpp1, rows1 = load_png(before_path)
w2, h2, bpp2, rows2 = load_png(during_path)
assert (w1, h1) == (w2, h2), f"{label}: dimension mismatch {w1}x{h1} vs {w2}x{h2}"
w, h = w1, h1

# Search region spanning above the caret (to catch upward popup misalignment) and below it
# while staying clear of top window chrome and the bottom 34 logical px statusbar.
y_start = max(int(68 * scale), int((ry - 120) * scale))
y_end = min(h - int(34 * scale), int((ry + rh + 160) * scale))
x_start = max(0, int((rx - 60) * scale))
x_end = w

row_counts = []
diff_cols_by_row = {}
min_row_diff = int(35 * scale)
min_row_run = int(30 * scale)
for y in range(y_start, y_end):
    r1 = rows1[y]
    r2 = rows2[y]
    cols = []
    max_run = 0
    cur_run = 0
    for x in range(x_start, x_end):
        o1 = x * bpp1
        o2 = x * bpp2
        if max(abs(r1[o1] - r2[o2]), abs(r1[o1+1] - r2[o2+1]), abs(r1[o1+2] - r2[o2+2])) >= 12:
            cols.append(x)
            cur_run += 1
            if cur_run > max_run:
                max_run = cur_run
        else:
            cur_run = 0
    # Require a contiguous horizontal band to filter sparse inline preedit glyphs/carets.
    if len(cols) >= min_row_diff and max_run >= min_row_run:
        row_counts.append(y)
        diff_cols_by_row[y] = cols

assert len(row_counts) >= int(14 * scale), f"{label}: candidate popup rows not found (matched rows={len(row_counts)})"

# Group strictly vertically adjacent rows so a 1px gap isolates preedit underline from popup.
runs = []
cur = [row_counts[0]]
for y in row_counts[1:]:
    if y == cur[-1] + 1:
        cur.append(y)
    else:
        runs.append(cur)
        cur = [y]
runs.append(cur)
popup_rows = max(runs, key=len)

# Trim narrow 1-2px leading/trailing preedit underline rows if fractional scaling made them touch the popup.
core = popup_rows[3:-3] if len(popup_rows) >= 10 else popup_rows
core_widths = sorted(len(diff_cols_by_row[y]) for y in core)
med_w = core_widths[len(core_widths) // 2] if core_widths else 0
if med_w > 0:
    while len(popup_rows) > int(14 * scale) and len(diff_cols_by_row[popup_rows[0]]) < med_w * 0.65:
        popup_rows = popup_rows[1:]
    while len(popup_rows) > int(14 * scale) and len(diff_cols_by_row[popup_rows[-1]]) < med_w * 0.65:
        popup_rows = popup_rows[:-1]

assert len(popup_rows) >= int(14 * scale), f"{label}: contiguous popup height too small ({len(popup_rows)} px)"

col_hist = {}
for y in popup_rows:
    for x in diff_cols_by_row[y]:
        col_hist[x] = col_hist.get(x, 0) + 1
min_hits = max(3, int(len(popup_rows) * 0.45))
dense_cols = [x for x, cnt in col_hist.items() if cnt >= min_hits]
assert len(dense_cols) >= int(40 * scale), f"{label}: dense popup columns too narrow ({len(dense_cols)} px)"

px0, py0, px1, py1 = min(dense_cols), popup_rows[0], max(dense_cols), popup_rows[-1]
dip_x0, dip_y0, dip_x1, dip_y1 = px0 / scale, py0 / scale, (px1 + 1) / scale, (py1 + 1) / scale

# Also locate rendered blue caret bar in the before screenshot.
cx_min, cx_max, cy_min, cy_max = w, -1, h, -1
for y in range(max(0, int((ry - 4) * scale)), min(h, int((ry + rh + 4) * scale))):
    row = rows1[y]
    for x in range(max(0, int((rx - 14) * scale)), min(w, int((rx + 14) * scale))):
        o = x * bpp1
        r, g, b = row[o], row[o+1], row[o+2]
        if b > 190 and r < 120 and g > 110:
            cx_min = min(cx_min, x)
            cx_max = max(cx_max, x)
            cy_min = min(cy_min, y)
            cy_max = max(cy_max, y)

dx_rect = dip_x0 - rx
dy_rect = dip_y0 - (ry + rh)

if cx_min < w and cy_min < h:
    caret_dip_x = cx_min / scale
    caret_dip_top = cy_min / scale
    caret_dip_bot = (cy_max + 1) / scale
    dx_caret = dip_x0 - caret_dip_x
    dy_caret = dip_y0 - caret_dip_bot
    caret_str = f"({caret_dip_x:.2f},{caret_dip_top:.2f},h={caret_dip_bot - caret_dip_top:.2f})"
else:
    # Caret may be mid-blink off on the exact screenshot frame; validate against Wayland cursor rect.
    dx_caret = dx_rect
    dy_caret = dy_rect
    caret_str = "blink-off"

print(
    f"IME_ALIGN [{label}]: img={w}x{h} scale={scale:.1f}x "
    f"rect=({rx},{ry},{rw},{rh}) caret={caret_str} "
    f"popup_dip=({dip_x0:.2f},{dip_y0:.2f},{dip_x1-dip_x0:.1f}x{dip_y1-dip_y0:.1f}) "
    f"dx_rect={dx_rect:+.2f} dy_rect={dy_rect:+.2f} dx_caret={dx_caret:+.2f} dy_caret={dy_caret:+.2f}"
)
assert abs(dx_rect) <= 4.0 and abs(dy_rect) <= 4.0, (
    f"{label}: fcitx5 popup misaligned vs zwp_text_input_v3 rect by ({dx_rect:+.2f}, {dy_rect:+.2f}) > 4.0 px"
)
assert abs(dx_caret) <= 4.0 and abs(dy_caret) <= 4.0, (
    f"{label}: fcitx5 popup misaligned vs rendered caret by ({dx_caret:+.2f}, {dy_caret:+.2f}) > 4.0 px"
)
PY

cat > "${TMPDIR_E2E}/verify_lp_commit.py" <<'PY'
import sys

before_bytes = open(sys.argv[1], "rb").read()
after_bytes = open(sys.argv[2], "rb").read()
assert b"\r" not in after_bytes, "CRLF bytes leaked into saved document"
assert after_bytes != before_bytes, "LivePreview IME commit produced no saved file changes vs Step [5/7]"

before_text = before_bytes.decode("utf-8")
after_text = after_bytes.decode("utf-8")

def find_target_line(txt):
    for ln in txt.splitlines():
        if "Target line:" in ln:
            return ln
    return ""

before_target = find_target_line(before_text)
after_target = find_target_line(after_text)
assert after_target, "missing 'Target line:' in saved LivePreview document"
assert after_target != before_target, f"Target line unchanged after LivePreview IME commit ({after_target!r})"
if before_target and after_target.startswith(before_target):
    added = after_target[len(before_target):]
else:
    added = after_target
assert any("\u4e00" <= ch <= "\u9fff" for ch in added), (
    f"LivePreview commit delta lacks newly committed CJK ideographs: added={added!r} before={before_target!r} after={after_target!r}"
)
print(f"LP_COMMIT_OK: target={after_target!r} delta={added!r}")
PY

cat > "${TMPDIR_E2E}/verify_dpi_capture.py" <<'PY'
import sys, struct, zlib

def read_png(path):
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
    bpp = 4 if ct == 6 else 3
    raw = zlib.decompress(bytes(idat))
    stride = w * bpp
    prev = bytes(stride)
    rows = []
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
        rows.append(bytes(row))
        prev = rows[-1]
    return w, h, bpp, rows

def write_rgba_png(path, w, h, rgba_rows):
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
    raw = b"".join(b"\x00" + r for r in rgba_rows)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw, 6)) + chunk(b"IEND", b"")
    with open(path, "wb") as f:
        f.write(png)

cap_path, want_w_s, want_h_s, scale_s, crop_path, label = sys.argv[1:]
want_w, want_h = int(want_w_s), int(want_h_s)
scale = float(scale_s)

w, h, bpp, rows = read_png(cap_path)
assert w == want_w and h == want_h, f"{label}: PNG dimensions {w}x{h} != expected {want_w}x{want_h}"

# Region covering heading + inline math + Mermaid block in editor canvas.
x0 = int(240 * scale)
y0 = int(70 * scale)
x1 = min(w - 1, int(860 * scale))
y1 = min(h - 1, int(420 * scale))
cw = max(1, x1 - x0)
ch = max(1, y1 - y0)

bright_px = 0
sharp_edges = 0
grad_sum = 0

def lum(row, x):
    o = x * bpp
    return (row[o] * 299 + row[o+1] * 587 + row[o+2] * 114) // 1000

crop_rows = []
for y in range(y0, y1):
    cur = rows[y]
    nxt = rows[y + 1]
    out_row = bytearray()
    for x in range(x0, x1):
        o = x * bpp
        r, g, b = cur[o], cur[o+1], cur[o+2]
        a = cur[o+3] if bpp == 4 else 255
        out_row.extend((r, g, b, a))
        l = lum(cur, x)
        if l > 95:
            bright_px += 1
        gx = abs(lum(cur, x + 1) - l)
        gy = abs(lum(nxt, x) - l)
        gmag = max(gx, gy)
        if gmag >= 55:
            sharp_edges += 1
            grad_sum += gmag
    crop_rows.append(bytes(out_row))

write_rgba_png(crop_path, cw, ch, crop_rows)
mean_edge = (grad_sum / sharp_edges) if sharp_edges > 0 else 0.0
min_bright = int(1200 * scale)
min_edges = int(500 * scale)
print(
    f"DPI_CAPTURE [{label}]: phys={w}x{h} scale={scale:.1f}x "
    f"crop={cw}x{ch} bright_px={bright_px} sharp_edges={sharp_edges} mean_edge={mean_edge:.1f}"
)
assert bright_px >= min_bright, f"{label}: too few bright text pixels ({bright_px} < {min_bright})"
assert sharp_edges >= min_edges and mean_edge >= 85.0, (
    f"{label}: blurry glyph/math rendering detected (sharp_edges={sharp_edges}, mean_edge={mean_edge:.1f})"
)
PY

cat > "${TMPDIR_E2E}/analyze_preedit_frames.py" <<'PY'
import re, statistics, sys

log_path, start_line_s, end_line_s, min_events_s, budget_s = sys.argv[1:]
start_line = int(start_line_s)
end_line = int(end_line_s)
min_events = int(min_events_s)
budget = float(budget_s)

lines = open(log_path, "r", encoding="utf-8", errors="replace").read().splitlines()
window = lines[start_line:end_line]

preedit_events = sum(1 for ln in window if "preedit_string(" in ln)
frame_re = re.compile(
    r"frame\s+(\d+)\s+took\s+([0-9.]+)\s+ms:\s+animation\s+([0-9.]+),\s+layout\s+([0-9.]+).*?,\s+paint\s+([0-9.]+).*?,\s+present\s+([0-9.]+)\s+\((.+)\),\s+other\s+([0-9.]+)"
)
gc_re = re.compile(r"GC:\s+([1-9]\d*)\s+cycles")

all_ms = []
active_ms = []
gc_frames = 0
max_active = (0.0, "")

for ln in window:
    m = frame_re.search(ln)
    if not m:
        continue
    fno = int(m.group(1))
    total = float(m.group(2))
    present_desc = m.group(7)
    all_ms.append(total)
    if gc_re.search(ln):
        gc_frames += 1
    if "unchanged" not in present_desc:
        active_ms.append(total)
        if total > max_active[0]:
            max_active = (total, f"frame={fno} {total:.2f}ms (layout={m.group(4)} paint={m.group(5)} present={m.group(6)})")

assert preedit_events >= min_events, f"expected >= {min_events} preedit_string events, got {preedit_events}"
assert len(active_ms) >= 10, f"expected >= 10 active dirty preedit frames, got {len(active_ms)}"

active_sorted = sorted(active_ms)
med = statistics.median(active_ms)
p95 = active_sorted[min(len(active_sorted)-1, max(0, int(0.95*(len(active_sorted)-1))))]
all_med = statistics.median(all_ms)
print(
    f"PREEDIT_PERF: preedit_events={preedit_events} active_frames={len(active_ms)} total_frames={len(all_ms)} gc_frames={gc_frames} | "
    f"active_min={min(active_ms):.3f}ms active_median={med:.3f}ms active_p95={p95:.3f}ms active_max={max(active_ms):.3f}ms | "
    f"all_median={all_med:.3f}ms | peak=({max_active[1]})"
)
assert med <= budget, f"median active preedit frame time {med:.3f} ms exceeds {budget:.1f} ms SLA"
PY

echo "[1/7] Building bin/spanmd and bin/spmdctl (CGO_ENABLED=0)..."
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${APP_BIN}" ./cmd/spanmd
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${CTL_BIN}" ./cmd/spmdctl

echo "[2/7] Launching isolated nested Hyprland silently on workspace 98 with 3 heterogeneous headless monitors (1.0x, 1.5x, 2.0x)..."
BEFORE_SIGS="$(list_hypr_sigs)"
BEFORE_WL="$(list_wl_sockets)"

cat > "${TMPDIR_E2E}/hypr.lua" <<'EOF'
hl.monitor({ output = "", mode = "preferred", position = "auto", scale = 1.0 })
hl.config({
  xwayland = { enabled = false },
  animations = { enabled = false },
  general = { gaps_in = 0, gaps_out = 0, border_size = 0 },
  misc = { disable_hyprland_logo = true, disable_splash_rendering = true },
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
	echo "FAIL: isolated nested Hyprland failed to start (pid=${NESTED_PID} sig=${NESTED_SIG} wl=${NESTED_WL})" >&2
	cat "${TMPDIR_E2E}/nested-hypr.log" >&2 || true
	exit 1
fi

CUR_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${CUR_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: host active workspace changed from ${INITIAL_ACTIVE_WS} to ${CUR_WS}" >&2
	exit 1
fi

HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl output create headless HL-100 >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl output create headless HL-150 >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl output create headless HL-200 >/dev/null
sleep 0.2
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.monitor({ output = 'HL-100', mode = '1440x900@60', position = '2000x0', scale = 1.0 })" >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.monitor({ output = 'HL-150', mode = '1800x1080@60', position = '3500x0', scale = 1.5 })" >/dev/null
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.monitor({ output = 'HL-200', mode = '2400x1440@60', position = '5000x0', scale = 2.0 })" >/dev/null
sleep 0.2
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl dismissnotify >/dev/null 2>&1 || true

HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl monitors -j | jq -e '
	any(.[]; .name == "HL-100" and .width == 1440 and .height == 900 and .scale == 1) and
	any(.[]; .name == "HL-150" and .width == 1800 and .height == 1080 and .scale == 1.5) and
	any(.[]; .name == "HL-200" and .width == 2400 and .height == 1440 and .scale == 2)
' >/dev/null

echo "[3/7] Launching isolated D-Bus + fcitx5 (pinyin + default-dark theme) inside ${NESTED_WL}..."
eval "$(dbus-launch --sh-syntax)"
DBUS_PID="${DBUS_SESSION_BUS_PID}"

cat > "${CFG_HOME}/fcitx5/profile" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=pinyin

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=pinyin
Layout=

[GroupOrder]
0=Default
EOF

cat > "${CFG_HOME}/fcitx5/conf/classicui.conf" <<'EOF'
Vertical Candidate List=False
Font="Noto Sans CJK SC 12"
MenuFont="Noto Sans CJK SC 12"
Theme=default-dark
DarkTheme=default-dark
PerScreenDPI=True
EOF

XDG_CONFIG_HOME="${CFG_HOME}" XDG_DATA_HOME="${DATA_HOME}" XDG_CACHE_HOME="${CACHE_HOME}" \
	WAYLAND_DISPLAY="${NESTED_WL}" HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" \
	DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" \
	fcitx5 --disable=notificationitem,notifications,xcb,xim,dbusfrontend,fcitx4frontend,ibusfrontend >"${TMPDIR_E2E}/fcitx5.log" 2>&1 &
FCITX_PID=$!

for _ in {1..40}; do
	if DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done
DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote >/dev/null

DOC_PATH="${WS_DIR}/ime-dpi.md"
cat > "${DOC_PATH}" <<'MD'
# PR-13 IME & HiDPI Live Verification

Inline math $E = mc^2$ and CJK $\text{速度 } v = \frac{s}{t}$.

$$x^2 + y^2 = 1$$

```mermaid
flowchart LR
    A["Input"] --> B["fcitx5"]
```

A long soft-wrapping paragraph alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon phi chi psi omega end.

Target line: 
MD

echo "[4/7] Launching spanmd with WAYLAND_DEBUG=1 MYGO_FRAME_STATS=all and verifying I1 on HL-100..."
WAYLAND_DISPLAY="${NESTED_WL}" HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" \
	DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" \
	WAYLAND_DEBUG=1 MYGO_FRAME_STATS=all \
	"${APP_BIN}" --automation-sock "${SOCK_PATH}" "${DOC_PATH}" >"${SPANMD_OUT}" 2>"${SPANMD_ERR}" &
APP_PID=$!

APP_ADDR=""
for _ in {1..60}; do
	APP_ADDR="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl clients -j | jq -r --argjson pid "${APP_PID}" '.[] | select(.pid == $pid) | .address' | head -n1)"
	[[ -n "${APP_ADDR}" ]] && break
	sleep 0.1
done
if [[ -z "${APP_ADDR}" ]]; then
	echo "FAIL: spanmd window did not appear in nested Hyprland" >&2
	tail -n 30 "${SPANMD_ERR}" >&2 || true
	exit 1
fi

CLIENT_JSON="$(HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl clients -j | jq -c --arg addr "${APP_ADDR}" '.[] | select(.address == $addr)')"
if [[ "$(echo "${CLIENT_JSON}" | jq -r '.xwayland')" != "false" || "$(echo "${CLIENT_JSON}" | jq -r '.class')" != "spanmd" ]]; then
	echo "FAIL: Invariant I1 violated: ${CLIENT_JSON}" >&2
	exit 1
fi

for _ in {1..60}; do
	"${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1 && break
	sleep 0.1
done
for _ in {1..60}; do
	if "${CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file != null and (.active_file | endswith("ime-dpi.md"))' >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done

move_window_to_mon HL-100

CUR_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${CUR_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: host active workspace changed (${INITIAL_ACTIVE_WS} -> ${CUR_WS})" >&2
	exit 1
fi

echo "[5/7] Verifying Source mode cursor-rect tracking & live fcitx5 popup alignment on HL-100 (1.0x)..."
"${CTL_BIN}" --sock "${SOCK_PATH}" action editor.mode.source >/dev/null
sleep 0.25
RECT_SRC_START="$(wait_for_cursor_rect_stable)"
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:9999" >/dev/null
sleep 0.25
RECT_SRC_EOF="$(wait_for_cursor_rect_stable)"
WAYLAND_DISPLAY="${NESTED_WL}" wtype -k Up -k End
sleep 0.25
RECT_SRC_TARGET="$(wait_for_cursor_rect_stable)"
python3 - "${RECT_SRC_START}" "${RECT_SRC_EOF}" "${RECT_SRC_TARGET}" <<'PY'
import sys
r0 = [int(v) for v in sys.argv[1].split(",")]
reof = [int(v) for v in sys.argv[2].split(",")]
rt = [int(v) for v in sys.argv[3].split(",")]
assert reof[1] > r0[1] + 150, f"expected EOF cursor rect below line 0: start={r0} eof={reof}"
assert rt[0] > r0[0] + 60 and rt[1] < reof[1], f"expected Target line EOL right/above EOF: start={r0} eof={reof} target={rt}"
print(f"WAYLAND_RECT [Source 1.0x]: start={tuple(r0)} eof={tuple(reof)} target={tuple(rt)}")
PY

BEFORE_SRC="${TMPDIR_E2E}/before-source-100.png"
SHOT_SRC="${SHOT_DIR}/ime-source-100-preedit.png"
WAYLAND_DISPLAY="${NESTED_WL}" grim -o HL-100 "${BEFORE_SRC}"

DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -o
sleep 0.15
WAYLAND_DISPLAY="${NESTED_WL}" wtype -d 35 "nihao"
sleep 0.35
RECT_SRC_PRE="$(wait_for_cursor_rect_stable)"
WAYLAND_DISPLAY="${NESTED_WL}" grim -o HL-100 "${SHOT_SRC}"

IFS=',' read -r RX RY RW RH <<<"$(tr -d ' ' <<<"${RECT_SRC_PRE}")"
python3 "${TMPDIR_E2E}/verify_ime_popup.py" "${BEFORE_SRC}" "${SHOT_SRC}" "1.0" "${RX}" "${RY}" "${RW}" "${RH}" "Source 1.0x"

WAYLAND_DISPLAY="${NESTED_WL}" wtype -k space
sleep 0.25
DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -c
sleep 0.15
"${CTL_BIN}" --sock "${SOCK_PATH}" action editor.save >/dev/null
if ! grep -q "Target line: 你好" "${DOC_PATH}" || grep -q $'\r' "${DOC_PATH}"; then
	echo "FAIL: Source IME commit did not persist cleanly with LF" >&2
	exit 1
fi

echo "[6/7] Verifying LivePreview mode fcitx5 popup alignment + 20-preedit latency gate on HL-100 (1.0x)..."
DOC_BEFORE_LP="${TMPDIR_E2E}/doc-before-lp.md"
cp "${DOC_PATH}" "${DOC_BEFORE_LP}"
"${CTL_BIN}" --sock "${SOCK_PATH}" action editor.mode.live_preview >/dev/null
sleep 0.45
"${CTL_BIN}" --sock "${SOCK_PATH}" action "editor.set_cursor:9999" >/dev/null
sleep 0.2
WAYLAND_DISPLAY="${NESTED_WL}" wtype -k Up -k End
sleep 0.25
RECT_LP_TARGET="$(wait_for_cursor_rect_stable)"
python3 - "${RECT_SRC_TARGET}" "${RECT_LP_TARGET}" <<'PY'
import sys
rs = [int(v) for v in sys.argv[1].split(",")]
rl = [int(v) for v in sys.argv[2].split(",")]
assert rl[1] > rs[1] + 80, f"expected LivePreview Target Y ({rl[1]}) significantly below Source Target Y ({rs[1]}) due to rendered blocks"
print(f"WAYLAND_RECT [LivePreview 1.0x]: source_target={tuple(rs)} livepreview_target={tuple(rl)}")
PY

BEFORE_LP="${TMPDIR_E2E}/before-lp-100.png"
SHOT_LP="${SHOT_DIR}/ime-livepreview-100-preedit.png"
WAYLAND_DISPLAY="${NESTED_WL}" grim -o HL-100 "${BEFORE_LP}"

DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -o
sleep 0.15
PRE_START_LINE="$(wc -l < "${SPANMD_ERR}")"
WAYLAND_DISPLAY="${NESTED_WL}" wtype -d 45 "zhongwenyinyuceshish"
sleep 0.4
PRE_END_LINE="$(wc -l < "${SPANMD_ERR}")"
RECT_LP_PRE="$(wait_for_cursor_rect_stable)"
WAYLAND_DISPLAY="${NESTED_WL}" grim -o HL-100 "${SHOT_LP}"

IFS=',' read -r RX RY RW RH <<<"$(tr -d ' ' <<<"${RECT_LP_PRE}")"
python3 "${TMPDIR_E2E}/verify_ime_popup.py" "${BEFORE_LP}" "${SHOT_LP}" "1.0" "${RX}" "${RY}" "${RW}" "${RH}" "LivePreview 1.0x"
python3 "${TMPDIR_E2E}/analyze_preedit_frames.py" "${SPANMD_ERR}" "${PRE_START_LINE}" "${PRE_END_LINE}" "20" "8.3"

WAYLAND_DISPLAY="${NESTED_WL}" wtype -k space
sleep 0.25
DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -c
sleep 0.15
"${CTL_BIN}" --sock "${SOCK_PATH}" action editor.save >/dev/null
python3 "${TMPDIR_E2E}/verify_lp_commit.py" "${DOC_BEFORE_LP}" "${DOC_PATH}"

echo "[7/7] Verifying heterogeneous multi-monitor DPI transitions (1.0x -> 1.5x -> 2.0x -> 1.0x)..."

verify_dpi_monitor() {
	local mon="$1"
	local tag="$2"
	local scale="$3"
	local exp_pref="$4"
	local want_w="$5"
	local want_h="$6"
	local log_w="$7"
	local log_h="$8"
	local preedit_word="$9"

	move_window_to_mon "${mon}"
	"${CTL_BIN}" --sock "${SOCK_PATH}" action window.force_repaint >/dev/null
	sleep 0.25

	if ! grep -q "wp_fractional_scale_v1#.*\.preferred_scale(${exp_pref})" "${SPANMD_ERR}"; then
		echo "FAIL: expected wp_fractional_scale_v1.preferred_scale(${exp_pref}) for ${mon}" >&2
		exit 1
	fi

	local cap_png="${SHOT_DIR}/dpi-capture-${tag}.png"
	local crop_png="${SHOT_DIR}/dpi-crop-${tag}.png"
	"${CTL_BIN}" --sock "${SOCK_PATH}" capture "${cap_png}" >/dev/null
	python3 "${TMPDIR_E2E}/verify_dpi_capture.py" "${cap_png}" "${want_w}" "${want_h}" "${scale}" "${crop_png}" "${mon} @${scale}x"

	local all_bounds
	all_bounds="$("${CTL_BIN}" --sock "${SOCK_PATH}" bounds)"
	python3 - "${all_bounds}" "${log_w}" "${log_h}" "${mon}" <<'PY'
import json, sys
recs = json.loads(sys.argv[1])
log_w, log_h = float(sys.argv[2]), float(sys.argv[3])
mon = sys.argv[4]
by_id = {r["semantic_id"]: r["bounds"] for r in recs}
req = ["workspace.sidebar", "editor.canvas", "editor.active_block", "workspace.outline", "statusbar.root"]
for k in req:
    b = by_id.get(k)
    assert b and b["width"] > 0 and b["height"] > 0, f"{mon}: missing or empty bounds for {k}: {b}"
total_w = by_id["workspace.sidebar"]["width"] + by_id["editor.canvas"]["width"] + by_id["workspace.outline"]["width"]
total_h = by_id["editor.canvas"]["y"] + by_id["editor.canvas"]["height"] + by_id["statusbar.root"]["height"]
assert abs(total_w - log_w) <= 2.5, f"{mon}: logical width mismatch sum={total_w:.1f} vs {log_w:.1f}"
assert abs(total_h - log_h) <= 2.5, f"{mon}: logical height mismatch sum={total_h:.1f} vs {log_h:.1f}"
print(
    f"DPI_BOUNDS [{mon}]: canvas=({by_id['editor.canvas']['x']:.0f},{by_id['editor.canvas']['y']:.0f},"
    f"{by_id['editor.canvas']['width']:.0f}x{by_id['editor.canvas']['height']:.0f}) "
    f"total=({total_w:.0f}x{total_h:.0f} == {log_w:.0f}x{log_h:.0f})"
)
PY

	if [[ -n "${preedit_word}" ]]; then
		local before_dpi="${TMPDIR_E2E}/before-${tag}.png"
		local shot_dpi="${SHOT_DIR}/ime-livepreview-${tag}-preedit.png"
		WAYLAND_DISPLAY="${NESTED_WL}" grim -o "${mon}" "${before_dpi}"
		DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -o
		sleep 0.15
		WAYLAND_DISPLAY="${NESTED_WL}" wtype -d 35 "${preedit_word}"
		sleep 0.35
		local rect_dpi
		rect_dpi="$(wait_for_cursor_rect_stable)"
		WAYLAND_DISPLAY="${NESTED_WL}" grim -o "${mon}" "${shot_dpi}"
		local rx ry rw rh
		IFS=',' read -r rx ry rw rh <<<"$(tr -d ' ' <<<"${rect_dpi}")"
		python3 "${TMPDIR_E2E}/verify_ime_popup.py" "${before_dpi}" "${shot_dpi}" "${scale}" "${rx}" "${ry}" "${rw}" "${rh}" "LivePreview ${scale}x"
		WAYLAND_DISPLAY="${NESTED_WL}" wtype -k Escape
		sleep 0.15
		DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS}" fcitx5-remote -c
		sleep 0.15
	fi
}

verify_dpi_monitor "HL-100" "100" "1.0" "120" "1440" "900" "1440" "900" ""
verify_dpi_monitor "HL-150" "150" "1.5" "180" "1800" "1080" "1200" "720" "ceshi"
verify_dpi_monitor "HL-200" "200" "2.0" "240" "2400" "1440" "1200" "720" "gaofen"

# Return to 1.0x and verify scale restore (1440x900 physical, 1440x900 logical).
move_window_to_mon "HL-100"
"${CTL_BIN}" --sock "${SOCK_PATH}" action window.force_repaint >/dev/null
sleep 0.25
RET_PNG="${TMPDIR_E2E}/dpi-return-100.png"
"${CTL_BIN}" --sock "${SOCK_PATH}" capture "${RET_PNG}" >/dev/null
python3 "${TMPDIR_E2E}/verify_dpi_capture.py" "${RET_PNG}" "1440" "900" "1.0" "${TMPDIR_E2E}/dpi-return-crop.png" "HL-100 return @1.0x"
"${CTL_BIN}" --sock "${SOCK_PATH}" bounds editor.canvas | jq -e '.bounds.width == 980 and .bounds.height == 802' >/dev/null

# Clean shutdown & zero leak assertions.
"${CTL_BIN}" --sock "${SOCK_PATH}" action app.quit >/dev/null
wait_pid_exit "${APP_PID}" 40 || { echo "FAIL: spanmd did not exit after app.quit" >&2; exit 1; }
APP_PID=""

terminate_pid "${FCITX_PID}"; FCITX_PID=""
terminate_pid "${DBUS_PID}"; DBUS_PID=""
HYPRLAND_INSTANCE_SIGNATURE="${NESTED_SIG}" hyprctl eval "hl.dispatch(hl.dsp.exit())" >/dev/null 2>&1 || true
wait_pid_exit "${NESTED_PID}" 40 || { echo "FAIL: nested Hyprland did not exit cleanly" >&2; exit 1; }
SAVED_NESTED_PID="${NESTED_PID}"
NESTED_PID=""
NESTED_SIG=""

FINAL_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
if [[ "${FINAL_WS}" != "${INITIAL_ACTIVE_WS}" ]]; then
	echo "FAIL: host active workspace changed (${INITIAL_ACTIVE_WS} -> ${FINAL_WS})" >&2
	exit 1
fi
if [[ -e "${SOCK_PATH}" || -e "${XDG_RUNTIME_DIR}/${NESTED_WL}" ]]; then
	echo "FAIL: leftover automation or Wayland socket detected" >&2
	exit 1
fi
if hyprctl clients -j | jq -e --argjson npid "${SAVED_NESTED_PID}" 'any(.[]; .pid == $npid)' >/dev/null 2>&1; then
	echo "FAIL: nested Hyprland window still present on host" >&2
	exit 1
fi
if hyprctl clients -j | jq -e 'any(.[]; .class == "spanmd")' >/dev/null 2>&1; then
	echo "FAIL: host Hyprland has leftover spanmd window" >&2
	exit 1
fi

echo "PASS: PR-13 live Hyprland fcitx5 IME + heterogeneous DPI verification succeeded (shots in ${SHOT_DIR})."
