//go:build windows

package automation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	winPipeAccessDuplex        uint32 = 0x00000003
	winFileFlagOverlapped      uint32 = 0x40000000
	winFileFlagFirstPipeInstance uint32 = 0x00080000
	winPipeTypeByte            uint32 = 0x00000000
	winPipeReadmodeByte        uint32 = 0x00000000
	winPipeWait                uint32 = 0x00000000
	winPipeRejectRemoteClients uint32 = 0x00000008
	winPipeUnlimitedInstances  uint32 = 255
	winPipeBufferBytes         uint32 = 64 * 1024

	winErrPipeBusy      syscall.Errno = 231
	winErrNoData        syscall.Errno = 232
	winErrPipeConnected syscall.Errno = 535
	winErrPipeListening syscall.Errno = 536
)

var (
	kernel32DLL             = syscall.NewLazyDLL("kernel32.dll")
	procCreateNamedPipeW    = kernel32DLL.NewProc("CreateNamedPipeW")
	procConnectNamedPipe    = kernel32DLL.NewProc("ConnectNamedPipe")
	procWaitNamedPipeW      = kernel32DLL.NewProc("WaitNamedPipeW")
	procCreateEventW        = kernel32DLL.NewProc("CreateEventW")
	procSetEvent            = kernel32DLL.NewProc("SetEvent")
	procResetEvent          = kernel32DLL.NewProc("ResetEvent")
	procWaitForMultipleObjs = kernel32DLL.NewProc("WaitForMultipleObjects")
	procGetOverlappedResult = kernel32DLL.NewProc("GetOverlappedResult")
)

type winPipeAddr string

func (a winPipeAddr) Network() string { return "pipe" }
func (a winPipeAddr) String() string  { return string(a) }

func winCreateManualEvent() (syscall.Handle, error) {
	r, _, err := procCreateEventW.Call(0, 1, 0, 0)
	if r == 0 {
		return syscall.InvalidHandle, fmt.Errorf("CreateEventW: %w", err)
	}
	return syscall.Handle(r), nil
}

func winSetEvent(h syscall.Handle) {
	if h != 0 && h != syscall.InvalidHandle {
		_, _, _ = procSetEvent.Call(uintptr(h))
	}
}

func winResetEvent(h syscall.Handle) {
	if h != 0 && h != syscall.InvalidHandle {
		_, _, _ = procResetEvent.Call(uintptr(h))
	}
}

func winWaitTwoEvents(h0, h1 syscall.Handle, timeoutMs uint32) (uint32, error) {
	handles := [2]syscall.Handle{h0, h1}
	r, _, err := procWaitForMultipleObjs.Call(
		2,
		uintptr(unsafe.Pointer(&handles[0])),
		0,
		uintptr(timeoutMs),
	)
	res := uint32(r)
	if res == syscall.WAIT_FAILED {
		return res, err
	}
	return res, nil
}

func winGetOverlapped(h syscall.Handle, ov *syscall.Overlapped, wait bool) (uint32, error) {
	var n uint32
	var bWait uintptr
	if wait {
		bWait = 1
	}
	r, _, err := procGetOverlappedResult.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(ov)),
		uintptr(unsafe.Pointer(&n)),
		bWait,
	)
	if r == 0 {
		return n, err
	}
	return n, nil
}

func createNamedPipeInstance(namePtr *uint16, first bool) (syscall.Handle, error) {
	openMode := winPipeAccessDuplex | winFileFlagOverlapped
	if first {
		// Prevent hijacking an unrelated server instance on initial bind.
		openMode |= winFileFlagFirstPipeInstance
	}
	pipeMode := winPipeTypeByte | winPipeReadmodeByte | winPipeWait | winPipeRejectRemoteClients
	r, _, err := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(openMode),
		uintptr(pipeMode),
		uintptr(winPipeUnlimitedInstances),
		uintptr(winPipeBufferBytes),
		uintptr(winPipeBufferBytes),
		0,
		0,
	)
	h := syscall.Handle(r)
	if h == syscall.InvalidHandle {
		return syscall.InvalidHandle, fmt.Errorf("CreateNamedPipeW: %w", err)
	}
	return h, nil
}

type winPipeListener struct {
	addr       string
	namePtr    *uint16
	closeEvent syscall.Handle

	mu     sync.Mutex
	nextH  syscall.Handle
	closed bool
}

func listenWindowsPipe(addr string) (net.Listener, error) {
	namePtr, err := syscall.UTF16PtrFromString(addr)
	if err != nil {
		return nil, fmt.Errorf("encode named pipe path %q: %w", addr, err)
	}
	closeEv, err := winCreateManualEvent()
	if err != nil {
		return nil, err
	}
	firstH, err := createNamedPipeInstance(namePtr, true)
	if err != nil {
		_ = syscall.CloseHandle(closeEv)
		return nil, fmt.Errorf("listen named pipe %q: %w", addr, err)
	}
	return &winPipeListener{
		addr:       addr,
		namePtr:    namePtr,
		closeEvent: closeEv,
		nextH:      firstH,
	}, nil
}

func (l *winPipeListener) Addr() net.Addr {
	return winPipeAddr(l.addr)
}

func (l *winPipeListener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		h := l.nextH
		l.nextH = syscall.InvalidHandle
		l.mu.Unlock()

		if h == 0 || h == syscall.InvalidHandle {
			var err error
			h, err = createNamedPipeInstance(l.namePtr, false)
			if err != nil {
				l.mu.Lock()
				closed := l.closed
				l.mu.Unlock()
				if closed {
					return nil, net.ErrClosed
				}
				return nil, err
			}
		}

		connEv, err := winCreateManualEvent()
		if err != nil {
			_ = syscall.CloseHandle(h)
			return nil, err
		}
		ov := &syscall.Overlapped{HEvent: connEv}
		r, _, callErr := procConnectNamedPipe.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
		connected := r != 0
		if !connected {
			switch callErr {
			case winErrPipeConnected:
				connected = true
			case syscall.ERROR_IO_PENDING:
				waitRes, waitErr := winWaitTwoEvents(connEv, l.closeEvent, syscall.INFINITE)
				if waitErr != nil {
					_ = syscall.CancelIoEx(h, ov)
					_, _ = winGetOverlapped(h, ov, true)
					_ = syscall.CloseHandle(connEv)
					_ = syscall.CloseHandle(h)
					return nil, waitErr
				}
				if waitRes == syscall.WAIT_OBJECT_0+1 {
					_ = syscall.CancelIoEx(h, ov)
					_, _ = winGetOverlapped(h, ov, true)
					_ = syscall.CloseHandle(connEv)
					_ = syscall.CloseHandle(h)
					return nil, net.ErrClosed
				}
				if _, ovErr := winGetOverlapped(h, ov, true); ovErr != nil {
					_ = syscall.CloseHandle(connEv)
					_ = syscall.CloseHandle(h)
					if errors.Is(ovErr, winErrNoData) {
						continue
					}
					return nil, ovErr
				}
				connected = true
			case winErrNoData:
				_ = syscall.CloseHandle(connEv)
				_ = syscall.CloseHandle(h)
				continue
			default:
				_ = syscall.CloseHandle(connEv)
				_ = syscall.CloseHandle(h)
				return nil, fmt.Errorf("ConnectNamedPipe: %w", callErr)
			}
		}
		_ = syscall.CloseHandle(connEv)

		l.mu.Lock()
		closed := l.closed
		l.mu.Unlock()
		if closed || !connected {
			_ = syscall.CloseHandle(h)
			return nil, net.ErrClosed
		}

		// Queue the next listening instance promptly to minimize client ERROR_PIPE_BUSY windows.
		nextInst, instErr := createNamedPipeInstance(l.namePtr, false)
		if instErr == nil {
			l.mu.Lock()
			if l.closed {
				_ = syscall.CloseHandle(nextInst)
			} else {
				l.nextH = nextInst
			}
			l.mu.Unlock()
		}

		conn, err := newWinPipeConn(h, l.addr)
		if err != nil {
			_ = syscall.CloseHandle(h)
			return nil, err
		}
		return conn, nil
	}
}

func (l *winPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	pending := l.nextH
	l.nextH = syscall.InvalidHandle
	closeEv := l.closeEvent
	l.closeEvent = syscall.InvalidHandle
	l.mu.Unlock()

	winSetEvent(closeEv)
	if pending != 0 && pending != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pending)
	}
	if closeEv != 0 && closeEv != syscall.InvalidHandle {
		_ = syscall.CloseHandle(closeEv)
	}
	return nil
}

type winPipeConn struct {
	addr          string
	readMu        sync.Mutex
	writeMu       sync.Mutex
	readEvent     syscall.Handle
	writeEvent    syscall.Handle
	closeEvent    syscall.Handle
	readDeadline  atomic.Int64
	writeDeadline atomic.Int64

	closeMu sync.Mutex
	handle  syscall.Handle
	closed  bool
}

func newWinPipeConn(h syscall.Handle, addr string) (*winPipeConn, error) {
	rEv, err := winCreateManualEvent()
	if err != nil {
		return nil, err
	}
	wEv, err := winCreateManualEvent()
	if err != nil {
		_ = syscall.CloseHandle(rEv)
		return nil, err
	}
	cEv, err := winCreateManualEvent()
	if err != nil {
		_ = syscall.CloseHandle(wEv)
		_ = syscall.CloseHandle(rEv)
		return nil, err
	}
	return &winPipeConn{
		addr:       addr,
		readEvent:  rEv,
		writeEvent: wEv,
		closeEvent: cEv,
		handle:     h,
	}, nil
}

func deadlineToTimeoutMs(ns int64) (uint32, bool) {
	if ns <= 0 {
		return syscall.INFINITE, false
	}
	rem := time.Until(time.Unix(0, ns))
	if rem <= 0 {
		return 0, true
	}
	ms := rem.Milliseconds()
	if ms <= 0 {
		return 1, false
	}
	if ms >= int64(syscall.INFINITE) {
		return syscall.INFINITE - 1, false
	}
	return uint32(ms), false
}

func (c *winPipeConn) currentHandle() (syscall.Handle, error) {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed || c.handle == syscall.InvalidHandle {
		return syscall.InvalidHandle, net.ErrClosed
	}
	return c.handle, nil
}

func (c *winPipeConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()

	h, err := c.currentHandle()
	if err != nil {
		return 0, err
	}
	timeoutMs, expired := deadlineToTimeoutMs(c.readDeadline.Load())
	if expired {
		return 0, os.ErrDeadlineExceeded
	}
	winResetEvent(c.readEvent)
	ov := &syscall.Overlapped{HEvent: c.readEvent}
	var n uint32
	rErr := syscall.ReadFile(h, b, &n, ov)
	if rErr == nil {
		return int(n), nil
	}
	if errors.Is(rErr, syscall.ERROR_IO_PENDING) {
		waitRes, waitErr := winWaitTwoEvents(c.readEvent, c.closeEvent, timeoutMs)
		if waitErr != nil {
			_ = syscall.CancelIoEx(h, ov)
			_, _ = winGetOverlapped(h, ov, true)
			return 0, waitErr
		}
		if waitRes == syscall.WAIT_TIMEOUT {
			_ = syscall.CancelIoEx(h, ov)
			_, _ = winGetOverlapped(h, ov, true)
			return 0, os.ErrDeadlineExceeded
		}
		if waitRes == syscall.WAIT_OBJECT_0+1 {
			_ = syscall.CancelIoEx(h, ov)
			_, _ = winGetOverlapped(h, ov, true)
			return 0, net.ErrClosed
		}
		ovN, ovErr := winGetOverlapped(h, ov, true)
		if ovErr == nil {
			return int(ovN), nil
		}
		rErr = ovErr
		n = ovN
	}
	switch {
	case errors.Is(rErr, syscall.ERROR_BROKEN_PIPE), errors.Is(rErr, winErrNoData), errors.Is(rErr, syscall.ERROR_HANDLE_EOF):
		return int(n), io.EOF
	case errors.Is(rErr, syscall.ERROR_OPERATION_ABORTED):
		if _, err := c.currentHandle(); err != nil {
			return 0, net.ErrClosed
		}
		return 0, os.ErrDeadlineExceeded
	default:
		return int(n), rErr
	}
}

func (c *winPipeConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	total := 0
	for total < len(b) {
		h, err := c.currentHandle()
		if err != nil {
			return total, err
		}
		timeoutMs, expired := deadlineToTimeoutMs(c.writeDeadline.Load())
		if expired {
			return total, os.ErrDeadlineExceeded
		}
		winResetEvent(c.writeEvent)
		ov := &syscall.Overlapped{HEvent: c.writeEvent}
		var n uint32
		wErr := syscall.WriteFile(h, b[total:], &n, ov)
		if wErr == nil {
			total += int(n)
			continue
		}
		if errors.Is(wErr, syscall.ERROR_IO_PENDING) {
			waitRes, waitErr := winWaitTwoEvents(c.writeEvent, c.closeEvent, timeoutMs)
			if waitErr != nil {
				_ = syscall.CancelIoEx(h, ov)
				_, _ = winGetOverlapped(h, ov, true)
				return total, waitErr
			}
			if waitRes == syscall.WAIT_TIMEOUT {
				_ = syscall.CancelIoEx(h, ov)
				_, _ = winGetOverlapped(h, ov, true)
				return total, os.ErrDeadlineExceeded
			}
			if waitRes == syscall.WAIT_OBJECT_0+1 {
				_ = syscall.CancelIoEx(h, ov)
				_, _ = winGetOverlapped(h, ov, true)
				return total, net.ErrClosed
			}
			ovN, ovErr := winGetOverlapped(h, ov, true)
			if ovErr == nil {
				total += int(ovN)
				continue
			}
			wErr = ovErr
			n = ovN
		}
		total += int(n)
		return total, wErr
	}
	return total, nil
}

func (c *winPipeConn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	h := c.handle
	c.handle = syscall.InvalidHandle
	c.closeMu.Unlock()

	winSetEvent(c.closeEvent)
	if h != 0 && h != syscall.InvalidHandle {
		_ = syscall.CancelIoEx(h, nil)
		_ = syscall.CloseHandle(h)
	}
	c.readMu.Lock()
	_ = syscall.CloseHandle(c.readEvent)
	c.readEvent = syscall.InvalidHandle
	c.readMu.Unlock()

	c.writeMu.Lock()
	_ = syscall.CloseHandle(c.writeEvent)
	c.writeEvent = syscall.InvalidHandle
	c.writeMu.Unlock()

	_ = syscall.CloseHandle(c.closeEvent)
	c.closeEvent = syscall.InvalidHandle
	return nil
}

func (c *winPipeConn) LocalAddr() net.Addr  { return winPipeAddr(c.addr) }
func (c *winPipeConn) RemoteAddr() net.Addr { return winPipeAddr(c.addr) }

func (c *winPipeConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	_ = c.SetWriteDeadline(t)
	return nil
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.readDeadline.Store(0)
	} else {
		c.readDeadline.Store(t.UnixNano())
	}
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.writeDeadline.Store(0)
	} else {
		c.writeDeadline.Store(t.UnixNano())
	}
	return nil
}

func dialWindowsPipe(ctx context.Context, addr string) (net.Conn, error) {
	namePtr, err := syscall.UTF16PtrFromString(addr)
	if err != nil {
		return nil, fmt.Errorf("encode named pipe path %q: %w", addr, err)
	}
	deadline := contextDeadline(ctx, DefaultDialTimeout)
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		h, openErr := syscall.CreateFile(
			namePtr,
			syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			0,
			nil,
			syscall.OPEN_EXISTING,
			winFileFlagOverlapped,
			0,
		)
		if openErr == nil {
			conn, err := newWinPipeConn(h, addr)
			if err != nil {
				_ = syscall.CloseHandle(h)
				return nil, err
			}
			return conn, nil
		}
		if !errors.Is(openErr, winErrPipeBusy) && !errors.Is(openErr, syscall.ERROR_FILE_NOT_FOUND) {
			return nil, openErr
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, openErr
		}
		if errors.Is(openErr, winErrPipeBusy) {
			waitMs := rem.Milliseconds()
			if waitMs > 50 {
				waitMs = 50
			}
			if waitMs <= 0 {
				waitMs = 1
			}
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(uint32(waitMs)))
			continue
		}
		sleepDur := 15 * time.Millisecond
		if rem < sleepDur {
			sleepDur = rem
		}
		time.Sleep(sleepDur)
	}
}

func dialPlatformEndpoint(ctx context.Context, network, addr string) (net.Conn, error) {
	if network == "pipe" {
		return dialWindowsPipe(ctx, addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func listenPlatformEndpoint(network, addr string, isFSUnix bool) (net.Listener, string, bool, error) {
	switch network {
	case "pipe":
		ln, err := listenWindowsPipe(addr)
		if err != nil {
			return nil, "", false, err
		}
		return ln, addr, false, nil
	case "tcp":
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, "", false, fmt.Errorf("listen automation endpoint %q: %w", addr, err)
		}
		return ln, addr, false, nil
	default:
		if isFSUnix {
			parent := filepath.Dir(addr)
			if parent != "" && parent != "." {
				if err := os.MkdirAll(parent, 0o700); err != nil {
					return nil, "", false, fmt.Errorf("create socket parent dir %q: %w", parent, err)
				}
			}
			if fi, statErr := os.Lstat(addr); statErr == nil && !fi.IsDir() && strings.HasSuffix(strings.ToLower(addr), ".sock") && fi.Size() < 1024 {
				_ = os.Remove(addr)
			}
		}
		ln, err := net.Listen("unix", addr)
		if err != nil {
			return nil, "", false, fmt.Errorf("listen automation socket %q: %w", addr, err)
		}
		return ln, addr, isFSUnix, nil
	}
}
