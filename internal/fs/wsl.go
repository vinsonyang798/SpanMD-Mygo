package fs

import (
	"bytes"
	"context"
	"encoding/binary"
	"os/exec"
	"path"
	"strings"
	"time"
	"unicode/utf16"
)

const wslEnumTimeout = 2 * time.Second

// WinUncWslFs routes Windows WSL2 UNC paths (`\\wsl.localhost\<Distro>\...`) through
// LocalFs while enforcing WSL root-relative asset mapping and PollWatcher fallback.
type WinUncWslFs struct {
	*LocalFs
}

// NewWinUncWslFs constructs a WorkspaceFs configured for WSL2 UNC paths.
func NewWinUncWslFs(pollInterval time.Duration) *WinUncWslFs {
	return &WinUncWslFs{
		LocalFs: &LocalFs{PollInterval: ClampPollInterval(pollInterval)},
	}
}

// ResolveWslRootRelativeAsset maps a root-relative Markdown link (`/assets/fig.png`) inside a
// WSL2 document (`\\wsl.localhost\<Distro>\...` or `\\wsl$\<Distro>\...`) onto the distro root
// rather than falling back to the Windows host drive.
func ResolveWslRootRelativeAsset(docPath, relFromRoot string) (string, bool) {
	uncRoot, _, ok := ParseWslUncRoot(docPath)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimLeft(strings.ReplaceAll(relFromRoot, `\`, `/`), `/`)
	cleaned := path.Clean("/" + trimmed)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "." {
		return uncRoot, true
	}
	return uncRoot + `\` + strings.ReplaceAll(rel, "/", `\`), true
}

// DecodeWslOutput parses `wsl.exe -l -q` stdout supporting both UTF-16LE (Windows default) and UTF-8.
func DecodeWslOutput(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}

	var decoded string
	hasUTF16BOM := len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE
	hasUTF8BOM := len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF
	looksUTF16LE := hasUTF16BOM || (!hasUTF8BOM && len(raw)%2 == 0 && bytes.IndexByte(raw, 0) >= 0)

	if looksUTF16LE {
		data := raw
		if hasUTF16BOM {
			data = data[2:]
		}
		if len(data)%2 == 1 {
			data = data[:len(data)-1]
		}
		u16 := make([]uint16, len(data)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(data[i*2:])
		}
		decoded = string(utf16.Decode(u16))
	} else {
		data := raw
		if hasUTF8BOM {
			data = data[3:]
		}
		decoded = string(data)
	}

	decoded = strings.ReplaceAll(decoded, "\x00", "")
	lines := strings.Split(decoded, "\n")
	var distros []string
	for _, line := range lines {
		name := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if name != "" {
			distros = append(distros, name)
		}
	}
	return distros
}

type wslExecFunc func(ctx context.Context) ([]byte, error)

var defaultWslExec wslExecFunc = func(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "wsl.exe", "-l", "-q")
	return cmd.Output()
}

// ListWslDistros enumerates installed WSL2 distributions with a strict 2-second timeout ceiling
// so cold-starting or hung distributions never block callers.
func ListWslDistros(ctx context.Context) ([]string, error) {
	return listWslDistrosWith(ctx, defaultWslExec)
}

func listWslDistrosWith(ctx context.Context, runner wslExecFunc) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, wslEnumTimeout)
	defer cancel()

	raw, err := runner(runCtx)
	if err != nil {
		return nil, classifyIOErr("ListWslDistros", "wsl.exe", err)
	}
	return DecodeWslOutput(raw), nil
}
