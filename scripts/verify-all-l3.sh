#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib-hyprland-l3.sh
source "${SCRIPT_DIR}/lib-hyprland-l3.sh"

l3_init_paths
l3_require_cmds

PRE_COUNT="$(hyprctl clients -j | jq '[.[] | select(.class == "spanmd")] | length')"
if [[ "${PRE_COUNT}" -ne 0 ]]; then
	echo "FAIL: found ${PRE_COUNT} pre-existing spanmd window(s) in Hyprland before running L3 suite" >&2
	hyprctl clients -j | jq -c '.[] | select(.class == "spanmd") | {pid, address, workspace: .workspace.id, title}' >&2
	exit 1
fi

TMPDIR_ALL="$(mktemp -d "${TMPDIR:-/tmp}/spanmd-l3-all-XXXXXX")"
cleanup() {
	rm -rf "${TMPDIR_ALL}"
}
trap cleanup EXIT

echo "Building SpanMD & spmdctl once (CGO_ENABLED=0)..."
SPANMD_L3_SKIP_BUILD=0 l3_ensure_bins
export SPANMD_L3_SKIP_BUILD=1

SUITE_START_MS="$(date +%s%3N)"
STATS_FILES=()

for stage in m1 m2 m3; do
	STATS_JSON="${TMPDIR_ALL}/${stage}-stats.json"
	echo "=== Running verify-${stage}-hypruse.sh ==="
	SPANMD_FRAME_STATS_OUT="${STATS_JSON}" "${SCRIPT_DIR}/verify-${stage}-hypruse.sh"
	STATS_FILES+=("${STATS_JSON}")

	POST_COUNT="$(hyprctl clients -j | jq '[.[] | select(.class == "spanmd")] | length')"
	if [[ "${POST_COUNT}" -ne 0 ]]; then
		echo "FAIL: verify-${stage}-hypruse.sh left ${POST_COUNT} spanmd window(s) behind" >&2
		exit 1
	fi
	l3_assert_no_focus_steal
done

SUITE_END_MS="$(date +%s%3N)"
ELAPSED_MS=$((SUITE_END_MS - SUITE_START_MS))

python3 - "${ELAPSED_MS}" "${STATS_FILES[@]}" <<'PY'
import json, sys

elapsed_ms = int(sys.argv[1])
paths = sys.argv[2:]
print(f"=== L3 SUITE SUMMARY [Option A] (total_runtime={elapsed_ms} ms, windows={len(paths)}) ===")
for p in paths:
    d = json.load(open(p, "r", encoding="utf-8"))
    print(
        f"  {d['label']}: steady_n={d['steady_count']} "
        f"p50={d['p50_ms']:.3f}ms (<={d['p50_sla_ms']:.1f}ms) "
        f"p95={d['p95_ms']:.3f}ms "
        f"interactive_max={d['interactive_max_ms']:.3f}ms (<={d['sla_ms']:.1f}ms) "
        f"max={d['max_ms']:.3f}ms (cold_cap<={d['cold_cap_ms']:.1f}ms) "
        f"(startup={d['startup_count']}, gc={d['gc_count']})"
    )
    for item in d.get("over_8_3_frames", []):
        print(
            f"    over_8.3ms: frame={item['frame']} {item['ms']:.1f}ms "
            f"[{item['kind']}:{item['stage']}] "
            f"(anim={item.get('animation_ms', 0.0):.1f} layout={item['layout_ms']:.1f} "
            f"paint={item['paint_ms']:.1f} present={item.get('present_ms', 0.0):.1f} "
            f"other={item['other_ms']:.1f} allocs={item.get('allocs', 0)} "
            f"text_layouts={item['text_layouts']}) -> {item['root_cause']}"
        )
PY

echo "PASS: all L3 verification scripts (M1, M2, M3) succeeded cleanly."
