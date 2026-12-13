//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDBusMsg struct {
	msgType uint8
	flags   uint8
	serial  uint32
	path    string
	iface   string
	member  string
	dest    string
	sig     string
	body    []byte
}

const (
	dbusLittleEndian        byte = 'l'
	dbusFlagNoReplyExpected byte = 0x01
	dbusProtoV1             byte = 1
)

func appendTestAlign(buf []byte, align int) []byte {
	for len(buf)%align != 0 {
		buf = append(buf, 0)
	}
	return buf
}

func appendTestDBusSig(buf []byte, s string) []byte {
	buf = append(buf, byte(len(s)))
	buf = append(buf, s...)
	return append(buf, 0)
}

func encodeTestDBusReply(msgType uint8, replySerial, serial uint32, errName, sig string, body []byte) []byte {
	var fields []byte
	addField := func(code byte, fieldSig string, writeVal func([]byte) []byte) {
		fields = appendTestAlign(fields, 8)
		fields = append(fields, code)
		fields = appendTestDBusSig(fields, fieldSig)
		fields = writeVal(fields)
	}
	addField(5, "u", func(b []byte) []byte {
		b = appendTestAlign(b, 4)
		var u [4]byte
		binary.LittleEndian.PutUint32(u[:], replySerial)
		return append(b, u[:]...)
	})
	if errName != "" {
		addField(4, "s", func(b []byte) []byte { return appendDBusString(b, errName) })
	}
	if sig != "" {
		addField(8, "g", func(b []byte) []byte { return appendTestDBusSig(b, sig) })
	}

	var out []byte
	out = append(out, dbusLittleEndian, msgType, dbusFlagNoReplyExpected, dbusProtoV1)
	var lenSer [8]byte
	binary.LittleEndian.PutUint32(lenSer[0:4], uint32(len(body)))
	binary.LittleEndian.PutUint32(lenSer[4:8], serial)
	out = append(out, lenSer[:]...)
	var arrLen [4]byte
	binary.LittleEndian.PutUint32(arrLen[:], uint32(len(fields)))
	out = append(out, arrLen[:]...)
	out = append(out, fields...)
	out = appendTestAlign(out, 8)
	out = append(out, body...)
	return out
}

func decodeTestDBusMsg(r *bufio.Reader) (fakeDBusMsg, error) {
	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fakeDBusMsg{}, err
	}
	if hdr[0] != 'l' {
		return fakeDBusMsg{}, fmt.Errorf("unexpected endian byte %q", hdr[0])
	}
	bodyLen := int(binary.LittleEndian.Uint32(hdr[4:8]))
	serial := binary.LittleEndian.Uint32(hdr[8:12])
	fieldsLen := int(binary.LittleEndian.Uint32(hdr[12:16]))

	padAfterFields := (8 - ((16 + fieldsLen) % 8)) % 8
	fieldsBuf := make([]byte, fieldsLen+padAfterFields)
	if _, err := io.ReadFull(r, fieldsBuf); err != nil {
		return fakeDBusMsg{}, err
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return fakeDBusMsg{}, err
	}

	msg := fakeDBusMsg{
		msgType: hdr[1],
		flags:   hdr[2],
		serial:  serial,
		body:    body,
	}

	readStr := func(pos *int) (string, error) {
		*pos = (*pos + 3) &^ 3
		if *pos+4 > fieldsLen {
			return "", io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(fieldsBuf[*pos : *pos+4]))
		*pos += 4
		if *pos+n+1 > fieldsLen {
			return "", io.ErrUnexpectedEOF
		}
		s := string(fieldsBuf[*pos : *pos+n])
		*pos += n + 1
		return s, nil
	}

	pos := 0
	for pos < fieldsLen {
		pos = (pos + 7) &^ 7
		if pos >= fieldsLen {
			break
		}
		code := fieldsBuf[pos]
		pos++
		if pos >= fieldsLen {
			break
		}
		sigLen := int(fieldsBuf[pos])
		pos++
		if pos+sigLen+1 > fieldsLen {
			return fakeDBusMsg{}, io.ErrUnexpectedEOF
		}
		fsig := string(fieldsBuf[pos : pos+sigLen])
		pos += sigLen + 1

		switch fsig {
		case "s", "o":
			val, err := readStr(&pos)
			if err != nil {
				return fakeDBusMsg{}, err
			}
			switch code {
			case 1:
				msg.path = val
			case 2:
				msg.iface = val
			case 3:
				msg.member = val
			case 6:
				msg.dest = val
			}
		case "g":
			if pos >= fieldsLen {
				return fakeDBusMsg{}, io.ErrUnexpectedEOF
			}
			n := int(fieldsBuf[pos])
			pos++
			if pos+n+1 > fieldsLen {
				return fakeDBusMsg{}, io.ErrUnexpectedEOF
			}
			if code == 8 {
				msg.sig = string(fieldsBuf[pos : pos+n])
			}
			pos += n + 1
		case "u":
			pos = (pos + 3) &^ 3
			pos += 4
		default:
			return fakeDBusMsg{}, fmt.Errorf("unsupported test header sig %q", fsig)
		}
	}
	return msg, nil
}

type fakeDBusBehavior struct {
	nameHasOwner   bool
	fileChooserErr string
	fileChooserVer uint32
	stallOnGet     bool
}

func startFakeDBusServer(t *testing.T, beh fakeDBusBehavior) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "bus")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen fake dbus: %v", err)
	}
	var mu sync.Mutex
	allNoAutoStart := true
	sawAnyProbe := false

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				firstByte, err := r.ReadByte()
				if err != nil || firstByte != 0 {
					return
				}
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(line, "AUTH ") {
						_, _ = c.Write([]byte("OK 0123456789abcdef0123456789abcdef\r\n"))
					} else if strings.HasPrefix(line, "BEGIN") {
						break
					}
				}
				var outSerial uint32 = 1
				for {
					msg, err := decodeTestDBusMsg(r)
					if err != nil {
						return
					}
					switch msg.member {
					case "Hello":
						body := appendDBusString(nil, ":1.99")
						_, _ = c.Write(encodeTestDBusReply(2, msg.serial, outSerial, "", "s", body))
						outSerial++
					case "NameHasOwner":
						mu.Lock()
						sawAnyProbe = true
						if msg.flags&0x02 == 0 {
							allNoAutoStart = false
						}
						mu.Unlock()
						var v uint32
						if beh.nameHasOwner {
							v = 1
						}
						var body [4]byte
						binary.LittleEndian.PutUint32(body[:], v)
						_, _ = c.Write(encodeTestDBusReply(2, msg.serial, outSerial, "", "b", body[:]))
						outSerial++
					case "Get":
						mu.Lock()
						sawAnyProbe = true
						if msg.flags&0x02 == 0 {
							allNoAutoStart = false
						}
						mu.Unlock()
						if beh.stallOnGet {
							select {}
						}
						if beh.fileChooserErr != "" {
							body := appendDBusString(nil, beh.fileChooserErr)
							_, _ = c.Write(encodeTestDBusReply(3, msg.serial, outSerial, "org.freedesktop.DBus.Error.ServiceUnknown", "s", body))
							outSerial++
							continue
						}
						var body []byte
						body = appendTestDBusSig(body, "u")
						body = appendTestAlign(body, 4)
						var ver [4]byte
						binary.LittleEndian.PutUint32(ver[:], beh.fileChooserVer)
						body = append(body, ver[:]...)
						_, _ = c.Write(encodeTestDBusReply(2, msg.serial, outSerial, "", "v", body))
						outSerial++
					}
				}
			}(conn)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		ok := !sawAnyProbe || allNoAutoStart
		mu.Unlock()
		if !ok {
			t.Errorf("expected all portal D-Bus probe calls to include NO_AUTO_START flag 0x02")
		}
	})

	return "unix:path=" + sockPath
}

func TestProbeLinuxPortal_MissingAndUnhealthyPaths(t *testing.T) {
	t.Run("missing session bus env returns fast explicit error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		err := probeLinuxPortal(ctx, func(string) string { return "" }, os.Geteuid())
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "session bus") {
			t.Fatalf("expected explicit session bus error, got %v", err)
		}
	})

	t.Run("unreachable unix socket fails fast", func(t *testing.T) {
		deadSock := filepath.Join(t.TempDir(), "missing.sock")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		err := probeLinuxPortal(ctx, func(k string) string {
			if k == "DBUS_SESSION_BUS_ADDRESS" {
				return "unix:path=" + deadSock
			}
			return ""
		}, os.Geteuid())
		if err == nil {
			t.Fatalf("expected dial error on missing dbus socket, got nil")
		}
	})

	t.Run("unowned portal reports xdg-desktop-portal unavailable with NO_AUTO_START", func(t *testing.T) {
		addr := startFakeDBusServer(t, fakeDBusBehavior{nameHasOwner: false})
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		err := probeLinuxPortal(ctx, func(k string) string {
			if k == "DBUS_SESSION_BUS_ADDRESS" {
				return addr
			}
			return ""
		}, os.Geteuid())
		if err == nil || !strings.Contains(err.Error(), "xdg-desktop-portal") {
			t.Fatalf("expected xdg-desktop-portal error, got %v", err)
		}
	})

	t.Run("missing FileChooser interface reports explicit error", func(t *testing.T) {
		addr := startFakeDBusServer(t, fakeDBusBehavior{
			nameHasOwner:   true,
			fileChooserErr: "no FileChooser backend registered",
		})
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		err := probeLinuxPortal(ctx, func(k string) string {
			if k == "DBUS_SESSION_BUS_ADDRESS" {
				return addr
			}
			return ""
		}, os.Geteuid())
		if err == nil || !strings.Contains(err.Error(), "FileChooser") {
			t.Fatalf("expected FileChooser error, got %v", err)
		}
	})

	t.Run("stalling portal probe honors deadline without hanging", func(t *testing.T) {
		addr := startFakeDBusServer(t, fakeDBusBehavior{
			nameHasOwner: true,
			stallOnGet:   true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := probeLinuxPortal(ctx, func(k string) string {
			if k == "DBUS_SESSION_BUS_ADDRESS" {
				return addr
			}
			return ""
		}, os.Geteuid())
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("expected timeout error on stalled portal, got nil")
		}
		if elapsed > 450*time.Millisecond {
			t.Fatalf("stalled portal probe took %v (>450ms)", elapsed)
		}
		if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(strings.ToLower(err.Error()), "timeout") && !strings.Contains(strings.ToLower(err.Error()), "deadline") {
			t.Fatalf("expected deadline/timeout error, got %v", err)
		}
	})

	t.Run("healthy portal FileChooser v4 passes cleanly", func(t *testing.T) {
		addr := startFakeDBusServer(t, fakeDBusBehavior{
			nameHasOwner:   true,
			fileChooserVer: 4,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		err := probeLinuxPortal(ctx, func(k string) string {
			if k == "DBUS_SESSION_BUS_ADDRESS" {
				return addr
			}
			return ""
		}, os.Geteuid())
		if err != nil {
			t.Fatalf("expected healthy portal check to succeed, got %v", err)
		}
	})
}

func TestProbeLinuxPortal_HostBusReadOnly(t *testing.T) {
	if os.Getenv("SPANMD_PROBE_HOST_BUS") != "1" {
		t.Skip("set SPANMD_PROBE_HOST_BUS=1 to run read-only probe check against host D-Bus session bus")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := probeNativeFileDialog(ctx); err != nil {
		t.Fatalf("host session bus read-only portal probe failed: %v", err)
	}
}
