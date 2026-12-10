package render

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"time"

	mermaid "github.com/zkrebbekx/go-mermaid"
)

// MermaidRenderer compiles Mermaid diagram sources into SVG artifacts using pure-Go go-mermaid.
type MermaidRenderer struct {
	padding  float64
	fontFace string
	fontSize float64
}

// NewMermaidRenderer constructs a MermaidRenderer with SpanMD's default diagram typography and padding.
func NewMermaidRenderer() *MermaidRenderer {
	return &MermaidRenderer{
		padding:  16,
		fontFace: "sans-serif",
		fontSize: 14,
	}
}

// RenderUncached renders a Mermaid diagram directly via go-mermaid without touching the LRU cache.
// Syntax errors or unsupported diagram headers return DiagramArtifact{IsFallback: true} rather than an error.
func (m *MermaidRenderer) RenderUncached(ctx context.Context, src string, dark bool) (*DiagramArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	start := time.Now()
	if strings.TrimSpace(src) == "" {
		return &DiagramArtifact{
			IsFallback: true,
			ErrorMsg:   "empty mermaid diagram source",
			Duration:   time.Since(start),
		}, nil
	}

	theme := mermaid.Default
	if dark {
		theme = mermaid.Dark
	}

	svgBytes, err := mermaid.Render(
		src,
		mermaid.WithTheme(theme),
		mermaid.WithPadding(m.padding),
		mermaid.WithFont(m.fontFace, m.fontSize),
	)
	if err != nil {
		return &DiagramArtifact{
			IsFallback: true,
			ErrorMsg:   err.Error(),
			Duration:   time.Since(start),
		}, nil
	}

	w, h := parseSVGDimensions(svgBytes)
	return &DiagramArtifact{
		SVG:        svgBytes,
		WidthPx:    w,
		HeightPx:   h,
		IsFallback: false,
		Duration:   time.Since(start),
	}, nil
}

// parseSVGDimensions extracts width and height from the root <svg ...> tag,
// falling back to viewBox="minX minY vbW vbH" when attributes are absent or percentage-based.
func parseSVGDimensions(svgBytes []byte) (float32, float32) {
	start := bytes.Index(svgBytes, []byte("<svg"))
	if start < 0 {
		return 0, 0
	}
	rest := svgBytes[start:]
	end := bytes.IndexByte(rest, '>')
	if end < 0 {
		return 0, 0
	}
	tag := string(rest[:end+1])

	w := parseSVGLengthPx(extractXMLAttr(tag, "width"))
	h := parseSVGLengthPx(extractXMLAttr(tag, "height"))
	if w > 0 && h > 0 {
		return w, h
	}

	if vb := extractXMLAttr(tag, "viewBox"); vb != "" {
		fields := strings.Fields(vb)
		if len(fields) == 4 {
			if w <= 0 {
				if vw, err := strconv.ParseFloat(fields[2], 32); err == nil && vw > 0 {
					w = float32(vw)
				}
			}
			if h <= 0 {
				if vh, err := strconv.ParseFloat(fields[3], 32); err == nil && vh > 0 {
					h = float32(vh)
				}
			}
		}
	}
	return w, h
}

func parseSVGLengthPx(raw string) float32 {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasSuffix(s, "%") {
		return 0
	}
	s = strings.TrimSuffix(s, "px")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 32)
	if err != nil || v <= 0 {
		return 0
	}
	return float32(v)
}

func extractXMLAttr(tag, attr string) string {
	// Match whitespace before attr= so "width" never matches "stroke-width".
	i := 0
	n := len(tag)
	for i < n {
		for i < n && !isXMLSpace(tag[i]) {
			i++
		}
		for i < n && isXMLSpace(tag[i]) {
			i++
		}
		if i+len(attr) >= n {
			return ""
		}
		if strings.HasPrefix(tag[i:], attr) {
			j := i + len(attr)
			for j < n && isXMLSpace(tag[j]) {
				j++
			}
			if j < n && tag[j] == '=' {
				j++
				for j < n && isXMLSpace(tag[j]) {
					j++
				}
				if j < n && (tag[j] == '"' || tag[j] == '\'') {
					quote := tag[j]
					j++
					k := j
					for k < n && tag[k] != quote {
						k++
					}
					if k < n {
						return tag[j:k]
					}
				}
			}
		}
		for i < n && !isXMLSpace(tag[i]) {
			if tag[i] == '"' || tag[i] == '\'' {
				q := tag[i]
				i++
				for i < n && tag[i] != q {
					i++
				}
			}
			i++
		}
	}
	return ""
}

func isXMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
