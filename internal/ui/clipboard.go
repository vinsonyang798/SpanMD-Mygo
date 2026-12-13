package ui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/doc"
)

var (
	ErrEmptyPNGPayload   = errors.New("clipboard PNG payload is empty")
	ErrInvalidPNGPayload = errors.New("clipboard PNG payload is not a valid PNG signature")
	ErrUnsavedDocument   = errors.New("save document to disk before pasting images")
)

var pngSignature = [8]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}

type ClipboardKind uint8

const (
	ClipboardEmpty ClipboardKind = iota
	ClipboardImagePNG
	ClipboardText
)

func (k ClipboardKind) String() string {
	switch k {
	case ClipboardImagePNG:
		return "image_png"
	case ClipboardText:
		return "text"
	default:
		return "empty"
	}
}

type ClipboardPayload struct {
	Kind ClipboardKind
	PNG  []byte
	Text string
}

type ClipboardProvider interface {
	Formats() []transfer.Format
	ReadFormat(format transfer.Format) ([]byte, error)
}

// ClipboardWriter is optionally implemented by ClipboardProvider instances that support writing plain text.
type ClipboardWriter interface {
	WriteText(text string) error
}

// PasteImageTarget identifies the active editable disk document and invocation-time selection targeted by an async paste.
type PasteImageTarget struct {
	DocPath         string
	Session         *doc.DocumentSession
	Selection       editor.Selection
	HasSelection    bool
	ExpectedVersion uint64
	HasVersion      bool
}

type PasteResult struct {
	Kind            ClipboardKind
	Inserted        string
	AbsPath         string
	RelMarkdownLink string
	Changed         bool
}

func ValidatePNGPayload(data []byte) error {
	if len(data) == 0 {
		return ErrEmptyPNGPayload
	}
	if len(data) < len(pngSignature) || !bytes.Equal(data[:len(pngSignature)], pngSignature[:]) {
		return ErrInvalidPNGPayload
	}
	return nil
}

// DecodeBase64PNG decodes standard or unpadded base64 and verifies PNG header bytes.
func DecodeBase64PNG(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrEmptyPNGPayload
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid base64 PNG payload: %w", err)
		}
	}
	if err := ValidatePNGPayload(decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

// ReadClipboardPayload negotiates clipboard formats with strict PNG-over-text priority.
func ReadClipboardPayload(provider ClipboardProvider) (ClipboardPayload, error) {
	if provider == nil {
		return ClipboardPayload{Kind: ClipboardEmpty}, nil
	}
	formats := provider.Formats()
	if slices.Contains(formats, transfer.PNG) {
		pngBytes, err := provider.ReadFormat(transfer.PNG)
		if err != nil {
			return ClipboardPayload{}, fmt.Errorf("read clipboard PNG: %w", err)
		}
		if err := ValidatePNGPayload(pngBytes); err != nil {
			return ClipboardPayload{}, err
		}
		return ClipboardPayload{Kind: ClipboardImagePNG, PNG: pngBytes}, nil
	}
	if len(formats) == 0 || slices.Contains(formats, transfer.Text) {
		textBytes, err := provider.ReadFormat(transfer.Text)
		if err != nil {
			if errors.Is(err, transfer.ErrFormat) {
				return ClipboardPayload{Kind: ClipboardEmpty}, nil
			}
			return ClipboardPayload{}, fmt.Errorf("read clipboard text: %w", err)
		}
		if len(textBytes) == 0 {
			return ClipboardPayload{Kind: ClipboardEmpty}, nil
		}
		return ClipboardPayload{Kind: ClipboardText, Text: string(textBytes)}, nil
	}
	return ClipboardPayload{Kind: ClipboardEmpty}, nil
}

// FormatPastedImageMarkdown formats an image Markdown link isolated into an images-only
// paragraph so mygo/ui/markdown renders it as an image rather than inline alt text.
func FormatPastedImageMarkdown(before, after, relMarkdownLink string) string {
	link := fmt.Sprintf("![](%s)", relMarkdownLink)

	normBefore := strings.ReplaceAll(before, "\r\n", "\n")
	paraBefore := normBefore[lastBlankLineEnd(normBefore):]
	prefix := ""
	if strings.TrimSpace(paraBefore) != "" {
		if allNonEmptyLinesAreImages(paraBefore) {
			if !strings.HasSuffix(normBefore, "\n") {
				prefix = "\n"
			}
		} else if strings.HasSuffix(normBefore, "\n") {
			prefix = "\n"
		} else {
			prefix = "\n\n"
		}
	}

	normAfter := strings.ReplaceAll(after, "\r\n", "\n")
	suffix := ""
	firstNL := strings.IndexByte(normAfter, '\n')
	firstLine := normAfter
	if firstNL >= 0 {
		firstLine = normAfter[:firstNL]
	}
	if strings.TrimSpace(firstLine) != "" {
		paraAfter := normAfter[:firstBlankLineStart(normAfter)]
		if allNonEmptyLinesAreImages(paraAfter) {
			if !strings.HasPrefix(normAfter, "\n") {
				suffix = "\n"
			}
		} else {
			suffix = "\n\n"
		}
	} else if firstNL >= 0 {
		nextLines := normAfter[firstNL+1:]
		paraNext := nextLines[:firstBlankLineStart(nextLines)]
		if strings.TrimSpace(paraNext) != "" && !allNonEmptyLinesAreImages(paraNext) {
			suffix = "\n"
		}
	}

	return prefix + link + suffix
}

func lastBlankLineEnd(s string) int {
	pos := 0
	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')
		var line string
		var next int
		if nl < 0 {
			line = s[i:]
			next = len(s)
		} else {
			line = s[i : i+nl]
			next = i + nl + 1
		}
		if strings.TrimSpace(line) == "" && nl >= 0 {
			pos = next
		}
		i = next
	}
	return pos
}

func firstBlankLineStart(s string) int {
	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')
		var line string
		var next int
		if nl < 0 {
			line = s[i:]
			next = len(s)
		} else {
			line = s[i : i+nl]
			next = i + nl + 1
		}
		if strings.TrimSpace(line) == "" {
			return i
		}
		i = next
	}
	return len(s)
}

func allNonEmptyLinesAreImages(s string) bool {
	seen := false
	for _, rawLine := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if !isMarkdownImageOnlyLine(trimmed) {
			return false
		}
		seen = true
	}
	return seen
}

func isMarkdownImageOnlyLine(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "![") {
		return false
	}
	mid := strings.Index(trimmed[2:], "](")
	if mid < 0 {
		return false
	}
	rest := trimmed[2+mid+2:]
	depth := 1
	escaped := false
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			depth--
			if depth == 0 {
				return strings.TrimSpace(rest[i+1:]) == ""
			}
		}
	}
	return false
}

func selectionContextAround(sess *doc.DocumentSession, sel editor.Selection) (before, after string) {
	if sess == nil || sess.Buffer == nil {
		return "", ""
	}
	const contextBytes = 512
	s := sess.ClampByte(sel.Start())
	e := sess.ClampByte(sel.End())
	bStart := sess.ClampByte(max(0, s-contextBytes))
	aEnd := sess.ClampByte(min(sess.Buffer.Len(), e+contextBytes))
	return sess.Buffer.Slice(bStart, s), sess.Buffer.Slice(e, aEnd)
}

func PasteDispatchPayload(action string, res PasteResult, dirty bool) map[string]any {
	return map[string]any{
		"dispatched": action,
		"kind":       res.Kind.String(),
		"changed":    res.Changed,
		"abs_path":   res.AbsPath,
		"rel_link":   res.RelMarkdownLink,
		"inserted":   res.Inserted,
		"dirty":      dirty,
	}
}

type mygoClipboardProvider struct{}

func NewMyGoClipboardProvider() ClipboardProvider {
	return mygoClipboardProvider{}
}

func (mygoClipboardProvider) Formats() []transfer.Format {
	return mygo.Clipboard.Formats()
}

func (mygoClipboardProvider) ReadFormat(format transfer.Format) ([]byte, error) {
	b, err := mygo.Clipboard.ReadFormat(format)
	if err != nil && format == transfer.Text && errors.Is(err, transfer.ErrFormat) {
		if txt := mygo.Clipboard.ReadText(); txt != "" {
			return []byte(txt), nil
		}
	}
	return b, err
}

func (mygoClipboardProvider) WriteText(text string) error {
	return mygo.Clipboard.Write(transfer.TextData(text))
}

type contextClipboardProvider struct {
	ctx *ui.Context
}

func NewContextClipboardProvider(ctx *ui.Context) ClipboardProvider {
	return contextClipboardProvider{ctx: ctx}
}

func (p contextClipboardProvider) Formats() []transfer.Format {
	if p.ctx == nil {
		return nil
	}
	return p.ctx.Clipboard().Formats()
}

func (p contextClipboardProvider) ReadFormat(format transfer.Format) ([]byte, error) {
	if p.ctx == nil {
		return nil, transfer.ErrFormat
	}
	data := p.ctx.Clipboard().Data(format)
	return data.Read(format)
}

func (p contextClipboardProvider) WriteText(text string) error {
	if p.ctx == nil {
		return errors.New("clipboard context unavailable")
	}
	p.ctx.Clipboard().SetText(text)
	return nil
}

type MemoryClipboardProvider struct {
	mu      sync.Mutex
	formats []transfer.Format
	blobs   map[transfer.Format][]byte
	err     error
}

func NewMemoryClipboardProvider() *MemoryClipboardProvider {
	return &MemoryClipboardProvider{
		blobs: make(map[transfer.Format][]byte),
	}
}

func (m *MemoryClipboardProvider) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.formats = nil
	clear(m.blobs)
	m.err = nil
}

func (m *MemoryClipboardProvider) SetError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

func (m *MemoryClipboardProvider) SetText(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = nil
	clear(m.blobs)
	if text == "" {
		m.formats = nil
		return
	}
	m.formats = []transfer.Format{transfer.Text}
	m.blobs[transfer.Text] = []byte(text)
}

func (m *MemoryClipboardProvider) WriteText(text string) error {
	m.SetText(text)
	return nil
}

func (m *MemoryClipboardProvider) SetPNG(pngBytes []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = nil
	clear(m.blobs)
	m.formats = []transfer.Format{transfer.PNG}
	m.blobs[transfer.PNG] = bytes.Clone(pngBytes)
}

func (m *MemoryClipboardProvider) SetData(data transfer.Data) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = nil
	clear(m.blobs)
	formats := data.Formats()
	m.formats = slices.Clone(formats)
	for _, f := range formats {
		b, err := data.Read(f)
		if err == nil {
			m.blobs[f] = bytes.Clone(b)
		}
	}
}

func (m *MemoryClipboardProvider) Formats() []transfer.Format {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.formats)
}

func (m *MemoryClipboardProvider) ReadFormat(format transfer.Format) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	b, ok := m.blobs[format]
	if !ok {
		return nil, transfer.ErrFormat
	}
	return bytes.Clone(b), nil
}
