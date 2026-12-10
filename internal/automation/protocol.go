package automation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	CmdPing           = "ping"
	CmdGetState       = "get_state"
	CmdListBounds     = "list_bounds"
	CmdGetBounds      = "get_bounds"
	CmdDispatchAction = "dispatch_action"
	CmdCapture        = "capture"

	StatusOK    = "ok"
	StatusError = "error"

	// MaxMessageBytes caps single NDJSON messages (supports full lossless PNG captures).
	MaxMessageBytes = 32 << 20

	// DefaultDialTimeout bounds dial/RPC calls when the caller passes a context without deadline.
	DefaultDialTimeout = 5 * time.Second
)

// PNGSignature is the standard 8-byte PNG file header.
var PNGSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

var pngHeaderBytes = [...]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// HasPNGSignature reports whether b starts with the 8-byte PNG magic header.
func HasPNGSignature(b []byte) bool {
	return len(b) >= len(pngHeaderBytes) && bytes.Equal(b[:len(pngHeaderBytes)], pngHeaderBytes[:])
}

// LogicalBounds holds window-local logical pixel coordinates matching the Rust Golden Oracle.
type LogicalBounds struct {
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	Width  float32 `json:"width"`
	Height float32 `json:"height"`
}

// IsNonEmpty reports whether both Width and Height are strictly positive.
func (b LogicalBounds) IsNonEmpty() bool {
	return b.Width > 0 && b.Height > 0
}

// ElementRecord describes one introspectable UI element and its logical bounds.
type ElementRecord struct {
	SemanticID string        `json:"semantic_id"`
	Role       string        `json:"role"`
	Bounds     LogicalBounds `json:"bounds"`
}

// AppStateSnapshot mirrors the Rust Golden Oracle snapshot schema verbatim across all 23 fields.
type AppStateSnapshot struct {
	WindowTitle       string   `json:"window_title"`
	ActiveFile        *string  `json:"active_file"`
	LineEnding        string   `json:"line_ending"`
	EditorMode        string   `json:"editor_mode"`
	CursorLine        int      `json:"cursor_line"`
	CursorCol         int      `json:"cursor_col"`
	BlockCount        int      `json:"block_count"`
	Dirty             bool     `json:"dirty"`
	FrameSeq          uint64   `json:"frame_seq"`
	LastError         *string  `json:"last_error"`
	OpenTabs          []string `json:"open_tabs"`
	OutlineCount      int      `json:"outline_count"`
	ScrollOffsetY     float32  `json:"scroll_offset_y"`
	SearchOpen        bool     `json:"search_open"`
	SearchQuery       string   `json:"search_query"`
	SearchMatchCount  int      `json:"search_match_count"`
	SearchActiveMatch int      `json:"search_active_match"`
	SelectionLen      int      `json:"selection_len"`
	CanUndo           bool     `json:"can_undo"`
	CanRedo           bool     `json:"can_redo"`
	ActiveBlockIndex  *int     `json:"active_block_index"`
	IMEMarkedText     *string  `json:"ime_marked_text"`
	PreviewSyncBlock  *int     `json:"preview_sync_block"`
}

// DefaultAppStateSnapshot returns an initialized baseline snapshot matching Rust Default.
func DefaultAppStateSnapshot() AppStateSnapshot {
	return AppStateSnapshot{
		LineEnding: "LF",
		EditorMode: "read",
		OpenTabs:   []string{},
	}
}

// Clone returns a deep copy of s with non-nil OpenTabs.
func (s AppStateSnapshot) Clone() AppStateSnapshot {
	out := s
	out.ActiveFile = cloneStringPtr(s.ActiveFile)
	out.LastError = cloneStringPtr(s.LastError)
	out.ActiveBlockIndex = cloneIntPtr(s.ActiveBlockIndex)
	out.IMEMarkedText = cloneStringPtr(s.IMEMarkedText)
	out.PreviewSyncBlock = cloneIntPtr(s.PreviewSyncBlock)
	if s.OpenTabs == nil {
		out.OpenTabs = []string{}
	} else {
		out.OpenTabs = make([]string, len(s.OpenTabs))
		copy(out.OpenTabs, s.OpenTabs)
	}
	return out
}

// MarshalJSON guarantees OpenTabs serializes as `[]` rather than `null`.
func (s AppStateSnapshot) MarshalJSON() ([]byte, error) {
	type rawSnapshot AppStateSnapshot
	raw := rawSnapshot(s)
	if raw.OpenTabs == nil {
		raw.OpenTabs = []string{}
	}
	return json.Marshal(raw)
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// PingPayload is returned by `ping`.
type PingPayload struct {
	Pong            bool `json:"pong"`
	ProtocolVersion int  `json:"protocol_version"`
}

// CapturePayload is returned by `capture`.
type CapturePayload struct {
	PNG    []byte `json:"png"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// Request is a client-to-server NDJSON automation command.
type Request struct {
	Cmd        string `json:"cmd"`
	SemanticID string `json:"semantic_id,omitempty"`
	Action     string `json:"action,omitempty"`
}

// Response is a server-to-client NDJSON automation reply.
type Response struct {
	Status  string          `json:"status"`
	Data    json.RawMessage `json:"data,omitempty"`
	Message string          `json:"message,omitempty"`
}

// OKResponse serializes data into an ok Response.
func OKResponse(data any) Response {
	raw, err := json.Marshal(data)
	if err != nil {
		return ErrorResponse(fmt.Sprintf("failed to encode response payload: %v", err))
	}
	return Response{
		Status: StatusOK,
		Data:   raw,
	}
}

// ErrorResponse constructs an error Response with msg.
func ErrorResponse(msg string) Response {
	return Response{
		Status:  StatusError,
		Message: msg,
	}
}

// DefaultSocketEndpoint returns the platform-appropriate default SPANMD_SOCK path.
func DefaultSocketEndpoint() string {
	pid := os.Getpid()
	if runtime.GOOS != "windows" {
		if dir := strings.TrimRight(os.Getenv("XDG_RUNTIME_DIR"), "/"); dir != "" {
			return fmt.Sprintf("%s/spanmd-%d.sock", dir, pid)
		}
		return fmt.Sprintf("/tmp/spanmd-%d.sock", pid)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("spanmd-%d.sock", pid))
}

func parseEndpoint(endpoint string) (network, addr string, isFSUnix bool, err error) {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return "", "", false, errors.New("empty automation socket endpoint")
	}
	if tcpAddr, ok := strings.CutPrefix(trimmed, "tcp:"); ok {
		if tcpAddr == "" {
			return "", "", false, errors.New("empty tcp automation endpoint")
		}
		return "tcp", tcpAddr, false, nil
	}
	if strings.HasPrefix(trimmed, "@") {
		if len(trimmed) == 1 {
			return "", "", false, errors.New("empty abstract unix automation endpoint")
		}
		return "unix", trimmed, false, nil
	}
	return "unix", trimmed, true, nil
}

func contextDeadline(ctx context.Context, fallback time.Duration) time.Time {
	if ctx != nil {
		if d, ok := ctx.Deadline(); ok {
			return d
		}
	}
	if fallback <= 0 {
		fallback = DefaultDialTimeout
	}
	return time.Now().Add(fallback)
}

func dialEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	network, addr, _, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), DefaultDialTimeout)
		defer cancel()
	} else if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultDialTimeout)
		defer cancel()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("connect automation endpoint %q: %w", endpoint, err)
	}
	return conn, nil
}

func listenEndpoint(endpoint string) (ln net.Listener, isFSUnix bool, err error) {
	network, addr, isFSUnix, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, false, err
	}
	if network == "tcp" {
		ln, err = net.Listen("tcp", addr)
		if err != nil {
			return nil, false, fmt.Errorf("listen automation endpoint %q: %w", endpoint, err)
		}
		return ln, false, nil
	}
	if isFSUnix {
		parent := filepath.Dir(addr)
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return nil, false, fmt.Errorf("create socket parent dir %q: %w", parent, err)
			}
		}
		if fi, statErr := os.Lstat(addr); statErr == nil {
			switch {
			case fi.Mode()&os.ModeSocket != 0:
				probe, dialErr := net.DialTimeout("unix", addr, 50*time.Millisecond)
				if dialErr == nil {
					_ = probe.Close()
					return nil, false, fmt.Errorf("another process is listening on %q", addr)
				}
				if rmErr := os.Remove(addr); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return nil, false, fmt.Errorf("remove stale socket %q: %w", addr, rmErr)
				}
			case !fi.IsDir() && strings.HasSuffix(strings.ToLower(addr), ".sock") && fi.Size() < 1024:
				if rmErr := os.Remove(addr); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return nil, false, fmt.Errorf("remove stale socket placeholder %q: %w", addr, rmErr)
				}
			default:
				return nil, false, fmt.Errorf("%q exists and is not a socket", addr)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, false, fmt.Errorf("stat socket %q: %w", addr, statErr)
		}
		ln, err = listenUnixEndpoint(addr)
		if err != nil {
			return nil, false, fmt.Errorf("listen automation socket %q: %w", endpoint, err)
		}
		return ln, true, nil
	}

	ln, err = net.Listen("unix", addr)
	if err != nil {
		return nil, false, fmt.Errorf("listen automation socket %q: %w", endpoint, err)
	}
	return ln, false, nil
}

// readNDJSONLine reads a single newline-delimited message capped at maxBytes.
func readNDJSONLine(r *bufio.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxMessageBytes
	}
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > 0 {
			if int64(len(line))+int64(len(frag)) > maxBytes {
				return nil, fmt.Errorf("NDJSON frame exceeds %d bytes", maxBytes)
			}
			line = append(line, frag...)
		}
		if err == nil {
			return bytes.TrimRight(line, "\r\n"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				return trimmed, nil
			}
			return nil, io.EOF
		}
		return nil, err
	}
}

// SendRequest sends one NDJSON Request to endpoint and reads its Response.
func SendRequest(ctx context.Context, endpoint string, req Request) (Response, error) {
	if strings.TrimSpace(req.Cmd) == "" {
		return Response{}, errors.New("empty automation request command")
	}
	conn, err := dialEndpoint(ctx, endpoint)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = conn.Close() }()

	if err := conn.SetDeadline(contextDeadline(ctx, DefaultDialTimeout)); err != nil {
		return Response{}, fmt.Errorf("set automation deadline: %w", err)
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("marshal request: %w", err)
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return Response{}, fmt.Errorf("write request: %w", err)
	}

	reader := bufio.NewReaderSize(conn, 64*1024)
	line, err := readNDJSONLine(reader, MaxMessageBytes)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return Response{}, errors.New("automation server closed connection without a response")
		}
		return Response{}, fmt.Errorf("read response: %w", err)
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return Response{}, errors.New("automation server returned empty response line")
	}

	var resp Response
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return Response{}, fmt.Errorf("decode automation response: %w", err)
	}
	return resp, nil
}

// ParseAutomationSockArg extracts --automation-sock from CLI arguments or falls back to SPANMD_SOCK.
func ParseAutomationSockArg(args []string, getenv func(string) string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == "--automation-sock" {
			if i+1 < len(args) && strings.TrimSpace(args[i+1]) != "" {
				return strings.TrimSpace(args[i+1])
			}
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--automation-sock="); ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val)
		}
	}
	if getenv != nil {
		return strings.TrimSpace(getenv(EnvAutomationSock))
	}
	return ""
}

// DeriveMyGoSocketPath computes the companion MYGO_AUTOMATION socket endpoint for spanmdSock
// while staying strictly below the Unix sun_path length limit (~104 bytes on macOS, 108 on Linux).
func DeriveMyGoSocketPath(spanmdSock string) string {
	trimmed := strings.TrimSpace(spanmdSock)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(trimmed, "tcp:") && !strings.HasPrefix(trimmed, "@") {
		base := strings.TrimSuffix(trimmed, ".sock")
		candidate := base + ".mygo.sock"
		if len(candidate) <= 98 {
			return candidate
		}
	}
	sum := sha256.Sum256([]byte(trimmed))
	dir := os.TempDir()
	if len(dir) > 60 {
		dir = "/tmp"
	}
	return filepath.Join(dir, "spmd-m-"+hex.EncodeToString(sum[:6])+".sock")
}

func withEnvVars(environ []string, overrides map[string]string) []string {
	out := make([]string, 0, len(environ)+len(overrides))
	seen := make(map[string]struct{}, len(overrides))
	for _, entry := range environ {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if v, replace := overrides[k]; replace {
				if _, dup := seen[k]; !dup {
					out = append(out, k+"="+v)
					seen[k] = struct{}{}
				}
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		if _, ok := seen[k]; !ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}
