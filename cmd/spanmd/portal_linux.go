//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func probeNativeFileDialog(ctx context.Context) error {
	return probeLinuxPortal(ctx, os.Getenv, os.Geteuid())
}

// probeLinuxPortal verifies over D-Bus (NO_AUTO_START) that org.freedesktop.portal.Desktop
// and org.freedesktop.portal.FileChooser are active before GTK4 blocks in GtkFileDialog.
func probeLinuxPortal(ctx context.Context, getenv func(string) string, euid int) error {
	const pfx = "native file dialog unavailable: "
	sockAddr, err := resolveSessionBusUnixSocket(getenv)
	if err != nil {
		return errors.New(pfx + err.Error())
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	if ctx != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
	}
	conn, err := net.DialTimeout("unix", sockAddr, max(time.Millisecond, time.Until(deadline)))
	if err != nil {
		return errors.New(pfx + "session bus dial (" + err.Error() + ")")
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)

	const digits = "0123456789abcdef"
	uid := strconv.Itoa(euid)
	auth := make([]byte, 0, 18+len(uid)*2)
	auth = append(auth, "\x00AUTH EXTERNAL "...)
	for i := 0; i < len(uid); i++ {
		auth = append(auth, digits[uid[i]>>4], digits[uid[i]&0x0f])
	}
	if _, err := conn.Write(append(auth, "\r\n"...)); err != nil {
		return checkProbeErr(ctx, pfx+"auth", err)
	}
	var line [256]byte
	n := 0
	for n < len(line) {
		if _, err := conn.Read(line[n : n+1]); err != nil {
			return checkProbeErr(ctx, pfx+"auth", err)
		}
		n++
		if line[n-1] == '\n' {
			break
		}
	}
	if n < 3 || string(line[:3]) != "OK " {
		return errors.New(pfx + "EXTERNAL auth rejected")
	}
	if _, err := io.WriteString(conn, "BEGIN\r\n"); err != nil {
		return checkProbeErr(ctx, pfx+"BEGIN", err)
	}

	var serial uint32 = 1
	if _, _, _, err := dbusProbeCall(conn, &serial, 0, "/org/freedesktop/DBus", "org.freedesktop.DBus", "Hello", "org.freedesktop.DBus"); err != nil {
		return checkProbeErr(ctx, pfx+"Hello", err)
	}
	mt, _, rb, err := dbusProbeCall(conn, &serial, 0x02, "/org/freedesktop/DBus", "org.freedesktop.DBus", "NameHasOwner", "org.freedesktop.DBus", "org.freedesktop.portal.Desktop")
	if err != nil {
		return checkProbeErr(ctx, pfx+"xdg-desktop-portal check", err)
	}
	if mt != 2 || len(rb) < 4 || binary.LittleEndian.Uint32(rb[:4]) == 0 {
		return errors.New(pfx + "xdg-desktop-portal is not running on session bus")
	}
	mt, en, rb, err := dbusProbeCall(conn, &serial, 0x02, "/org/freedesktop/portal/desktop", "org.freedesktop.DBus.Properties", "Get", "org.freedesktop.portal.Desktop", "org.freedesktop.portal.FileChooser", "version")
	if err != nil {
		return checkProbeErr(ctx, pfx+"FileChooser check", err)
	}
	if mt == 3 {
		return errors.New(pfx + "xdg-desktop-portal FileChooser error (" + en + ")")
	}
	if len(rb) < 8 || rb[0] != 1 || rb[1] != 'u' || binary.LittleEndian.Uint32(rb[4:8]) == 0 {
		return errors.New(pfx + "xdg-desktop-portal FileChooser invalid version")
	}
	return nil
}

func checkProbeErr(ctx context.Context, prefix string, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return errors.New(prefix + " timeout (" + err.Error() + ")")
	}
	return errors.New(prefix + " (" + err.Error() + ")")
}

func resolveSessionBusUnixSocket(getenv func(string) string) (string, error) {
	if getenv == nil {
		return "", errors.New("missing session bus environment")
	}
	if addr := strings.TrimSpace(getenv("DBUS_SESSION_BUS_ADDRESS")); addr != "" {
		for _, entry := range strings.Split(addr, ";") {
			entry = strings.TrimSpace(entry)
			if !strings.HasPrefix(entry, "unix:") {
				continue
			}
			for _, kv := range strings.Split(entry[5:], ",") {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || (k != "path" && k != "abstract") {
					continue
				}
				v = unescapeDBusAddr(v)
				if v != "" {
					if k == "abstract" {
						return "@" + v, nil
					}
					return v, nil
				}
			}
		}
		return "", errors.New("unsupported session bus transport")
	}
	if rt := strings.TrimSpace(getenv("XDG_RUNTIME_DIR")); rt != "" {
		return filepath.Join(rt, "bus"), nil
	}
	return "", errors.New("session bus address is not set (DBUS_SESSION_BUS_ADDRESS)")
}

func hexNib(c byte) int {
	if c >= '0' && c <= '9' {
		return int(c - '0')
	}
	c |= 0x20
	if c >= 'a' && c <= 'f' {
		return int(c - 'a' + 10)
	}
	return -1
}

func unescapeDBusAddr(v string) string {
	if !strings.ContainsRune(v, '%') {
		return v
	}
	out := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		if v[i] == '%' && i+2 < len(v) {
			if hi, lo := hexNib(v[i+1]), hexNib(v[i+2]); hi >= 0 && lo >= 0 {
				out = append(out, byte(hi<<4|lo))
				i += 2
				continue
			}
		}
		out = append(out, v[i])
	}
	return string(out)
}

func appendHdrField(buf []byte, code, typ byte, val string) []byte {
	if val == "" {
		return buf
	}
	for len(buf)%8 != 0 {
		buf = append(buf, 0)
	}
	buf = append(buf, code, 1, typ, 0)
	if typ == 'g' {
		buf = append(buf, byte(len(val)))
		buf = append(buf, val...)
		return append(buf, 0)
	}
	return appendDBusString(buf, val)
}

func dbusProbeCall(conn net.Conn, serial *uint32, flags uint8, path, iface, member, dest string, args ...string) (uint8, string, []byte, error) {
	reqSerial := *serial
	*serial++
	var body []byte
	for _, a := range args {
		body = appendDBusString(body, a)
	}
	fields := appendHdrField(nil, 1, 'o', path)
	fields = appendHdrField(fields, 2, 's', iface)
	fields = appendHdrField(fields, 3, 's', member)
	fields = appendHdrField(fields, 6, 's', dest)
	if len(args) == 1 {
		fields = appendHdrField(fields, 8, 'g', "s")
	} else if len(args) == 2 {
		fields = appendHdrField(fields, 8, 'g', "ss")
	}

	pkt := make([]byte, 16, 16+len(fields)+8+len(body))
	pkt[0], pkt[1], pkt[2], pkt[3] = 'l', 1, flags, 1
	binary.LittleEndian.PutUint32(pkt[4:8], uint32(len(body)))
	binary.LittleEndian.PutUint32(pkt[8:12], reqSerial)
	binary.LittleEndian.PutUint32(pkt[12:16], uint32(len(fields)))
	pkt = append(pkt, fields...)
	for len(pkt)%8 != 0 {
		pkt = append(pkt, 0)
	}
	if _, err := conn.Write(append(pkt, body...)); err != nil {
		return 0, "", nil, err
	}
	for {
		mt, en, rser, rb, err := readDBusFrame(conn)
		if err != nil {
			return 0, "", nil, err
		}
		if (mt == 2 || mt == 3) && rser == reqSerial {
			return mt, en, rb, nil
		}
	}
}

func readDBusFrame(r io.Reader) (uint8, string, uint32, []byte, error) {
	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, "", 0, nil, err
	}
	bodyLen := int(binary.LittleEndian.Uint32(hdr[4:8]))
	fieldsLen := int(binary.LittleEndian.Uint32(hdr[12:16]))
	if hdr[0] != 'l' || fieldsLen > 1<<20 || bodyLen > 1<<20 {
		return 0, "", 0, nil, io.ErrUnexpectedEOF
	}
	pad := (8 - ((16 + fieldsLen) % 8)) % 8
	buf := make([]byte, fieldsLen+pad+bodyLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, "", 0, nil, err
	}
	fieldsBuf, body := buf[:fieldsLen], buf[fieldsLen+pad:]
	var errName string
	var replySerial uint32
	for pos := 0; pos < fieldsLen; {
		pos = (pos + 7) &^ 7
		if pos+2 >= fieldsLen {
			break
		}
		code, sigLen := fieldsBuf[pos], int(fieldsBuf[pos+1])
		pos += 2
		if pos+sigLen+1 > fieldsLen {
			return 0, "", 0, nil, io.ErrUnexpectedEOF
		}
		sigCh := fieldsBuf[pos]
		pos += sigLen + 1
		if sigCh == 's' || sigCh == 'o' {
			pos = (pos + 3) &^ 3
			if pos+4 > fieldsLen {
				return 0, "", 0, nil, io.ErrUnexpectedEOF
			}
			n := int(binary.LittleEndian.Uint32(fieldsBuf[pos : pos+4]))
			if pos += 4; pos+n+1 > fieldsLen {
				return 0, "", 0, nil, io.ErrUnexpectedEOF
			}
			if code == 4 {
				errName = string(fieldsBuf[pos : pos+n])
			}
			pos += n + 1
		} else if sigCh == 'g' {
			if pos >= fieldsLen {
				return 0, "", 0, nil, io.ErrUnexpectedEOF
			}
			pos += 2 + int(fieldsBuf[pos])
		} else if sigCh == 'u' {
			if pos = (pos + 3) &^ 3; pos+4 > fieldsLen {
				return 0, "", 0, nil, io.ErrUnexpectedEOF
			}
			if code == 5 {
				replySerial = binary.LittleEndian.Uint32(fieldsBuf[pos : pos+4])
			}
			pos += 4
		} else if sigCh == 'y' {
			pos++
		} else {
			return 0, "", 0, nil, io.ErrUnexpectedEOF
		}
	}
	return hdr[1], errName, replySerial, body, nil
}

func appendDBusString(buf []byte, s string) []byte {
	for len(buf)%4 != 0 {
		buf = append(buf, 0)
	}
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], uint32(len(s)))
	return append(append(append(buf, u[:]...), s...), 0)
}
