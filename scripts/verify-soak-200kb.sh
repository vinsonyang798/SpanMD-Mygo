#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib-hyprland-l3.sh
source "${SCRIPT_DIR}/lib-hyprland-l3.sh"

MODE="full"
DURATION_OVERRIDE=""
SHOT_DIR_ARG=""

while (( $# > 0 )); do
	case "$1" in
		--quick)
			MODE="quick"
			shift
			;;
		--duration)
			DURATION_OVERRIDE="${2:?--duration requires seconds}"
			shift 2
			;;
		--shot-dir)
			SHOT_DIR_ARG="${2:?--shot-dir requires path}"
			shift 2
			;;
		-h|--help)
			cat <<'EOF'
Usage: verify-soak-200kb.sh [--quick] [--duration <seconds>] [--shot-dir <dir>]

Runs PR-15 200 KB+ dense math/Mermaid soak verification on an isolated Hyprland workspace (ws=99 silent).
  default   Full 300 s (5-minute) soak; checks VmRSS drift across final 180 s (3 minutes).
  --quick   Quick 60 s soak; checks VmRSS drift across final 36 s.
EOF
			exit 0
			;;
		*)
			echo "error: unknown flag $1" >&2
			exit 2
			;;
	esac
done

if [[ "${MODE}" == "quick" ]]; then
	DURATION_SEC="${DURATION_OVERRIDE:-60}"
	WARMUP_SEC=18
	GC_WARMUP_CUTOFF_SEC=20
	RSS_WINDOW_SEC=36
else
	DURATION_SEC="${DURATION_OVERRIDE:-300}"
	WARMUP_SEC=35
	GC_WARMUP_CUTOFF_SEC=60
	RSS_WINDOW_SEC=180
fi

l3_init_paths
l3_require_cmds

TMPDIR_SOAK="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-soak-XXXXXX")"
SHOT_DIR="${SHOT_DIR_ARG:-${SPANMD_SHOT_DIR:-${TMPDIR_SOAK}/shots}}"
WS_DIR="${TMPDIR_SOAK}/workspace"
SOCK_PATH="${TMPDIR_SOAK}/spanmd.sock"
LOG_PATH="${TMPDIR_SOAK}/spanmd.log"
META_PATH="${TMPDIR_SOAK}/soak-meta.json"
RSS_TSV="${TMPDIR_SOAK}/rss-samples.tsv"
METRICS_JSONL="${TMPDIR_SOAK}/metrics-samples.jsonl"
COLD_RANGES="${TMPDIR_SOAK}/cold-ranges.tsv"
SOAK_DOC="${WS_DIR}/soak-200kb.md"
SUMMARY_JSON="${SHOT_DIR}/soak-${MODE}-summary.json"

mkdir -p "${WS_DIR}" "${SHOT_DIR}"

L3_WIN_PID=""
L3_WIN_ADDR=""
SAMPLER_PID=""
CLEANED=0

cleanup() {
	if [[ -n "${SAMPLER_PID}" ]] && kill -0 "${SAMPLER_PID}" 2>/dev/null; then
		kill "${SAMPLER_PID}" 2>/dev/null || true
		wait "${SAMPLER_PID}" 2>/dev/null || true
	fi
	if [[ "${CLEANED}" -eq 0 ]]; then
		CLEANED=1
		l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}" || true
	fi
	rm -rf "${TMPDIR_SOAK}"
}
trap cleanup EXIT

soak_launch_spanmd() {
	local sock_path="$1"
	local target_path="$2"
	local log_path="$3"
	local pid_file="${TMPDIR_SOAK}/spanmd.pid"
	local run_script="${TMPDIR_SOAK}/run-spanmd-soak.sh"

	cat > "${run_script}" <<EOF
#!/usr/bin/env bash
echo \$\$ > "${pid_file}"
exec env MYGO_FRAME_STATS=all GODEBUG=gctrace=1 "${L3_APP_BIN}" --automation-sock "${sock_path}" "${target_path}" >"${log_path}" 2>&1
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
		echo "FAIL [soak]: spanmd PID file not created: ${pid_file}" >&2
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
		echo "FAIL [soak]: spanmd window did not appear in hyprctl clients" >&2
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
	for _ in {1..80}; do
		if "${L3_CTL_BIN}" --sock "${sock_path}" ping >/dev/null 2>&1; then
			ready=1
			break
		fi
		sleep 0.05
	done
	if [[ "${ready}" -ne 1 ]]; then
		echo "FAIL [soak]: spmdctl ping timed out" >&2
		cat "${log_path}" >&2 || true
		exit 1
	fi
}

echo "[1/6] Ensuring CGO_ENABLED=0 binaries and generating deterministic 200 KB+ dense fixture..."
l3_ensure_bins
(
	cd "${L3_ROOT_DIR}"
	CGO_ENABLED=0 go run scripts/gen_soak_doc.go --md-out "${SOAK_DOC}" --meta-out "${META_PATH}"
)

DOC_BYTES="$(jq -r '.byte_size' "${META_PATH}")"
OUTLINE_TOTAL_META="$(jq -r '.heading_count' "${META_PATH}")"
FORMULAS_META="$(jq -r '.formula_count' "${META_PATH}")"
MERMAIDS_META="$(jq -r '.mermaid_count' "${META_PATH}")"
echo "  Generated soak-200kb.md: ${DOC_BYTES} bytes, headings=${OUTLINE_TOTAL_META}, formulas=${FORMULAS_META}, mermaid=${MERMAIDS_META}"

echo "[2/6] Launching spanmd silently on workspace 99 with MYGO_FRAME_STATS=all and GODEBUG=gctrace=1 (mode=${MODE}, duration=${DURATION_SEC}s)..."
soak_launch_spanmd "${SOCK_PATH}" "${SOAK_DOC}" "${LOG_PATH}"

for _ in {1..120}; do
	if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '.active_file != null and (.active_file | endswith("soak-200kb.md")) and .outline_count >= 18' >/dev/null 2>&1; then
		break
	fi
	sleep 0.1
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e '(.active_file | endswith("soak-200kb.md")) and .outline_count >= 18 and .line_ending == "LF"' >/dev/null
OUTLINE_COUNT="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -r '.outline_count')"
echo "  Loaded soak-200kb.md in Read mode (outline_count=${OUTLINE_COUNT})"

START_TS="$(date +%s)"
(
	while kill -0 "${L3_WIN_PID}" 2>/dev/null; do
		if rss_kib="$(awk '/^VmRSS:/ {print $2; exit}' "/proc/${L3_WIN_PID}/status" 2>/dev/null)" && [[ -n "${rss_kib}" ]]; then
			now_ts="$(date +%s)"
			rel_s=$(( now_ts - START_TS ))
			rss_mib="$(python3 -c "print(f'{int(${rss_kib})/1024.0:.3f}')")"
			printf '%s\t%s\n' "${rel_s}" "${rss_mib}" >> "${RSS_TSV}"
		fi
		sleep 1
	done
) &
SAMPLER_PID="$!"

record_metrics_sample() {
	local rel_s="$1"
	local mode_tag="$2"
	local resp
	resp="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "render.metrics")"
	echo "${resp}" | jq -c --argjson t "${rel_s}" --arg phase "${mode_tag}" '{t_sec: $t, phase: $phase, bridge: .bridge_stats, render: .render_metrics, engine: .engine_stats, runtime: .runtime}' >> "${METRICS_JSONL}"
	echo "${resp}" | jq -e '.bridge_stats.len <= 256 and .bridge_stats.high_water <= 256' >/dev/null
}

check_health() {
	local state_json
	state_json="$("${L3_CTL_BIN}" --sock "${SOCK_PATH}" state)"
	echo "${state_json}" | jq -e '.active_file != null and (.active_file | endswith("soak-200kb.md")) and .last_error == null and .line_ending == "LF"' >/dev/null
	l3_assert_no_focus_steal
}

wait_mode() {
	local want_mode="$1"
	for _ in {1..60}; do
		if "${L3_CTL_BIN}" --sock "${SOCK_PATH}" state | jq -e --arg m "${want_mode}" '.editor_mode == $m' >/dev/null 2>&1; then
			return 0
		fi
		sleep 0.05
	done
	echo "FAIL [soak]: timed out waiting for mode=${want_mode}" >&2
	exit 1
}

echo "[3/6] Executing warmup mode cycling & dense outline traversal (${WARMUP_SEC}s warmup target)..."
l3_record_cold_mount_range "${COLD_RANGES}" "soak_cold_initial_read" 0 "$(l3_last_logged_frame "${LOG_PATH}")"

# Warm all 18 chapters (55 headings) across Read, Split, LivePreview, and Source
# so all 144 formulas and 16 Mermaid diagrams populate ByteLRU / HandleCache before the steady-state window starts.
for step in "ctrl+2:source" "ctrl+1:read" "ctrl+3:split" "ctrl+4:live_preview"; do
	IFS=':' read -r key mode_name <<<"${step}"
	"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
	f0="$(l3_last_logged_frame "${LOG_PATH}")"
	l3_send_key "${L3_WIN_ADDR}" "${key}"
	wait_mode "${mode_name}"
	"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
	sleep 0.05
	f1="$(l3_last_logged_frame "${LOG_PATH}")"
	l3_record_cold_mount_range "${COLD_RANGES}" "soak_cold_${mode_name}_mount" "${f0}" "${f1}"
	case "${mode_name}" in
		read)
			for (( h=0; h < OUTLINE_COUNT; h++ )); do
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${h}" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			done
			;;
		split|live_preview)
			for (( h=1; h < OUTLINE_COUNT; h += 2 )); do
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${h}" >/dev/null
				if [[ $(( h % 4 )) -eq 1 ]]; then
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				fi
			done
			;;
	esac
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.read" >/dev/null
wait_mode "read"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:0" >/dev/null
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
record_metrics_sample "$(( $(date +%s) - START_TS ))" "warmup"
check_health

cycle_w=0
while (( $(date +%s) - START_TS < WARMUP_SEC )); do
	jump_idx=$(( (cycle_w * 3 + 1) % OUTLINE_COUNT ))
	"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${jump_idx}" >/dev/null
	l3_send_key "${L3_WIN_ADDR}" "Page_Down"
	sleep 0.06
	"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
	sleep 0.08
	record_metrics_sample "$(( $(date +%s) - START_TS ))" "warmup"
	check_health
	cycle_w=$(( cycle_w + 1 ))
done
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
sleep 0.05
WARMUP_END_FRAME="$(l3_last_logged_frame "${LOG_PATH}")"

echo "[4/6] Running sustained soak loop until elapsed >= ${DURATION_SEC}s (warmup_end_frame=${WARMUP_END_FRAME})..."
iter=0
run_mode_burst() {
	local burst_mode="$1"
	local sub
	case "${burst_mode}" in
		read)
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.read" >/dev/null
			wait_mode "read"
			local start_h=$(( (iter * 7 + 1) % OUTLINE_COUNT ))
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${start_h}" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			for sub in 0 1 2 3 4 5 6 7; do
				l3_send_key "${L3_WIN_ADDR}" "Page_Down"
				sleep 0.04
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.04
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				l3_send_key "${L3_WIN_ADDR}" "Page_Up"
				sleep 0.04
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				if (( sub == 3 )); then
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump_next" >/dev/null
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				fi
				if (( $(date +%s) - START_TS >= DURATION_SEC )); then
					break
				fi
			done
			;;
		split)
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.split" >/dev/null
			wait_mode "split"
			local start_h=$(( (iter * 11 + 2) % OUTLINE_COUNT ))
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${start_h}" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			for sub in 0 1 2 3 4 5 6 7; do
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert:soak " >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.undo" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.03
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				if (( sub == 3 )); then
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump_next" >/dev/null
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				fi
				if (( $(date +%s) - START_TS >= DURATION_SEC )); then
					break
				fi
			done
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "search.find" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "search.query:速度" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "search.next" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "search.close" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			;;
		live_preview)
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.live_preview" >/dev/null
			wait_mode "live_preview"
			local start_h=$(( (iter * 5 + 3) % OUTLINE_COUNT ))
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${start_h}" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			for sub in 0 1 2 3 4 5 6 7; do
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.03
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert:x" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.undo" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				if (( sub == 3 )); then
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump_next" >/dev/null
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				fi
				if (( $(date +%s) - START_TS >= DURATION_SEC )); then
					break
				fi
			done
			;;
		source)
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.source" >/dev/null
			wait_mode "source"
			local start_h=$(( (iter * 13 + 4) % OUTLINE_COUNT ))
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:${start_h}" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			for sub in 0 1 2 3 4 5 6 7; do
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.insert:v" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.undo" >/dev/null
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				l3_send_key "${L3_WIN_ADDR}" "Down"
				sleep 0.03
				"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				if (( sub == 3 )); then
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump_next" >/dev/null
					"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
				fi
				if (( $(date +%s) - START_TS >= DURATION_SEC )); then
					break
				fi
			done
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.save" >/dev/null
			"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null
			;;
	esac
}

MODES_CYCLE=("read" "split" "live_preview" "source")
while (( $(date +%s) - START_TS < DURATION_SEC )); do
	burst_mode="${MODES_CYCLE[$(( iter % ${#MODES_CYCLE[@]} ))]}"
	run_mode_burst "${burst_mode}"
	elapsed=$(( $(date +%s) - START_TS ))
	record_metrics_sample "${elapsed}" "steady_${burst_mode}"
	check_health
	iter=$(( iter + 1 ))
	cur_rss="$(tail -n 1 "${RSS_TSV}" | awk '{print $2}' || true)"
	echo "  [soak t=${elapsed}/${DURATION_SEC}s] iter=${iter} mode=${burst_mode} rss=${cur_rss:-?} MiB"
done

echo "[5/6] Capturing final settled screenshot & verifying LF disk fidelity..."
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "editor.mode.split" >/dev/null
wait_mode "split"
"${L3_CTL_BIN}" --sock "${SOCK_PATH}" action "outline.jump:2" >/dev/null
SHOT_FINAL="${SHOT_DIR}/soak-${MODE}-final.png"
l3_capture_settled "${SOCK_PATH}" "${SHOT_FINAL}"
cp "${SOAK_DOC}" "${TMPDIR_SOAK}/final-disk.md"
python3 - "${TMPDIR_SOAK}/final-disk.md" <<'PY'
import sys
raw = open(sys.argv[1], "rb").read()
assert len(raw) >= 200 * 1024, f"final doc shrunk below 200 KB: {len(raw)}"
assert b"\r\n" not in raw, "final disk file contains unexpected CRLF"
PY
python3 - "${SHOT_FINAL}" <<'PY'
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
assert w >= 640 and h >= 400 and len(idat) > 1000, f"corrupted screenshot dimensions={w}x{h} idat={len(idat)}"
raw = zlib.decompress(bytes(idat))
distinct_samples = len({raw[i:i+3] for i in range(0, min(len(raw), 180000), 97)})
assert distinct_samples >= 8, f"screenshot looks blank/flat (distinct={distinct_samples})"
print(f"FINAL_SHOT_VERIFIED path={sys.argv[1]} size={w}x{h} distinct_samples={distinct_samples}")
PY

# Stop sampler cleanly and shut down app before analyzing complete log.
if [[ -n "${SAMPLER_PID}" ]] && kill -0 "${SAMPLER_PID}" 2>/dev/null; then
	kill "${SAMPLER_PID}" 2>/dev/null || true
	wait "${SAMPLER_PID}" 2>/dev/null || true
	SAMPLER_PID=""
fi
CLEANED=1
l3_close_spanmd "${SOCK_PATH}" "${L3_WIN_PID}" "${L3_WIN_ADDR}"
L3_WIN_PID=""
L3_WIN_ADDR=""

echo "[6/6] Auditing MYGO_FRAME_STATS, GODEBUG=gctrace=1 pauses, VmRSS plateau, HandleCache, and Plan B telemetry..."
python3 - "${MODE}" "${DURATION_SEC}" "${GC_WARMUP_CUTOFF_SEC}" "${RSS_WINDOW_SEC}" "${WARMUP_END_FRAME}" "${LOG_PATH}" "${RSS_TSV}" "${METRICS_JSONL}" "${META_PATH}" "${COLD_RANGES}" "${SUMMARY_JSON}" <<'PY'
import json, math, os, re, statistics, sys

(
    mode,
    dur_raw,
    gc_cut_raw,
    rss_win_raw,
    warmup_end_raw,
    log_path,
    rss_tsv,
    metrics_jsonl,
    meta_path,
    cold_ranges_path,
    summary_out,
) = sys.argv[1:12]

duration_sec = int(dur_raw)
gc_cutoff_sec = float(gc_cut_raw)
rss_window_sec = int(rss_win_raw)
warmup_end_frame = int(warmup_end_raw)

with open(meta_path, "r", encoding="utf-8") as f:
    meta = json.load(f)

cold_ranges = []
if os.path.exists(cold_ranges_path):
    with open(cold_ranges_path, "r", encoding="utf-8") as f:
        for line in f:
            parts = line.rstrip("\r\n").split("\t")
            if len(parts) == 3:
                cold_ranges.append((parts[0], int(parts[1]), int(parts[2])))

def cold_stage_for(frame_no):
    for stage, s, e in cold_ranges:
        if s < frame_no <= e:
            return stage
    return None

frame_pat = re.compile(
    r'mygo:\s+frame\s+(\d+)\s+took\s+([0-9.]+)\s+ms:\s+'
    r'animation\s+([0-9.]+),\s+layout\s+([0-9.]+)\s+\([^)]*\),\s+'
    r'paint\s+([0-9.]+)\s+\([^)]*\),\s+present\s+([0-9.]+)\s+\(.*?\),\s+'
    r'other\s+([0-9.]+);.*?meanwhile the process made\s+(\d+)\s+allocations,\s+[0-9.]+\s+KB,\s+(\d+)\s+text\s+layouts;\s*'
    r'(no GC|GC:\s+\d+\s+cycles ended)\b'
)
gc_pat = re.compile(
    r'^gc\s+(\d+)\s+@([0-9.]+)s\s+\d+%:\s+'
    r'([0-9.]+)\+([0-9.]+)\+([0-9.]+)\s+ms\s+clock'
)

all_frames = []
startup_frames = []
gc_tagged_frames = []
warmup_non_gc = []
steady_non_gc = []
gc_events = []

with open(log_path, "r", encoding="utf-8", errors="replace") as f:
    for raw in f:
        line = raw.strip()
        fm = frame_pat.search(line)
        if fm:
            fno = int(fm.group(1))
            ms = float(fm.group(2))
            gc_tag = fm.group(10)
            all_frames.append((fno, ms, gc_tag))
            if fno < 3:
                startup_frames.append(ms)
            elif gc_tag != "no GC":
                gc_tagged_frames.append(ms)
            else:
                stage = cold_stage_for(fno)
                rec = {
                    "frame": fno,
                    "ms": ms,
                    "stage": stage or ("warmup" if fno <= warmup_end_frame else "steady"),
                    "cold_mount": stage is not None,
                    "animation_ms": float(fm.group(3)),
                    "layout_ms": float(fm.group(4)),
                    "paint_ms": float(fm.group(5)),
                    "present_ms": float(fm.group(6)),
                    "other_ms": float(fm.group(7)),
                    "allocs": int(fm.group(8)),
                    "text_layouts": int(fm.group(9)),
                }
                if fno <= warmup_end_frame:
                    warmup_non_gc.append(rec)
                else:
                    steady_non_gc.append(rec)
        gm = gc_pat.match(line)
        if gm:
            gc_num = int(gm.group(1))
            at_s = float(gm.group(2))
            stw1 = float(gm.group(3))
            mark = float(gm.group(4))
            stw2 = float(gm.group(5))
            gc_events.append({
                "gc": gc_num,
                "at_s": at_s,
                "stw_ms": round(stw1 + stw2, 4),
                "stw1_ms": stw1,
                "mark_ms": mark,
                "stw2_ms": stw2,
            })

if not steady_non_gc:
    raise SystemExit("FAIL [frames]: zero steady-state non-GC frames logged")

def pct(vals, q):
    s = sorted(vals)
    idx = max(0, min(len(s) - 1, math.ceil(q * len(s)) - 1))
    return s[idx]

frame_ms_list = [x["ms"] for x in steady_non_gc]
warmup_ms_list = [x["ms"] for x in warmup_non_gc]
interactive_ms_list = [x["ms"] for x in steady_non_gc if not x["cold_mount"]]
frame_p50 = statistics.median(frame_ms_list)
frame_p95 = pct(frame_ms_list, 0.95)
frame_p99 = pct(frame_ms_list, 0.99)
frame_max = max(frame_ms_list)
interactive_max = max(interactive_ms_list) if interactive_ms_list else 0.0
over_8_3 = [x for x in steady_non_gc if x["ms"] > 8.3]
warmup_p50 = statistics.median(warmup_ms_list) if warmup_ms_list else 0.0
warmup_p95 = pct(warmup_ms_list, 0.95) if warmup_ms_list else 0.0
warmup_max = max(warmup_ms_list) if warmup_ms_list else 0.0

warmed_gc = [g for g in gc_events if g["at_s"] >= gc_cutoff_sec]
gc_for_sla = warmed_gc if warmed_gc else gc_events
gc_stw_list = [g["stw_ms"] for g in gc_for_sla]
gc_p50 = statistics.median(gc_stw_list) if gc_stw_list else 0.0
gc_p95 = pct(gc_stw_list, 0.95) if gc_stw_list else 0.0
gc_p99 = pct(gc_stw_list, 0.99) if gc_stw_list else 0.0
gc_max = max(gc_stw_list) if gc_stw_list else 0.0

rss_samples = []
with open(rss_tsv, "r", encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if not line:
            continue
        t_s, mib = line.split("\t")
        rss_samples.append((int(t_s), float(mib)))

if len(rss_samples) < 5:
    raise SystemExit(f"FAIL [rss]: too few RSS samples ({len(rss_samples)})")

max_t = rss_samples[-1][0]
win_start_t = max(0, max_t - rss_window_sec)
rss_win = [v for t, v in rss_samples if t >= win_start_t]
if len(rss_win) < 2:
    rss_win = [v for _, v in rss_samples]

rss_start = rss_win[0]
rss_end = rss_win[-1]
rss_min = min(rss_win)
rss_max = max(rss_win)
rss_net_drift_pct = ((rss_end - rss_start) / rss_start) * 100.0
rss_band_drift_pct = ((rss_max - rss_min) / rss_start) * 100.0

metrics_samples = []
with open(metrics_jsonl, "r", encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if line:
            metrics_samples.append(json.loads(line))
if not metrics_samples:
    raise SystemExit("FAIL [telemetry]: zero render.metrics samples captured")

last_m = metrics_samples[-1]
max_handle_len = max(s["bridge"]["len"] for s in metrics_samples)
max_handle_hw = max(s["bridge"]["high_water"] for s in metrics_samples)
rm = last_m["render"]
sum_calls = (
    rm["tier_direct_calls"]
    + rm["tier_degrade_render_calls"]
    + rm["tier_source_pill_calls"]
    + rm["tier_error_card_calls"]
)
sum_uncached = (
    rm["tier_direct_uncached"]
    + rm["tier_degrade_render_uncached"]
    + rm["tier_source_pill_uncached"]
    + rm["tier_error_card_uncached"]
)

summary = {
    "mode": mode,
    "duration_sec": duration_sec,
    "rss_window_sec": rss_window_sec,
    "gc_warmup_cutoff_sec": gc_cutoff_sec,
    "document": {
        "byte_size": meta["byte_size"],
        "heading_count": meta["heading_count"],
        "table_count": meta["table_count"],
        "formula_count": meta["formula_count"],
        "mermaid_count": meta["mermaid_count"],
        "corpus_metrics": meta["corpus_metrics"],
    },
    "frames": {
        "total_logged": len(all_frames),
        "startup_count": len(startup_frames),
        "gc_tagged_count": len(gc_tagged_frames),
        "warmup_end_frame": warmup_end_frame,
        "warmup_non_gc_count": len(warmup_non_gc),
        "warmup_p50_ms": round(warmup_p50, 3),
        "warmup_p95_ms": round(warmup_p95, 3),
        "warmup_max_ms": round(warmup_max, 3),
        "steady_non_gc_count": len(steady_non_gc),
        "p50_ms": round(frame_p50, 3),
        "p95_ms": round(frame_p95, 3),
        "p99_ms": round(frame_p99, 3),
        "interactive_max_ms": round(interactive_max, 3),
        "max_ms": round(frame_max, 3),
        "over_8_3_count": len(over_8_3),
        "over_8_3_frames": over_8_3,
    },
    "gc": {
        "total_cycles": len(gc_events),
        "warmed_cycles": len(warmed_gc),
        "stw_p50_ms": round(gc_p50, 3),
        "stw_p95_ms": round(gc_p95, 3),
        "stw_p99_ms": round(gc_p99, 3),
        "stw_max_ms": round(gc_max, 3),
    },
    "memory_vmrss_mib": {
        "sample_count": len(rss_samples),
        "initial_mib": rss_samples[0][1],
        "peak_mib": max(v for _, v in rss_samples),
        "window_start_mib": rss_start,
        "window_end_mib": rss_end,
        "window_min_mib": rss_min,
        "window_max_mib": rss_max,
        "net_drift_pct": round(rss_net_drift_pct, 2),
        "band_drift_pct": round(rss_band_drift_pct, 2),
    },
    "telemetry_final": last_m,
    "handle_cache_bounds": {
        "max_observed_len": max_handle_len,
        "max_observed_high_water": max_handle_hw,
        "cap": last_m["bridge"]["cap"],
    },
}

with open(summary_out, "w", encoding="utf-8") as f:
    json.dump(summary, f, indent=2)
    f.write("\n")

print(
    f"SOAK_FRAMES[{mode}]: total={len(all_frames)} warmup_end={warmup_end_frame} warmup_non_gc={len(warmup_non_gc)} "
    f"(p50={warmup_p50:.3f}ms p95={warmup_p95:.3f}ms max={warmup_max:.3f}ms) steady_non_gc={len(steady_non_gc)} "
    f"p50={frame_p50:.3f}ms p95={frame_p95:.3f}ms (SLA<=8.3ms) p99={frame_p99:.3f}ms "
    f"interactive_max={interactive_max:.3f}ms max={frame_max:.3f}ms over_8_3={len(over_8_3)}"
)
for item in over_8_3:
    print(
        f"  OVER_8.3MS: frame={item['frame']} total={item['ms']:.1f}ms stage={item['stage']} "
        f"(anim={item['animation_ms']:.1f} layout={item['layout_ms']:.1f} paint={item['paint_ms']:.1f} "
        f"present={item['present_ms']:.1f} other={item['other_ms']:.1f} allocs={item['allocs']} layouts={item['text_layouts']})"
    )
print(
    f"SOAK_GC[{mode}]: total={len(gc_events)} warmed={len(warmed_gc)} "
    f"stw_p50={gc_p50:.3f}ms stw_p95={gc_p95:.3f}ms stw_p99={gc_p99:.3f}ms (SLA<=15.0ms) stw_max={gc_max:.3f}ms"
)
print(
    f"SOAK_RSS[{mode}]: samples={len(rss_samples)} initial={rss_samples[0][1]:.2f}MiB peak={max(v for _,v in rss_samples):.2f}MiB "
    f"win_start={rss_start:.2f}MiB win_end={rss_end:.2f}MiB win_min={rss_min:.2f}MiB win_max={rss_max:.2f}MiB "
    f"net_drift={rss_net_drift_pct:+.2f}% band_drift={rss_band_drift_pct:.2f}% (SLA<=10.0%)"
)
print(
    f"SOAK_TELEMETRY[{mode}]: handle_len={last_m['bridge']['len']}/{last_m['bridge']['cap']} "
    f"high_water={max_handle_hw} hits={last_m['bridge']['hits']} evictions={last_m['bridge']['evictions']} "
    f"math_calls={rm['total_math_renders']} (tier=[{rm['tier_direct_calls']},{rm['tier_degrade_render_calls']},{rm['tier_source_pill_calls']},{rm['tier_error_card_calls']}]) "
    f"live_tier2_valid_rate={rm['tier_source_pill_rate_valid_calls']*100:.2f}% "
    f"corpus_tier2_valid_rate={meta['corpus_metrics']['tier_source_pill_rate_valid_calls']*100:.2f}% "
    f"plan_b_status={meta['corpus_metrics']['plan_b_status']}"
)

failures = []
if frame_p95 > 8.3:
    failures.append(f"steady non-GC frame p95 {frame_p95:.3f}ms > 8.3ms")
if gc_p99 > 15.0:
    failures.append(f"warmed GC STW pause p99 {gc_p99:.3f}ms > 15.0ms")
if abs(rss_net_drift_pct) > 10.0:
    failures.append(f"VmRSS net drift {rss_net_drift_pct:+.2f}% exceeds +-10.0% across final {rss_window_sec}s")
if rss_band_drift_pct > 10.0:
    failures.append(f"VmRSS range drift {rss_band_drift_pct:.2f}% exceeds 10.0% across final {rss_window_sec}s")
if max_handle_len > 256 or max_handle_hw > 256:
    failures.append(f"HandleCache exceeded 256 limit: len={max_handle_len} hw={max_handle_hw}")
if sum_calls != rm["total_math_renders"] or sum_uncached != rm["total_uncached_math_renders"]:
    failures.append(f"tier metric sum mismatch: calls={sum_calls}/{rm['total_math_renders']} uncached={sum_uncached}/{rm['total_uncached_math_renders']}")

if failures:
    raise SystemExit("FAIL [soak SLA]: " + "; ".join(failures))
print(f"PASS: verify-soak-200kb.sh ({mode}, {duration_sec}s) passed all PR-15 SLAs -> {summary_out}")
PY
