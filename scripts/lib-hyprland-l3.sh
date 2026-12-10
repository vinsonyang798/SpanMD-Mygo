#!/usr/bin/env bash
# Shared helpers for SpanMD Go/MyGo Hyprland L3 black-box verification scripts.

export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export HYPRUSE_JOURNAL=1

l3_init_paths() {
	L3_ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
	L3_APP_BIN="${L3_ROOT_DIR}/bin/spanmd"
	L3_CTL_BIN="${L3_ROOT_DIR}/bin/spmdctl"
	L3_INITIAL_WS="$(hyprctl activeworkspace -j | jq -r '.id')"
}

l3_require_cmds() {
	local cmd
	for cmd in hyprctl jq python3 go; do
		if ! command -v "${cmd}" >/dev/null 2>&1; then
			echo "FAIL: required command missing: ${cmd}" >&2
			exit 1
		fi
	done
}

l3_ensure_bins() {
	mkdir -p "${L3_ROOT_DIR}/bin"
	if [[ "${SPANMD_L3_SKIP_BUILD:-0}" == "1" && -x "${L3_APP_BIN}" && -x "${L3_CTL_BIN}" ]]; then
		return 0
	fi
	(
		cd "${L3_ROOT_DIR}"
		CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${L3_APP_BIN}" ./cmd/spanmd
		CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${L3_CTL_BIN}" ./cmd/spmdctl
	)
}

l3_assert_no_focus_steal() {
	local cur_ws
	cur_ws="$(hyprctl activeworkspace -j | jq -r '.id')"
	if [[ "${cur_ws}" != "${L3_INITIAL_WS}" ]]; then
		echo "FAIL: active workspace changed from ${L3_INITIAL_WS} to ${cur_ws}" >&2
		exit 1
	fi
}

l3_wait_pid_exit() {
	local pid="$1"
	local iters="${2:-30}"
	if [[ -z "${pid}" ]]; then
		return 0
	fi
	for _ in $(seq 1 "${iters}"); do
		kill -0 "${pid}" 2>/dev/null || return 0
		sleep 0.05
	done
	return 1
}

# Launches spanmd silently on Hyprland workspace 99 with MYGO_FRAME_STATS=all and sets
# L3_WIN_PID and L3_WIN_ADDR. Also verifies Invariant I1 (xwayland == false, class == "spanmd")
# and spmdctl ping readiness.
l3_launch_spanmd() {
	local sock_path="$1"
	local target_path="$2"
	local log_path="$3"
	local launcher_dir
	launcher_dir="$(dirname "${log_path}")"
	local pid_file="${launcher_dir}/spanmd.pid"
	local run_script="${launcher_dir}/run-spanmd.sh"

	cat > "${run_script}" <<EOF
#!/usr/bin/env bash
echo \$\$ > "${pid_file}"
exec env MYGO_FRAME_STATS=all "${L3_APP_BIN}" --automation-sock "${sock_path}" "${target_path}" >"${log_path}" 2>&1
EOF
	chmod +x "${run_script}"

	rm -f "${pid_file}"
	hyprctl eval "hl.dispatch(hl.dsp.exec_cmd('[workspace 99 silent] ${run_script}'))" >/dev/null

	L3_WIN_PID=""
	L3_WIN_ADDR=""
	for _ in {1..60}; do
		if [[ -s "${pid_file}" ]]; then
			L3_WIN_PID="$(cat "${pid_file}")"
			break
		fi
		sleep 0.05
	done
	if [[ -z "${L3_WIN_PID}" ]]; then
		echo "FAIL: spanmd PID file not created: ${pid_file}" >&2
		exit 1
	fi

	for _ in {1..80}; do
		L3_WIN_ADDR="$(hyprctl clients -j | jq -r --argjson pid "${L3_WIN_PID}" '.[] | select(.pid == $pid) | .address' | head -n1)"
		if [[ -n "${L3_WIN_ADDR}" ]]; then
			break
		fi
		sleep 0.05
	done
	if [[ -z "${L3_WIN_ADDR}" ]]; then
		echo "FAIL: spanmd window did not appear in hyprctl clients (pid=${L3_WIN_PID})" >&2
		cat "${log_path}" >&2 || true
		exit 1
	fi

	l3_assert_no_focus_steal

	local client_json is_xwayland win_class
	client_json="$(hyprctl clients -j | jq -c --arg addr "${L3_WIN_ADDR}" '.[] | select(.address == $addr)')"
	is_xwayland="$(echo "${client_json}" | jq -r '.xwayland')"
	win_class="$(echo "${client_json}" | jq -r '.class')"
	if [[ "${is_xwayland}" != "false" || "${win_class}" != "spanmd" ]]; then
		echo "FAIL [I1]: expected native Wayland class='spanmd', got xwayland=${is_xwayland} class=${win_class}" >&2
		exit 1
	fi

	local ready=0
	for _ in {1..60}; do
		if "${L3_CTL_BIN}" --sock "${sock_path}" ping >/dev/null 2>&1; then
			ready=1
			break
		fi
		sleep 0.05
	done
	if [[ "${ready}" -ne 1 ]]; then
		echo "FAIL: spmdctl ping timed out on ${sock_path}" >&2
		cat "${log_path}" >&2 || true
		exit 1
	fi
}

# Sends a targeted shortcut/key to L3_WIN_ADDR using Hyprland 0.57.2 hl.dsp.send_shortcut.
# Normalizes uppercase ASCII letters to SHIFT + lowercase keysym per Hyprland requirement.
l3_send_key() {
	local addr="$1"
	local spec="$2"
	local mods=""
	local key="${spec}"

	IFS='+' read -r -a parts <<<"${spec}"
	local count="${#parts[@]}"
	if (( count > 1 )); then
		key="${parts[$((count - 1))]}"
		local i part upper
		for (( i = 0; i < count - 1; i++ )); do
			part="${parts[$i]}"
			upper="${part^^}"
			if [[ -z "${mods}" ]]; then
				mods="${upper}"
			else
				mods="${mods} ${upper}"
			fi
		done
	fi

	if [[ "${key}" =~ ^[A-Z]$ ]]; then
		key="${key,,}"
		if [[ "${mods}" != *SHIFT* ]]; then
			if [[ -z "${mods}" ]]; then
				mods="SHIFT"
			else
				mods="${mods} SHIFT"
			fi
		fi
	fi

	hyprctl eval "hl.dispatch(hl.dsp.send_shortcut({ mods = '${mods}', key = '${key}', window = 'address:${addr}' }))" >/dev/null
}

# Repaints, settles hidden workspace throttling, and captures a lossless PNG via spmdctl.
l3_capture_settled() {
	local sock_path="$1"
	local out_path="$2"
	"${L3_CTL_BIN}" --sock "${sock_path}" action "window.force_repaint" >/dev/null
	sleep 0.25
	"${L3_CTL_BIN}" --sock "${sock_path}" action "window.force_repaint" >/dev/null
	"${L3_CTL_BIN}" --sock "${sock_path}" capture "${out_path}" >/dev/null
	if [[ ! -s "${out_path}" ]]; then
		echo "FAIL: screenshot missing or empty: ${out_path}" >&2
		exit 1
	fi
	python3 - "${out_path}" <<'PY'
import sys
sig = open(sys.argv[1], "rb").read(8)
assert sig == b"\x89PNG\r\n\x1a\n", f"invalid PNG signature in {sys.argv[1]}: {sig!r}"
PY
}

# Cleanly shuts down spanmd and verifies no orphan socket or Hyprland window remains.
l3_close_spanmd() {
	local sock_path="$1"
	local pid="$2"
	local addr="$3"

	if [[ -S "${sock_path}" && -x "${L3_CTL_BIN}" ]]; then
		"${L3_CTL_BIN}" --sock "${sock_path}" action app.quit >/dev/null 2>&1 || true
		l3_wait_pid_exit "${pid}" 40 || true
	fi
	if [[ -n "${addr}" ]]; then
		if hyprctl clients -j | jq -e --arg a "${addr}" 'any(.[]; .address == $a)' >/dev/null 2>&1; then
			hyprctl eval "hl.dispatch(hl.dsp.window.close({ window = 'address:${addr}' }))" >/dev/null 2>&1 || true
			l3_wait_pid_exit "${pid}" 20 || true
		fi
	fi
	if [[ -n "${pid}" ]] && kill -0 "${pid}" 2>/dev/null; then
		kill -TERM "${pid}" >/dev/null 2>&1 || true
		if ! l3_wait_pid_exit "${pid}" 20; then
			kill -KILL "${pid}" >/dev/null 2>&1 || true
			l3_wait_pid_exit "${pid}" 10 || true
		fi
	fi
	if [[ -n "${pid}" ]] && kill -0 "${pid}" 2>/dev/null; then
		echo "FAIL: spanmd pid=${pid} survived shutdown" >&2
		exit 1
	fi
	if [[ -n "${addr}" ]] && hyprctl clients -j | jq -e --arg a "${addr}" 'any(.[]; .address == $a)' >/dev/null 2>&1; then
		echo "FAIL: Hyprland window ${addr} survived shutdown" >&2
		exit 1
	fi
	if [[ -e "${sock_path}" ]]; then
		echo "FAIL: automation socket left behind: ${sock_path}" >&2
		exit 1
	fi
	l3_assert_no_focus_steal
}

# Prints the highest frame number logged so far in MYGO_FRAME_STATS output (0 if none).
l3_last_logged_frame() {
	local log_path="$1"
	python3 - "${log_path}" <<'PY'
import os, re, sys

path = sys.argv[1]
if not os.path.exists(path):
    print(0)
    sys.exit(0)
pat = re.compile(r'mygo:\s+frame\s+(\d+)\s+took\s+')
last = 0
with open(path, "r", encoding="utf-8", errors="replace") as f:
    for line in f:
        m = pat.search(line)
        if m:
            v = int(m.group(1))
            if v > last:
                last = v
print(last)
PY
}

# Appends a (start_frame, end_frame] cold mode-switch/tab-open mount range for Option A auditing.
l3_record_cold_mount_range() {
	local ranges_file="$1"
	local stage_label="$2"
	local start_frame="$3"
	local end_frame="$4"
	printf '%s\t%s\t%s\n' "${stage_label}" "${start_frame}" "${end_frame}" >> "${ranges_file}"
}

# Parses MYGO_FRAME_STATS=all log lines under Option A frame gating:
#   - steady non-GC p50 <= 5.0 ms (p50_sla_ms)
#   - all interactive steady non-GC frames <= 8.3 ms (interactive_sla_ms)
#   - cold mode/tab-mount steady non-GC frames (inside cold_ranges_file) <= 20.0 ms (cold_cap_ms)
#   - explicitly lists EVERY steady non-GC frame > interactive_sla_ms with breakdown & root cause.
l3_analyze_frame_stats() {
	local log_path="$1"
	local label="$2"
	local interactive_sla_ms="${3:-8.3}"
	local json_out="${4:-}"
	local cold_ranges_file="${5:-}"
	local p50_sla_ms="${6:-5.0}"
	local cold_cap_ms="${7:-20.0}"

	python3 - "${log_path}" "${label}" "${interactive_sla_ms}" "${json_out}" "${cold_ranges_file}" "${p50_sla_ms}" "${cold_cap_ms}" <<'PY'
import json, math, os, re, statistics, sys

log_path, label, sla_raw, json_out, cold_ranges_file, p50_raw, cap_raw = sys.argv[1:8]
interactive_sla_ms = float(sla_raw)
p50_sla_ms = float(p50_raw)
cold_cap_ms = float(cap_raw)

cold_ranges = []
if cold_ranges_file and os.path.exists(cold_ranges_file):
    with open(cold_ranges_file, "r", encoding="utf-8") as rf:
        for line in rf:
            parts = line.rstrip("\r\n").split("\t")
            if len(parts) == 3:
                cold_ranges.append((parts[0], int(parts[1]), int(parts[2])))

def cold_stage_for(frame_no):
    for stage, s, e in cold_ranges:
        if s < frame_no <= e:
            return stage
    return None

pat = re.compile(
    r'mygo:\s+frame\s+(\d+)\s+took\s+([0-9.]+)\s+ms:\s+'
    r'animation\s+([0-9.]+),\s+layout\s+([0-9.]+)\s+\([^)]*\),\s+'
    r'paint\s+([0-9.]+)\s+\([^)]*\),\s+present\s+([0-9.]+)\s+\(.*?\),\s+'
    r'other\s+([0-9.]+);.*?meanwhile the process made\s+(\d+)\s+allocations,\s+[0-9.]+\s+KB,\s+(\d+)\s+text\s+layouts;\s*'
    r'(no GC|GC:\s+\d+\s+cycles ended)\b'
)

all_frames = []
startup_frames = []
gc_frames = []
steady_non_gc = []

with open(log_path, "r", encoding="utf-8", errors="replace") as f:
    for line in f:
        m = pat.search(line)
        if not m:
            continue
        frame_no = int(m.group(1))
        ms = float(m.group(2))
        animation_ms = float(m.group(3))
        layout_ms = float(m.group(4))
        paint_ms = float(m.group(5))
        present_ms = float(m.group(6))
        other_ms = float(m.group(7))
        allocs = int(m.group(8))
        text_layouts = int(m.group(9))
        gc_tag = m.group(10)
        all_frames.append((frame_no, ms, gc_tag))
        if frame_no < 3:
            startup_frames.append(ms)
        elif gc_tag != "no GC":
            gc_frames.append(ms)
        else:
            stage = cold_stage_for(frame_no)
            kind = "cold_mount" if stage is not None else "interactive"
            steady_non_gc.append({
                "frame": frame_no,
                "ms": ms,
                "kind": kind,
                "stage": stage or "interactive",
                "animation_ms": animation_ms,
                "layout_ms": layout_ms,
                "paint_ms": paint_ms,
                "present_ms": present_ms,
                "other_ms": other_ms,
                "allocs": allocs,
                "text_layouts": text_layouts,
            })

if not steady_non_gc:
    print(f"FAIL [{label}]: no steady-state non-GC frames (>=3) recorded in {log_path}", file=sys.stderr)
    sys.exit(1)

ordered = sorted(item["ms"] for item in steady_non_gc)
n = len(ordered)
p50 = statistics.median(ordered)
p95_idx = max(0, min(n - 1, math.ceil(0.95 * n) - 1))
p95 = ordered[p95_idx]
vmin = ordered[0]
vmax = ordered[-1]

interactive_vals = [item["ms"] for item in steady_non_gc if item["kind"] == "interactive"]
cold_vals = [item["ms"] for item in steady_non_gc if item["kind"] == "cold_mount"]
interactive_max = max(interactive_vals) if interactive_vals else 0.0
cold_max = max(cold_vals) if cold_vals else 0.0

cold_mount_root_cause = (
    "upstream mygo@v1.0.0-beta.10 ui/editor/view.go:347 per-rune Pango Shape "
    "(fresh charWidths per editor.View mount) + first-time CJK Cairo rasterization"
)
over_8_3 = []
for item in steady_non_gc:
    if item["ms"] > interactive_sla_ms:
        entry = dict(item)
        if item["stage"] == "m2_cold_initial_read_load":
            entry["root_cause"] = "initial async workspace load + first-time Mermaid SVG / PNG GPU paint"
        elif item["kind"] == "cold_mount":
            entry["root_cause"] = cold_mount_root_cause
        else:
            entry["root_cause"] = "unexpected interactive spike"
        over_8_3.append(entry)

summary = {
    "label": label,
    "total_logged": len(all_frames),
    "startup_count": len(startup_frames),
    "gc_count": len(gc_frames),
    "steady_count": n,
    "interactive_count": len(interactive_vals),
    "cold_mount_count": len(cold_vals),
    "min_ms": round(vmin, 3),
    "p50_ms": round(p50, 3),
    "p95_ms": round(p95, 3),
    "interactive_max_ms": round(interactive_max, 3),
    "cold_max_ms": round(cold_max, 3),
    "max_ms": round(vmax, 3),
    "p50_sla_ms": p50_sla_ms,
    "sla_ms": interactive_sla_ms,
    "cold_cap_ms": cold_cap_ms,
    "over_8_3_frames": over_8_3,
}

print(
    f"FRAME_STATS[{label}]: steady_non_gc={n} (startup={len(startup_frames)}, gc={len(gc_frames)}, "
    f"interactive={len(interactive_vals)}, cold_mount={len(cold_vals)}) "
    f"min={vmin:.3f}ms p50={p50:.3f}ms (<={p50_sla_ms:.1f}ms) p95={p95:.3f}ms "
    f"interactive_max={interactive_max:.3f}ms (<={interactive_sla_ms:.1f}ms) "
    f"max={vmax:.3f}ms (cold_cap<={cold_cap_ms:.1f}ms)"
)
for item in over_8_3:
    print(
        f"  OVER_{interactive_sla_ms:.1f}MS[{label}]: frame={item['frame']} total={item['ms']:.1f}ms "
        f"kind={item['kind']} stage={item['stage']} "
        f"(anim={item['animation_ms']:.1f}ms layout={item['layout_ms']:.1f}ms paint={item['paint_ms']:.1f}ms "
        f"present={item['present_ms']:.1f}ms other={item['other_ms']:.1f}ms "
        f"allocs={item['allocs']} text_layouts={item['text_layouts']}) root_cause={item['root_cause']}"
    )

if json_out:
    with open(json_out, "w", encoding="utf-8") as jf:
        json.dump(summary, jf)

failures = []
if p50 > p50_sla_ms:
    failures.append(f"p50 {p50:.3f}ms exceeds Option A SLA {p50_sla_ms:.1f}ms")
if interactive_max > interactive_sla_ms:
    bad = [f"frame {x['frame']}={x['ms']:.1f}ms" for x in over_8_3 if x["kind"] == "interactive"]
    failures.append(f"interactive frame(s) {', '.join(bad)} exceed SLA {interactive_sla_ms:.1f}ms")
if cold_max > cold_cap_ms:
    bad = [f"frame {x['frame']}={x['ms']:.1f}ms ({x['stage']})" for x in over_8_3 if x["kind"] == "cold_mount" and x["ms"] > cold_cap_ms]
    failures.append(f"cold-mount frame(s) {', '.join(bad)} exceed Option A hard cap {cold_cap_ms:.1f}ms")

if failures:
    print(f"FAIL [{label}]: " + "; ".join(failures), file=sys.stderr)
    sys.exit(1)
PY
}

# Prints "<width> <height> <blue_px> <green_px> <orange_px> <teal_px>" for a PNG screenshot,
# optionally restricted to an exclusive [xmin, ymin, xmax, ymax) crop rectangle.
l3_count_png_colors() {
	local png_path="$1"
	local xmin="${2:-0}"
	local ymin="${3:-0}"
	local xmax="${4:-999999}"
	local ymax="${5:-999999}"
	python3 - "${png_path}" "${xmin}" "${ymin}" "${xmax}" "${ymax}" <<'PY'
import struct, sys, zlib

data = open(sys.argv[1], "rb").read()
xmin, ymin, xmax, ymax = (int(float(v)) for v in sys.argv[2:6])
assert data[:8] == b"\x89PNG\r\n\x1a\n", f"invalid PNG {sys.argv[1]}"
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
assert ct in (2, 6), f"unsupported color type {ct}"
bpp = 4 if ct == 6 else 3
raw = zlib.decompress(bytes(idat))
stride = w * bpp
prev = bytes(stride)
blue = green = orange = teal = 0
idx = 0
x0 = max(0, xmin)
x1 = min(w, xmax)
y0 = max(0, ymin)
y1 = min(h, ymax)
px_start = x0 * bpp
px_end = x1 * bpp
for y in range(h):
    if y >= y1:
        break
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
    if y >= y0 and px_end > px_start:
        for p in range(px_start, px_end, bpp):
            r = row[p]
            g = row[p + 1]
            b = row[p + 2]
            if b > 170 and r < 100 and (b - r) > 100:
                blue += 1
            if g > 150 and r < 110 and b < 140 and (g - r) > 80:
                green += 1
            if r > 180 and 80 < g < 180 and (r - b) > 100:
                orange += 1
            if g > 150 and b > 140 and (g - r) > 80:
                teal += 1
    prev = bytes(row)
print(f"{w} {h} {blue} {green} {orange} {teal}")
PY
}
