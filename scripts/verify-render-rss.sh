#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

TMPD="$(mktemp -d)"
trap 'rm -rf "${TMPD}"' EXIT

RUNS="${RSS_RUNS:-5}"
MATH_PNG="${SPANMD_G1_MATH_PNG:-${TMPD}/pr04-dark-math-baseline.png}"
MERMAID_PNG="${SPANMD_G1_MERMAID_PNG:-${TMPD}/pr04-dark-mermaid-baseline.png}"

mkdir -p "$(dirname "${MATH_PNG}")" "$(dirname "${MERMAID_PNG}")"

echo "[1/4] Checking dependency purity (I7) for internal/render and render probe..."
BANNED="$(
	{
		CGO_ENABLED=0 go list -deps ./internal/render
		CGO_ENABLED=0 go list -deps scripts/render_rss_probe.go
	} | grep -iE 'sobek|wazero|qjs|mathjax|gotreesitter' || true
)"
if [[ -n "${BANNED}" ]]; then
	echo "FAIL [I7]: banned dependency in render closure:" >&2
	echo "${BANNED}" >&2
	exit 1
fi

echo "[2/4] Building stripped CGO_ENABLED=0 standalone render RSS probe..."
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${TMPD}/render-rss-probe" scripts/render_rss_probe.go
file "${TMPD}/render-rss-probe"

echo "[3/4] Running ${RUNS} cold process RSS & init measurements..."
RAW_RESULTS=()
for i in $(seq 1 "${RUNS}"); do
	LINE="$("${TMPD}/render-rss-probe")"
	echo "  run ${i}: ${LINE}"
	RAW_RESULTS+=("${LINE}")
done

python3 - "${RAW_RESULTS[@]}" <<'PY'
import re
import statistics
import sys

cold_vals = []
corpus_rss = []
rss100 = []
errors = 0

for arg in sys.argv[1:]:
    m = {k: float(v) for k, v in re.findall(r'([A-Z0-9_]+)=([0-9.]+)', arg)}
    cold_vals.append(m["COLD_INIT_MS"])
    corpus_rss.append(m["POST_CORPUS_RSS_MIB"])
    rss100.append(m["POST_100_RSS_MIB"])
    errors += int(m["ERRORS"])

med_cold = statistics.median(cold_vals)
med_corpus = statistics.median(corpus_rss)
med_100 = statistics.median(rss100)

print(
    f"SUMMARY runs={len(cold_vals)} "
    f"cold_init_ms={med_cold:.3f} (range {min(cold_vals):.3f}..{max(cold_vals):.3f}) "
    f"post_corpus_rss_mib={med_corpus:.2f} (range {min(corpus_rss):.2f}..{max(corpus_rss):.2f}) "
    f"post_100_rss_mib={med_100:.2f} (range {min(rss100):.2f}..{max(rss100):.2f}) "
    f"errors={errors}"
)

if errors != 0:
    raise SystemExit(f"FAIL: errors={errors}")
if med_cold > 5.0:
    raise SystemExit(f"FAIL [SLA]: cold_init_ms median {med_cold:.3f} ms > 5.0 ms")
if max(corpus_rss) > 20.0:
    raise SystemExit(f"FAIL [SLA]: max post_corpus_rss_mib {max(corpus_rss):.2f} MiB > 20.0 MiB")
PY

echo "[4/4] Running Phase G1 dark-theme visual baseline under 15s deadlock watchdog..."
timeout 15s env \
	CGO_ENABLED=0 \
	SPANMD_G1_MATH_PNG="${MATH_PNG}" \
	SPANMD_G1_MERMAID_PNG="${MERMAID_PNG}" \
	go test -v -count=1 -run '^TestPhaseG1DarkVisualBaselineAndNoDeadlock$' ./internal/render

file "${MATH_PNG}" "${MERMAID_PNG}"
echo "PASS: PR-04 fresh-process RSS, cold init, I7 purity, and Phase G1 dark visual baselines passed."
