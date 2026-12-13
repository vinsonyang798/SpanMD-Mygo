#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

echo "[gate 1/6] Checking Invariant I7 (zero banned deps in go.mod and go list -deps)..."
if grep -inE 'sobek|wazero|qjs|mathjax|gotreesitter' go.mod; then
	echo "FAIL [I7]: banned dependency found in go.mod" >&2
	exit 1
fi

BANNED_DEPS="$(CGO_ENABLED=0 go list -deps ./cmd/spanmd ./cmd/spmdctl | grep -iE 'sobek|wazero|qjs|mathjax|gotreesitter' || true)"
if [[ -n "${BANNED_DEPS}" ]]; then
	echo "FAIL [I7]: banned dependency found in transitive graph:" >&2
	echo "${BANNED_DEPS}" >&2
	exit 1
fi

echo "[gate 2/6] Checking package DAG boundaries (SPEC-MYGO.md section 3)..."
DEPS_TABLE="$(CGO_ENABLED=0 go list -f '{{.ImportPath}} => {{join .Imports " "}}' ./...)"
python3 - "${DEPS_TABLE}" <<'PY'
import sys

lines = sys.argv[1].splitlines()
rules = [
    ("spanmd/internal/fs", [
        "github.com/egoist/mygo/ui",
        "spanmd/internal/doc",
        "spanmd/internal/render",
        "spanmd/internal/ui",
    ]),
    ("spanmd/internal/render", [
        "spanmd/internal/fs",
        "spanmd/internal/doc",
        "spanmd/internal/ui",
        "github.com/egoist/mygo/ui/editor",
        "github.com/egoist/mygo/ui/markdown",
    ]),
    ("spanmd/internal/doc", [
        "spanmd/internal/fs",
        "spanmd/internal/render",
        "spanmd/internal/ui",
        "os/exec",
    ]),
    ("spanmd/internal/ui", [
        "github.com/polestorm/gomathgo",
        "github.com/zkrebbekx/go-mermaid",
        "os/exec",
    ]),
    ("spanmd/internal/automation", [
        "github.com/egoist/mygo",
        "spanmd/internal/fs",
        "spanmd/internal/doc",
        "spanmd/internal/render",
        "spanmd/internal/ui",
    ]),
]

def matches_pkg(pkg, prefix):
    return pkg == prefix or pkg.startswith(prefix + "/")

violations = []
for line in lines:
    if " => " not in line:
        continue
    pkg, imps_raw = line.split(" => ", 1)
    imps = imps_raw.split()
    for owner_prefix, forbidden in rules:
        if not matches_pkg(pkg, owner_prefix):
            continue
        for imp in imps:
            for ban in forbidden:
                if matches_pkg(imp, ban):
                    violations.append(f"{pkg} imports forbidden package {imp} (rule {owner_prefix})")

if violations:
    for v in violations:
        print(f"FAIL [DAG]: {v}", file=sys.stderr)
    sys.exit(1)
PY

echo "[gate 3/6] Checking static guardrails (I2, I3, I6, Pitfall 3, Pitfall 4, Pitfall 19/21, Pitfall 23, exceptions)..."
python3 - "${ROOT_DIR}" <<'PY'
import datetime
import os
import re
import sys

root = sys.argv[1]
today_override = os.environ.get("SPANMD_GATE_TODAY", "").strip()
today = datetime.date.fromisoformat(today_override) if today_override else datetime.date.today()

def scan_go_source(src):
    stripped = []
    comments_by_line = {}
    lineno = 1
    i = 0
    n = len(src)
    while i < n:
        c = src[i]
        nxt = src[i + 1] if i + 1 < n else ""
        if c == "/" and nxt == "/":
            start = i + 2
            j = start
            while j < n and src[j] != "\n":
                j += 1
            comments_by_line.setdefault(lineno, []).append(src[start:j])
            i = j
            continue
        if c == "/" and nxt == "*":
            j = i + 2
            cur_line = lineno
            buf = []
            while j + 1 < n and not (src[j] == "*" and src[j + 1] == "/"):
                ch = src[j]
                if ch == "\n":
                    comments_by_line.setdefault(cur_line, []).append("".join(buf))
                    buf = []
                    stripped.append("\n")
                    cur_line += 1
                else:
                    buf.append(ch)
                j += 1
            if buf:
                comments_by_line.setdefault(cur_line, []).append("".join(buf))
            i = j + 2 if j + 1 < n else n
            lineno = cur_line
            continue
        if c == '"':
            stripped.append('""')
            i += 1
            while i < n:
                ch = src[i]
                if ch == "\\":
                    i += 2
                    continue
                if ch == '"':
                    i += 1
                    break
                if ch == "\n":
                    stripped.append("\n")
                    lineno += 1
                i += 1
            continue
        if c == "'":
            stripped.append("''")
            i += 1
            while i < n:
                ch = src[i]
                if ch == "\\":
                    i += 2
                    continue
                if ch == "'":
                    i += 1
                    break
                if ch == "\n":
                    stripped.append("\n")
                    lineno += 1
                i += 1
            continue
        if c == "`":
            stripped.append("`")
            i += 1
            while i < n:
                ch = src[i]
                if ch == "\n":
                    stripped.append("\n")
                    lineno += 1
                if ch == "`":
                    i += 1
                    break
                i += 1
            stripped.append("`")
            continue
        stripped.append(c)
        if c == "\n":
            lineno += 1
        i += 1
    return "".join(stripped), comments_by_line

def split_sh_comment(line):
    in_sq = False
    in_dq = False
    i = 0
    n = len(line)
    while i < n:
        ch = line[i]
        if ch == "\\" and not in_sq:
            i += 2
            continue
        if ch == "'" and not in_dq:
            in_sq = not in_sq
        elif ch == '"' and not in_sq:
            in_dq = not in_dq
        elif ch == "#" and not in_sq and not in_dq:
            return line[:i], line[i + 1 :]
        i += 1
    return line, ""

exc_re = re.compile(r"\bspanmd:([a-z0-9-]+)-exception\b(.*)")
kv_re = re.compile(r'([A-Za-z_][A-Za-z0-9_]*)=("([^"]*)"|(\S+))')

def extract_exceptions(rel, comments_by_line, errors):
    valid_by_line = {}
    for lineno in sorted(comments_by_line):
        for ctext in comments_by_line[lineno]:
            m = exc_re.search(ctext)
            if not m:
                continue
            rule = m.group(1)
            tail = m.group(2)
            fields = {}
            for km in kv_re.finditer(tail):
                val = km.group(3) if km.group(3) is not None else km.group(4)
                fields[km.group(1)] = val.strip()
            reason = fields.get("reason", "")
            expires = fields.get("expires", "")
            approved = fields.get("approved", "")
            if not reason or not approved or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", expires):
                errors.append(
                    f"FAIL [exception]: {rel}:{lineno}: malformed spanmd:{rule}-exception; require reason=<why> expires=YYYY-MM-DD approved=<name>"
                )
                continue
            try:
                exp_date = datetime.date.fromisoformat(expires)
            except ValueError:
                errors.append(
                    f"FAIL [exception]: {rel}:{lineno}: invalid expires date {expires!r} on spanmd:{rule}-exception"
                )
                continue
            if exp_date < today:
                errors.append(
                    f"FAIL [exception]: {rel}:{lineno}: spanmd:{rule}-exception expired on {expires} (approved={approved})"
                )
                continue
            valid_by_line.setdefault(lineno, set()).add(rule)
    return valid_by_line

def has_exception(valid_by_line, lineno, *rules):
    present = valid_by_line.get(lineno)
    if not present:
        return False
    return any(r in present for r in rules)

def iter_go_files(include_tests=False):
    for base in ("cmd", "internal"):
        base_dir = os.path.join(root, base)
        if not os.path.isdir(base_dir):
            continue
        for dirpath, _, filenames in os.walk(base_dir):
            for fname in sorted(filenames):
                if not fname.endswith(".go"):
                    continue
                if not include_tests and fname.endswith("_test.go"):
                    continue
                full = os.path.join(dirpath, fname)
                rel = os.path.relpath(full, root).replace(os.sep, "/")
                yield rel, full

i3_re = re.compile(
    r"\b(?:os\.(?:ReadFile|WriteFile|Open|OpenFile|Create|CreateTemp|ReadDir|Mkdir|MkdirAll|MkdirTemp|Remove|RemoveAll|Rename|Stat|Lstat|Chmod|Chown|Lchown|Chtimes|Truncate|Symlink|Link|Readlink|DirFS|OpenRoot|OpenInRoot|CopyFS)"
    r"|filepath\.(?:Walk|WalkDir|EvalSymlinks|Glob)"
    r"|exec\.Command(?:Context)?)\s*\("
)
icon_re = re.compile(r"\b(?:ui|p)\.Icon\s*\(")
select_re = re.compile(r"\.Select\s*\(")
insert_re = re.compile(r"\.Insert\s*\(")
editor_scroll_re = re.compile(r"\b(?:[A-Za-z0-9_]*[Ss]tate|st)\.ScrollTo\s*\(")
dialog_re = re.compile(r"\bmygo\.Dialog\.")
buf_string_re = re.compile(r"\.Buffer\.String\s*\(")
sortfunc_re = re.compile(r"\bslices\.SortFunc\s*\(")
width0_re = re.compile(r"\bWidth\s*\(\s*0\s*\)")
grow1_re = re.compile(r"\bGrow\s*\(\s*1\s*\)")

errors = []
for rel, full in iter_go_files(include_tests=True):
    is_test = rel.endswith("_test.go")
    with open(full, "r", encoding="utf-8") as f:
        orig_text = f.read()
    stripped_text, comments_by_line = scan_go_source(orig_text)
    valid_excs = extract_exceptions(rel, comments_by_line, errors)
    stripped_lines = stripped_text.splitlines()

    if not is_test and rel.startswith(("internal/ui/", "internal/doc/", "cmd/spanmd/")):
        for lineno, line in enumerate(stripped_lines, 1):
            if m := i3_re.search(line):
                if not has_exception(valid_excs, lineno, "i3"):
                    errors.append(f"FAIL [I3]: {rel}:{lineno}: direct FS/exec call {m.group(0).strip()} forbidden outside internal/fs")

    for lineno, line in enumerate(stripped_lines, 1):
        line_comments = " ".join(comments_by_line.get(lineno, []))
        if icon_re.search(line):
            if rel.startswith("internal/render/") or rel.startswith("internal/ui/render_bridge"):
                errors.append(f"FAIL [I6]: {rel}:{lineno}: Icon() forbidden in render/RenderBridge (deadlocks on <text> SVGs)")
            elif "spanmd:allow-non-text-icon" not in line_comments and not has_exception(valid_excs, lineno, "i6"):
                errors.append(f"FAIL [I6]: {rel}:{lineno}: Icon() requires // spanmd:allow-non-text-icon guard or valid spanmd:i6-exception")

    if not is_test and rel.startswith("internal/ui/") and rel != "internal/ui/editor_controller.go":
        for lineno, line in enumerate(stripped_lines, 1):
            line_comments = " ".join(comments_by_line.get(lineno, []))
            if not has_exception(valid_excs, lineno, "pitfall-3"):
                if select_re.search(line) and "SelectAndRefresh" not in line_comments:
                    errors.append(f"FAIL [Pitfall 3]: {rel}:{lineno}: direct .Select() forbidden; route via EditorController.SelectAndRefresh")
                if insert_re.search(line):
                    errors.append(f"FAIL [Pitfall 3]: {rel}:{lineno}: direct .Insert() forbidden; route via EditorController.InsertAtSelectionAndRefresh")
                if editor_scroll_re.search(line):
                    errors.append(f"FAIL [Pitfall 3]: {rel}:{lineno}: direct editor.State.ScrollTo() forbidden; route via EditorController.ScrollToLine")

    if not is_test and rel != "cmd/spanmd/native_dialog.go":
        for lineno, line in enumerate(stripped_lines, 1):
            if dialog_re.search(line) and not has_exception(valid_excs, lineno, "pitfall-19", "pitfall-21"):
                errors.append(f"FAIL [Pitfall 19/21]: {rel}:{lineno}: direct mygo.Dialog.* forbidden; route via openNativeFileDialog in cmd/spanmd/native_dialog.go")

    if not is_test and not rel.startswith("internal/doc/"):
        for lineno, line in enumerate(stripped_lines, 1):
            if buf_string_re.search(line) and not has_exception(valid_excs, lineno, "i2"):
                errors.append(f"FAIL [I2]: {rel}:{lineno}: direct Buffer.String() strips CRLF/MIXED; use sess.SerializedString() for disk bytes or sess.NormalizedSource() for LF text")

    if not is_test:
        for lineno, line in enumerate(stripped_lines, 1):
            if sortfunc_re.search(line) and not has_exception(valid_excs, lineno, "pitfall-23"):
                errors.append(f"FAIL [Pitfall 23]: {rel}:{lineno}: slices.SortFunc causes generic monomorphization bloat; use sort.Slice instead")

    if not is_test and rel == "internal/doc/table_block.go":
        if width0_re.search(stripped_text) and grow1_re.search(stripped_text):
            for lineno, line in enumerate(stripped_lines, 1):
                if width0_re.search(line) and not has_exception(valid_excs, lineno, "pitfall-4"):
                    errors.append(f"FAIL [Pitfall 4]: {rel}:{lineno}: Width(0) combined with Grow(1) forbidden inside table_block.go")

scripts_dir = os.path.join(root, "scripts")
if os.path.isdir(scripts_dir):
    for fname in sorted(os.listdir(scripts_dir)):
        if not fname.endswith(".sh") or fname == "check-gates.sh":
            continue
        rel = f"scripts/{fname}"
        sh_comments = {}
        sh_lines = []
        with open(os.path.join(scripts_dir, fname), "r", encoding="utf-8") as f:
            for lineno, raw_line in enumerate(f, 1):
                code_part, comment_part = split_sh_comment(raw_line.rstrip("\n"))
                sh_lines.append((lineno, code_part))
                if comment_part:
                    sh_comments[lineno] = [comment_part]
        sh_excs = extract_exceptions(rel, sh_comments, errors)
        for lineno, code_part in sh_lines:
            if "mygo_noinspector" in code_part and not has_exception(sh_excs, lineno, "pitfall-23"):
                errors.append(f"FAIL [Pitfall 23]: {rel}:{lineno}: -tags mygo_noinspector disables MYGO_AUTOMATION required by L3 verification")

if errors:
    for err in errors:
        print(err, file=sys.stderr)
    sys.exit(1)
PY

echo "[gate 4/6] Running go vet, pure-Go tests (CGO_ENABLED=0), and race tests (CGO_ENABLED=1)..."
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -count=1 ./...
if [[ "${SKIP_RACE:-0}" != "1" ]]; then
	CGO_ENABLED=1 go test -race -count=1 ./...
fi

echo "[gate 5/6] Building CGO_ENABLED=0 release binaries and checking byte-size SLAs..."
mkdir -p bin
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd ./cmd/spanmd
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd.exe ./cmd/spanmd
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/spanmd-darwin-arm64 ./cmd/spanmd
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/spmdctl ./cmd/spmdctl

check_size() {
	local path="$1"
	local max_bytes="$2"
	local sz
	sz="$(stat -c%s "${path}")"
	local mib
	mib="$(python3 -c "print(f'{${sz}/1048576:.2f}')")"
	echo "  ${path}: ${sz} bytes (${mib} MiB, limit ${max_bytes} bytes)"
	if (( sz > max_bytes )); then
		echo "FAIL [SLA]: ${path} (${sz} B) exceeds limit ${max_bytes} B" >&2
		exit 1
	fi
}

check_size "bin/spanmd" 18874368
check_size "bin/spanmd.exe" 19922944
check_size "bin/spanmd-darwin-arm64" 17825792
check_size "bin/spmdctl" 18874368

echo "[gate 6/6] Checking read-only Rust Golden Oracle archive integrity..."
if [[ -f archive/rust-gpui/Cargo.toml ]]; then
	cargo metadata --manifest-path archive/rust-gpui/Cargo.toml --no-deps --format-version 1 > /dev/null
	if git rev-parse --verify master >/dev/null 2>&1 && [[ "${ALLOW_ARCHIVE_EDIT:-0}" != "1" ]]; then
		DIFF_ARCHIVE="$(git diff --name-only master -- archive/rust-gpui/ || true)"
		STATUS_ARCHIVE="$(git status --porcelain -- archive/rust-gpui/ || true)"
		if [[ -n "${DIFF_ARCHIVE}" || -n "${STATUS_ARCHIVE}" ]]; then
			echo "FAIL [Golden Oracle]: archive/rust-gpui/ must remain read-only until Phase G4 sign-off" >&2
			echo "${DIFF_ARCHIVE}${STATUS_ARCHIVE}" >&2
			exit 1
		fi
	fi
fi

echo "PASS: all SpanMD static, test, cross-build, and Golden Oracle gates succeeded."
