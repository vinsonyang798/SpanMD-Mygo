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
	"maps"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ActionDispatcher executes a named action received over SPANMD_SOCK.
type ActionDispatcher func(ctx context.Context, action string) (any, error)

// Registry stores the double-buffered element bounds, AppStateSnapshot, and action callback.
type Registry struct {
	mu              sync.RWMutex
	snapshot        AppStateSnapshot
	publishedBounds map[string]ElementRecord
	stagingBounds   map[string]ElementRecord
	inFrame         bool
	dispatcher      ActionDispatcher
}

// NewRegistry returns a Registry initialized with DefaultAppStateSnapshot().
func NewRegistry() *Registry {
	return &Registry{
		snapshot:        DefaultAppStateSnapshot(),
		publishedBounds: make(map[string]ElementRecord),
		stagingBounds:   make(map[string]ElementRecord),
	}
}

// Snapshot returns a deep-cloned snapshot of the current state.
func (r *Registry) Snapshot() AppStateSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshot.Clone()
}

// UpdateState mutates the snapshot in place while holding the write lock.
func (r *Registry) UpdateState(fn func(*AppStateSnapshot)) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(&r.snapshot)
	if r.snapshot.OpenTabs == nil {
		r.snapshot.OpenTabs = []string{}
	}
}

// SetState replaces the current snapshot while keeping FrameSeq monotonic.
func (r *Registry) SetState(s AppStateSnapshot) {
	next := s.Clone()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshot.FrameSeq > next.FrameSeq {
		next.FrameSeq = r.snapshot.FrameSeq
	}
	r.snapshot = next
}

// BeginFrame begins collecting updated bounds in the staging buffer without
// disturbing published bounds for concurrent readers.
func (r *Registry) BeginFrame() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.stagingBounds)
	r.inFrame = true
}

// RecordBounds records logical bounds into the staging buffer when inside a frame,
// or directly into published bounds outside a frame.
func (r *Registry) RecordBounds(semanticID, role string, bounds LogicalBounds) {
	rec := ElementRecord{
		SemanticID: semanticID,
		Role:       role,
		Bounds:     bounds,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFrame {
		r.stagingBounds[semanticID] = rec
		return
	}
	r.publishedBounds[semanticID] = rec
}

// CommitFrame atomically publishes all staged bounds (pruning unmounted elements)
// and increments FrameSeq monotonically, returning the new FrameSeq.
func (r *Registry) CommitFrame() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFrame {
		next := make(map[string]ElementRecord, len(r.stagingBounds))
		maps.Copy(next, r.stagingBounds)
		r.publishedBounds = next
		clear(r.stagingBounds)
		r.inFrame = false
	}
	r.snapshot.FrameSeq++
	return r.snapshot.FrameSeq
}

// ReplaceBounds atomically replaces all published bounds with records and increments FrameSeq.
func (r *Registry) ReplaceBounds(records []ElementRecord) uint64 {
	next := make(map[string]ElementRecord, len(records))
	for _, rec := range records {
		if rec.SemanticID == "" {
			continue
		}
		next[rec.SemanticID] = rec
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.publishedBounds = next
	clear(r.stagingBounds)
	r.inFrame = false
	r.snapshot.FrameSeq++
	return r.snapshot.FrameSeq
}

func sortElementRecords(out []ElementRecord) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].SemanticID != out[j].SemanticID {
			return out[i].SemanticID < out[j].SemanticID
		}
		return out[i].Role < out[j].Role
	})
}

// ListBounds returns a sorted slice of all published ElementRecords (never nil).
func (r *Registry) ListBounds() []ElementRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ElementRecord, 0, len(r.publishedBounds))
	for _, rec := range r.publishedBounds {
		out = append(out, rec)
	}
	sortElementRecords(out)
	return out
}

// GetBounds retrieves one published ElementRecord by SemanticID.
func (r *Registry) GetBounds(semanticID string) (ElementRecord, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.publishedBounds[semanticID]
	return rec, ok
}

// SetActionDispatcher installs the callback invoked for `dispatch_action` commands.
func (r *Registry) SetActionDispatcher(fn ActionDispatcher) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dispatcher = fn
}

// HasActionDispatcher reports whether an ActionDispatcher is currently installed.
func (r *Registry) HasActionDispatcher() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dispatcher != nil
}

// DispatchAction invokes the registered dispatcher outside the registry lock so callbacks
// may freely call CommitFrame, UpdateState, or SetState without deadlocking.
func (r *Registry) DispatchAction(ctx context.Context, action string) (any, error) {
	r.mu.RLock()
	fn := r.dispatcher
	r.mu.RUnlock()
	if fn == nil {
		return nil, errors.New("no action dispatcher registered")
	}
	return fn(ctx, action)
}

// BridgeConfig configures StartBridge.
type BridgeConfig struct {
	Endpoint    string
	Registry    *Registry
	MyGo        MyGoBackend
	CaptureFunc func(ctx context.Context) (*CapturePayload, error)
	IdleTimeout time.Duration
}

// Bridge serves SpanMD's SPANMD_SOCK NDJSON protocol backed by Registry and MyGoBackend.
type Bridge struct {
	endpoint    string
	boundAddr   string
	isFSUnix    bool
	registry    *Registry
	mygo        MyGoBackend
	captureFunc func(ctx context.Context) (*CapturePayload, error)
	idleTimeout time.Duration
	listener    net.Listener

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}

	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

// StartBridge binds the automation socket synchronously and starts serving requests.
func StartBridge(cfg BridgeConfig) (*Bridge, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = DefaultSocketEndpoint()
	}
	reg := cfg.Registry
	if reg == nil {
		reg = NewRegistry()
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 3 * time.Second
	}

	ln, boundAddr, isFSUnix, err := listenEndpoint(endpoint)
	if err != nil {
		return nil, err
	}

	b := &Bridge{
		endpoint:    boundAddr,
		boundAddr:   boundAddr,
		isFSUnix:    isFSUnix,
		registry:    reg,
		mygo:        cfg.MyGo,
		captureFunc: cfg.CaptureFunc,
		idleTimeout: idleTimeout,
		listener:    ln,
		conns:       make(map[net.Conn]struct{}),
	}
	b.wg.Add(1)
	go b.acceptLoop()
	return b, nil
}

// Endpoint returns the configured SPANMD_SOCK endpoint string.
func (b *Bridge) Endpoint() string {
	return b.endpoint
}

// Registry returns the backing Registry used by this Bridge.
func (b *Bridge) Registry() *Registry {
	return b.registry
}

func (b *Bridge) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			b.mu.Lock()
			closed := b.closed
			b.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}

		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			_ = conn.Close()
			return
		}
		b.conns[conn] = struct{}{}
		b.wg.Add(1)
		b.mu.Unlock()

		go b.handleConn(conn)
	}
}

func (b *Bridge) untrackConn(conn net.Conn) {
	b.mu.Lock()
	delete(b.conns, conn)
	b.mu.Unlock()
	_ = conn.Close()
}

func (b *Bridge) handleConn(conn net.Conn) {
	defer b.wg.Done()
	defer b.untrackConn(conn)

	reader := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := readNDJSONLine(reader, MaxMessageBytes)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				b.mu.Lock()
				closed := b.closed
				b.mu.Unlock()
				if !closed {
					_ = b.writeResponse(conn, ErrorResponse(fmt.Sprintf("invalid request stream: %v", err)))
				}
			}
			return
		}

		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}

		var resp Response
		var req Request
		if err := json.Unmarshal(trimmed, &req); err != nil {
			resp = ErrorResponse(fmt.Sprintf("invalid request JSON: %v", err))
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), DefaultDialTimeout)
			resp = b.HandleRequest(ctx, req)
			cancel()
		}

		if err := b.writeResponse(conn, resp); err != nil {
			return
		}
	}
}

func (b *Bridge) writeResponse(conn net.Conn, resp Response) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		fallback, _ := json.Marshal(ErrorResponse(fmt.Sprintf("failed to encode response: %v", err)))
		payload = fallback
	}
	payload = append(payload, '\n')
	_, err = conn.Write(payload)
	return err
}

func (b *Bridge) mergedBounds(ctx context.Context) ([]ElementRecord, error) {
	regRecords := b.registry.ListBounds()
	merged := make(map[string]ElementRecord, len(regRecords))
	for _, rec := range regRecords {
		merged[rec.SemanticID] = rec
	}

	if b.mygo != nil {
		tree, err := b.mygo.Tree(ctx, 0)
		if err != nil {
			if len(merged) == 0 {
				return nil, fmt.Errorf("query MyGo automation tree: %w", err)
			}
		} else {
			for _, rec := range ExtractSemanticBounds(tree) {
				merged[rec.SemanticID] = rec
			}
		}
	}

	out := make([]ElementRecord, 0, len(merged))
	for _, rec := range merged {
		out = append(out, rec)
	}
	sortElementRecords(out)
	return out, nil
}

func (b *Bridge) settleMyGo(ctx context.Context) error {
	if b.mygo == nil {
		return nil
	}
	idleTimeout := b.idleTimeout
	if idleTimeout <= 0 || idleTimeout > 250*time.Millisecond {
		idleTimeout = 250 * time.Millisecond
	}
	err := b.mygo.Idle(ctx, 0, idleTimeout)
	if err == nil {
		return nil
	}
	var me *MyGoError
	if errors.As(err, &me) && me.Code == "timeout" {
		_, treeErr := b.mygo.Tree(ctx, 0)
		return treeErr
	}
	return err
}

// HandleRequest executes one decoded automation Request synchronously.
func (b *Bridge) HandleRequest(ctx context.Context, req Request) Response {
	switch req.Cmd {
	case CmdPing:
		return OKResponse(PingPayload{
			Pong:            true,
			ProtocolVersion: ProtocolVersion,
		})

	case CmdGetState:
		return OKResponse(b.registry.Snapshot())

	case CmdListBounds:
		records, err := b.mergedBounds(ctx)
		if err != nil {
			return ErrorResponse(err.Error())
		}
		return OKResponse(records)

	case CmdGetBounds:
		if strings.TrimSpace(req.SemanticID) == "" {
			return ErrorResponse("missing semantic_id")
		}
		records, err := b.mergedBounds(ctx)
		if err != nil {
			return ErrorResponse(err.Error())
		}
		for _, rec := range records {
			if rec.SemanticID == req.SemanticID {
				return OKResponse(rec)
			}
		}
		return ErrorResponse(fmt.Sprintf("semantic_id not found in current frame: %s", req.SemanticID))

	case CmdDispatchAction:
		action := strings.TrimSpace(req.Action)
		if action == "" {
			return ErrorResponse("missing action")
		}
		if b.registry.HasActionDispatcher() {
			res, err := b.registry.DispatchAction(ctx, action)
			if err != nil {
				return ErrorResponse(err.Error())
			}
			if action == ActionWindowForceRepaint && b.mygo != nil {
				if err := b.settleMyGo(ctx); err != nil {
					return ErrorResponse(fmt.Sprintf("window.force_repaint settle failed: %v", err))
				}
			}
			if res == nil {
				res = map[string]any{"dispatched": action}
			}
			return OKResponse(res)
		}
		if action == ActionWindowForceRepaint {
			if err := b.settleMyGo(ctx); err != nil {
				return ErrorResponse(fmt.Sprintf("window.force_repaint settle failed: %v", err))
			}
			nextSeq := b.registry.CommitFrame()
			return OKResponse(map[string]any{
				"dispatched": action,
				"frame_seq":  nextSeq,
				"settled":    b.mygo != nil,
			})
		}
		return ErrorResponse("no action dispatcher registered")

	case CmdCapture:
		var (
			payload *CapturePayload
			err     error
		)
		switch {
		case b.captureFunc != nil:
			payload, err = b.captureFunc(ctx)
		case b.mygo != nil:
			if err = b.settleMyGo(ctx); err != nil {
				return ErrorResponse(fmt.Sprintf("capture settle failed: %v", err))
			}
			payload, err = b.mygo.Capture(ctx, 0)
		default:
			return ErrorResponse("capture backend not configured")
		}
		if err != nil {
			return ErrorResponse(fmt.Sprintf("capture failed: %v", err))
		}
		if payload == nil || !HasPNGSignature(payload.PNG) {
			return ErrorResponse("capture returned invalid PNG payload")
		}
		copied := CapturePayload{
			PNG:    slices.Clone(payload.PNG),
			Width:  payload.Width,
			Height: payload.Height,
		}
		if copied.Width <= 0 || copied.Height <= 0 {
			cfg, cfgErr := png.DecodeConfig(bytes.NewReader(copied.PNG))
			if cfgErr != nil {
				return ErrorResponse(fmt.Sprintf("decode captured PNG dimensions: %v", cfgErr))
			}
			copied.Width = cfg.Width
			copied.Height = cfg.Height
		}
		return OKResponse(copied)

	default:
		return ErrorResponse(fmt.Sprintf("unknown command: %s", req.Cmd))
	}
}

// Close stops accepting connections, closes active clients, waits for goroutines to exit,
// and cleans up any filesystem Unix socket path.
func (b *Bridge) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		for conn := range b.conns {
			_ = conn.Close()
		}
		b.mu.Unlock()

		if b.listener != nil {
			if err := b.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				b.closeErr = err
			}
		}

		b.wg.Wait()

		if b.isFSUnix {
			if err := os.Remove(b.boundAddr); err != nil && !errors.Is(err, os.ErrNotExist) && b.closeErr == nil {
				b.closeErr = err
			}
		}
	})
	return b.closeErr
}
