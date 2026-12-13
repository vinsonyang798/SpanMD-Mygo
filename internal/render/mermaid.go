package render

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	mermaid "github.com/zkrebbekx/go-mermaid"
)

type MermaidRenderer struct {
	padding  float64
	fontFace string
	fontSize float64
}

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

	if perr := validatePieSource(src); perr != nil {
		return &DiagramArtifact{
			IsFallback: true,
			ErrorMsg:   perr.Error(),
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

	w, h, verr := validateAndMeasureMermaidSVG(svgBytes)
	if verr != nil {
		return &DiagramArtifact{
			IsFallback: true,
			ErrorMsg:   verr.Error(),
			Duration:   time.Since(start),
		}, nil
	}
	if w <= 0 || h <= 0 {
		return &DiagramArtifact{
			IsFallback: true,
			ErrorMsg:   "invalid mermaid SVG dimensions",
			Duration:   time.Since(start),
		}, nil
	}
	return &DiagramArtifact{
		SVG:        svgBytes,
		WidthPx:    w,
		HeightPx:   h,
		IsFallback: false,
		Duration:   time.Since(start),
	}, nil
}

func validatePieSource(src string) error {
	lines := strings.Split(src, "\n")
	i := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		i++
		for i < len(lines) && strings.TrimSpace(lines[i]) != "---" {
			i++
		}
		i++
	}
	headerSeen := false
	for ; i < len(lines); i++ {
		line := lines[i]
		if idx := strings.Index(line, "%%"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !headerSeen {
			if first := strings.Fields(line); len(first) == 0 || first[0] != "pie" {
				return nil
			}
			headerSeen = true
			continue
		}
		colon := strings.LastIndexByte(line, ':')
		if colon < 0 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(line[colon+1:]), 64)
		if err == nil && (math.IsNaN(v) || math.IsInf(v, 0)) {
			return fmt.Errorf("non-finite pie slice value: %v", v)
		}
	}
	return nil
}

func validateAndMeasureMermaidSVG(svgBytes []byte) (float32, float32, error) {
	if bytes.IndexByte(svgBytes, 0) >= 0 {
		return 0, 0, errors.New("invalid mermaid SVG: contains NUL byte")
	}
	dec := xml.NewDecoder(bytes.NewReader(svgBytes))
	sawSVG := false
	var w, h float32
	var viewBox string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, fmt.Errorf("invalid mermaid SVG XML: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !sawSVG && se.Name.Local == "svg" {
			sawSVG = true
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "width":
					w = parseSVGLengthPx(a.Value)
				case "height":
					h = parseSVGLengthPx(a.Value)
				case "viewBox":
					viewBox = a.Value
				}
			}
		}
		for _, a := range se.Attr {
			if !isSVGGeometryAttr(a.Name.Local) {
				continue
			}
			lower := strings.ToLower(a.Value)
			if containsNonFiniteToken(lower) {
				return 0, 0, fmt.Errorf("invalid mermaid SVG attribute %s=%q", a.Name.Local, a.Value)
			}
		}
	}
	if !sawSVG {
		return 0, 0, errors.New("invalid mermaid SVG: missing <svg> root")
	}
	if (w <= 0 || h <= 0) && viewBox != "" {
		fields := strings.Fields(viewBox)
		if len(fields) == 4 {
			if w <= 0 {
				if vw, err := strconv.ParseFloat(fields[2], 32); err == nil && !math.IsNaN(vw) && !math.IsInf(vw, 0) && vw > 0 {
					w = float32(vw)
				}
			}
			if h <= 0 {
				if vh, err := strconv.ParseFloat(fields[3], 32); err == nil && !math.IsNaN(vh) && !math.IsInf(vh, 0) && vh > 0 {
					h = float32(vh)
				}
			}
		}
	}
	return w, h, nil
}

func isSVGGeometryAttr(name string) bool {
	switch name {
	case "d", "points", "transform", "viewBox",
		"x", "y", "x1", "y1", "x2", "y2",
		"cx", "cy", "r", "rx", "ry",
		"width", "height", "dx", "dy",
		"font-size", "stroke-width", "offset":
		return true
	default:
		return false
	}
}

func containsNonFiniteToken(lower string) bool {
	return strings.Contains(lower, "nan") || strings.Contains(lower, "inf")
}

func parseSVGLengthPx(raw string) float32 {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasSuffix(s, "%") {
		return 0
	}
	s = strings.TrimSuffix(s, "px")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 32)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return float32(v)
}
