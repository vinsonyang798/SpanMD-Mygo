package automation

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type MyGoError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *MyGoError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

type MyGoNodeID string

func (id *MyGoNodeID) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*id = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*id = MyGoNodeID(s)
		return nil
	}
	*id = MyGoNodeID(string(trimmed))
	return nil
}

type MyGoRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type MyGoNode struct {
	ID              MyGoNodeID `json:"id"`
	Parent          MyGoNodeID `json:"parent,omitempty"`
	Role            string     `json:"role"`
	Key             any        `json:"key,omitempty"`
	Label           string     `json:"label,omitempty"`
	Value           string     `json:"value,omitempty"`
	Bounds          MyGoRect   `json:"bounds"`
	States          []string   `json:"states,omitempty"`
	Actions         []string   `json:"actions,omitempty"`
	RoleDescription string     `json:"roleDescription,omitempty"`
}

type MyGoTreeResult struct {
	Window        int        `json:"window"`
	Focus         MyGoNodeID `json:"focus,omitempty"`
	Nodes         []MyGoNode `json:"nodes"`
	Announcements []string   `json:"announcements,omitempty"`
}

type MyGoWindowInfo struct {
	ID            int      `json:"id"`
	Title         string   `json:"title"`
	Kind          string   `json:"kind"`
	URL           string   `json:"url,omitempty"`
	Bounds        MyGoRect `json:"bounds"`
	ContentBounds MyGoRect `json:"contentBounds"`
	Focused       bool     `json:"focused"`
	Visible       bool     `json:"visible"`
}

type MyGoBackend interface {
	Tree(ctx context.Context, window int) (*MyGoTreeResult, error)
	Idle(ctx context.Context, window int, timeout time.Duration) error
	Capture(ctx context.Context, window int) (*CapturePayload, error)
}

type mygoRPCRequest struct {
	ID     uint64 `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type mygoRPCResponse struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *MyGoError      `json:"error,omitempty"`
}

type MyGoClient struct {
	endpoint string
	timeout  time.Duration
	nextID   atomic.Uint64

	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
}

func NewMyGoClient(endpoint string) *MyGoClient {
	return &MyGoClient{
		endpoint: strings.TrimSpace(endpoint),
		timeout:  DefaultDialTimeout,
	}
}

func (c *MyGoClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *MyGoClient) closeLocked() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.reader = nil
	return err
}

func (c *MyGoClient) call(ctx context.Context, method string, params, out any) error {
	if c.endpoint == "" {
		return errors.New("empty MyGo automation endpoint")
	}
	reqID := c.nextID.Add(1)
	wireReq, err := json.Marshal(mygoRPCRequest{
		ID:     reqID,
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("marshal MyGo %s request: %w", method, err)
	}
	wireReq = append(wireReq, '\n')

	c.mu.Lock()
	defer c.mu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		reused := c.conn != nil
		if !reused {
			conn, dialErr := dialEndpoint(ctx, c.endpoint)
			if dialErr != nil {
				return dialErr
			}
			c.conn = conn
			c.reader = bufio.NewReaderSize(conn, 64*1024)
		}

		if err := c.conn.SetDeadline(contextDeadline(ctx, c.timeout)); err != nil {
			_ = c.closeLocked()
			return fmt.Errorf("set MyGo deadline: %w", err)
		}

		if _, err := c.conn.Write(wireReq); err != nil {
			_ = c.closeLocked()
			if reused && attempt == 0 {
				continue
			}
			return fmt.Errorf("write MyGo %s request: %w", method, err)
		}

		line, err := readNDJSONLine(c.reader, MaxMessageBytes)
		if err != nil {
			_ = c.closeLocked()
			if reused && attempt == 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
				continue
			}
			return fmt.Errorf("read MyGo %s response: %w", method, err)
		}

		var resp mygoRPCResponse
		if err := json.Unmarshal(line, &resp); err != nil {
			_ = c.closeLocked()
			return fmt.Errorf("decode MyGo %s response: %w", method, err)
		}
		if resp.ID != 0 && resp.ID != reqID {
			_ = c.closeLocked()
			return fmt.Errorf("MyGo %s response id mismatch: got %d want %d", method, resp.ID, reqID)
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && !bytes.Equal(resp.Result, []byte("null")) {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode MyGo %s result: %w", method, err)
			}
		}
		return nil
	}
	return fmt.Errorf("MyGo %s failed after reconnect retry", method)
}

func (c *MyGoClient) Windows(ctx context.Context) ([]MyGoWindowInfo, error) {
	var res struct {
		Windows []MyGoWindowInfo `json:"windows"`
	}
	if err := c.call(ctx, "windows", struct{}{}, &res); err != nil {
		return nil, err
	}
	if res.Windows == nil {
		return []MyGoWindowInfo{}, nil
	}
	return res.Windows, nil
}

// Tree reads the settled accessibility tree of window (0 selects focused/first).
func (c *MyGoClient) Tree(ctx context.Context, window int) (*MyGoTreeResult, error) {
	var res MyGoTreeResult
	if err := c.call(ctx, "tree", struct {
		Window int `json:"window"`
	}{Window: window}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *MyGoClient) Idle(ctx context.Context, window int, timeout time.Duration) error {
	timeoutMs := int(timeout.Milliseconds())
	if timeout > 0 && timeoutMs == 0 {
		timeoutMs = 1
	}
	return c.call(ctx, "idle", struct {
		Window  int `json:"window"`
		Timeout int `json:"timeout"`
	}{
		Window:  window,
		Timeout: timeoutMs,
	}, nil)
}

func (c *MyGoClient) Capture(ctx context.Context, window int) (*CapturePayload, error) {
	var res CapturePayload
	if err := c.call(ctx, "capture", struct {
		Window int `json:"window"`
	}{Window: window}, &res); err != nil {
		return nil, err
	}
	if !HasPNGSignature(res.PNG) {
		return nil, errors.New("MyGo capture did not return valid PNG data")
	}
	if res.Width <= 0 || res.Height <= 0 {
		cfg, err := png.DecodeConfig(bytes.NewReader(res.PNG))
		if err != nil {
			return nil, fmt.Errorf("decode captured PNG header: %w", err)
		}
		res.Width = cfg.Width
		res.Height = cfg.Height
	}
	return &res, nil
}

func isSemanticKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func ExtractSemanticBounds(tree *MyGoTreeResult) []ElementRecord {
	if tree == nil || len(tree.Nodes) == 0 {
		return []ElementRecord{}
	}
	byID := make(map[string]ElementRecord, len(tree.Nodes))
	for _, node := range tree.Nodes {
		key, ok := node.Key.(string)
		if !ok || !isSemanticKey(key) {
			continue
		}
		rec := ElementRecord{
			SemanticID: key,
			Role:       node.Role,
			Bounds: LogicalBounds{
				X:      float32(node.Bounds.X),
				Y:      float32(node.Bounds.Y),
				Width:  float32(node.Bounds.Width),
				Height: float32(node.Bounds.Height),
			},
		}
		if prev, exists := byID[key]; exists {
			if prev.Bounds.IsNonEmpty() && !rec.Bounds.IsNonEmpty() {
				continue
			}
			if prev.Bounds.IsNonEmpty() && rec.Bounds.IsNonEmpty() {
				continue
			}
		}
		byID[key] = rec
	}
	out := make([]ElementRecord, 0, len(byID))
	for _, rec := range byID {
		out = append(out, rec)
	}
	sortElementRecords(out)
	return out
}
