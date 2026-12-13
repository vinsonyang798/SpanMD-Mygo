package render

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mermaidTestCase struct {
	name string
	src  string
}

func phaseG1MermaidCorpus() []mermaidTestCase {
	return []mermaidTestCase{
		{
			name: "flowchart_ascii",
			src:  "flowchart LR\n  A[Start] --> B{Decision}\n  B -->|Yes| C[Done]\n  B -->|No| D[Retry]\n",
		},
		{
			name: "flowchart_cjk",
			src:  "flowchart LR\n  输入[中文输入] --> 处理{判断}\n  处理 -->|是| 输出[渲染成功]\n  处理 -->|否| 回退[错误提示]\n",
		},
		{
			name: "sequence_cjk",
			src:  "sequenceDiagram\n  用户->>编辑器: 输入中文\n  编辑器-->>预览: 增量渲染\n",
		},
		{
			name: "class_diagram",
			src:  "classDiagram\n  class WorkspaceFs {\n    +ReadDocument()\n    +Watch()\n  }\n  WorkspaceFs <|-- LocalFs\n",
		},
		{
			name: "state_diagram_v2",
			src:  "stateDiagram-v2\n  [*] --> Read\n  Read --> LivePreview\n  LivePreview --> Source\n",
		},
		{
			name: "er_diagram",
			src:  "erDiagram\n  DOCUMENT ||--o{ BLOCK : contains\n  BLOCK ||--o{ SPAN : holds\n",
		},
		{
			name: "gantt",
			src:  "gantt\n  title SpanMD Port\n  section Spike\n  Render :a1, 2026-12-09, 2d\n",
		},
		{
			name: "pie",
			src:  "pie title Modules\n  \"ui\" : 45\n  \"doc\" : 25\n  \"render\" : 20\n  \"fs\" : 10\n",
		},
	}
}

func mermaidMindmapCorpus() []mermaidTestCase {
	return []mermaidTestCase{
		{
			name: "mindmap_ascii",
			src:  "mindmap\n  root((SpanMD))\n    Parser\n      GFM\n      Math\n    Render\n      Mermaid\n      Vulkan\n",
		},
		{
			name: "mindmap_cjk",
			src:  "mindmap\n  root((核心架构))\n    解析层\n      增量语法树\n    渲染层\n      公式与图表\n",
		},
	}
}

func TestMermaidAllFamiliesAndThemes(t *testing.T) {
	mr := NewMermaidRenderer()
	ctx := context.Background()

	cases := append(phaseG1MermaidCorpus(), mermaidMindmapCorpus()...)
	cases = append(cases, mermaidTestCase{
		name: "flowchart_frontmatter",
		src:  "---\ntitle: 架构流程\n---\nflowchart TD\n  Doc[文档缓冲] --> Render[RenderEngine]\n",
	})

	for _, dark := range []bool{true, false} {
		for _, tc := range cases {
			art, err := mr.RenderUncached(ctx, tc.src, dark)
			if err != nil {
				t.Fatalf("%s (dark=%v): unexpected error: %v", tc.name, dark, err)
			}
			if art.IsFallback || art.ErrorMsg != "" {
				t.Fatalf("%s (dark=%v): unexpected fallback (%q)", tc.name, dark, art.ErrorMsg)
			}
			if len(art.SVG) == 0 {
				t.Fatalf("%s (dark=%v): empty SVG output", tc.name, dark)
			}
			if art.WidthPx <= 0 || art.HeightPx <= 0 {
				t.Fatalf("%s (dark=%v): invalid SVG bounds (%.2f, %.2f)", tc.name, dark, art.WidthPx, art.HeightPx)
			}
			if bytes.Contains(art.SVG, []byte("<foreignObject")) {
				t.Fatalf("%s (dark=%v): SVG contains forbidden <foreignObject>", tc.name, dark)
			}
			if bytes.Contains(art.SVG, []byte("<filter")) {
				t.Fatalf("%s (dark=%v): SVG contains unsupported <filter>", tc.name, dark)
			}

			parsed, perr := ui.ParseSVG(art.SVG)
			if perr != nil {
				t.Fatalf("%s (dark=%v): ui.ParseSVG failed: %v", tc.name, dark, perr)
			}
			if unsup := parsed.Unsupported(); len(unsup) > 0 {
				t.Fatalf("%s (dark=%v): ui.ParseSVG unsupported elements=%v", tc.name, dark, unsup)
			}
			pw, ph := parsed.Size()
			if pw <= 0 || ph <= 0 {
				t.Fatalf("%s (dark=%v): ui.ParseSVG returned non-positive size (%.2f, %.2f)", tc.name, dark, pw, ph)
			}
		}
	}
}

func TestMermaidFallbackOnInvalidOrEmptyInput(t *testing.T) {
	mr := NewMermaidRenderer()
	ctx := context.Background()

	cases := []struct {
		name string
		src  string
	}{
		{"empty", ""},
		{"whitespace", "   \n\t  "},
		{"invalid_syntax", "not a mermaid diagram @@@"},
	}

	for _, tc := range cases {
		art, err := mr.RenderUncached(ctx, tc.src, true)
		if err != nil {
			t.Fatalf("%s: expected fallback artifact, got Go error: %v", tc.name, err)
		}
		if !art.IsFallback || strings.TrimSpace(art.ErrorMsg) == "" {
			t.Fatalf("%s: expected IsFallback=true with ErrorMsg, got %+v", tc.name, art)
		}
		if len(art.SVG) != 0 {
			t.Fatalf("%s: expected empty SVG on fallback, got %d bytes", tc.name, len(art.SVG))
		}
	}
}

func TestValidateAndMeasureMermaidSVG_StrokeWidthDoesNotShadowWidth(t *testing.T) {
	w, h, err := validateAndMeasureMermaidSVG([]byte(`<svg stroke-width="2" width="120" height="60"></svg>`))
	if err != nil {
		t.Fatalf("validateAndMeasureMermaidSVG error: %v", err)
	}
	if w != 120 || h != 60 {
		t.Fatalf("got (%.1f, %.1f), want (120.0, 60.0)", w, h)
	}

	vw, vh, err := validateAndMeasureMermaidSVG([]byte(`<svg width="100%" viewBox="0 0 240 80"></svg>`))
	if err != nil {
		t.Fatalf("validateAndMeasureMermaidSVG viewBox fallback error: %v", err)
	}
	if vw != 240 || vh != 80 {
		t.Fatalf("viewBox fallback got (%.1f, %.1f), want (240.0, 80.0)", vw, vh)
	}
}

func TestMermaidMindmapDarkLightNoDeadlock(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestMermaidMindmapDarkLightNoDeadlock exceeded 15s watchdog")
	})
	defer timer.Stop()

	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	cases := mermaidMindmapCorpus()

	for _, dark := range []bool{true, false} {
		fgHex := "#1F2328"
		bg := style.RGB(0xFF, 0xFF, 0xFF)
		fg := style.RGB(0x1F, 0x23, 0x28)
		if dark {
			fgHex = "#E6EDF3"
			bg = style.RGB(0x16, 0x1B, 0x22)
			fg = style.RGB(0xE6, 0xED, 0xF3)
		}

		type renderedMindmap struct {
			name string
			svg  *ui.SVG
			w    float32
			h    float32
		}
		var rendered []renderedMindmap
		for _, tc := range cases {
			art, rerr := svc.RenderMermaid(ctx, tc.src, dark)
			if rerr != nil {
				t.Fatalf("%s (dark=%v): RenderMermaid error: %v", tc.name, dark, rerr)
			}
			if art.IsFallback || len(art.SVG) == 0 {
				t.Fatalf("%s (dark=%v): unexpected fallback (%q)", tc.name, dark, art.ErrorMsg)
			}
			explicit := WithExplicitColor(art.SVG, fgHex)
			if bytes.Contains(explicit, []byte(`fill="currentColor"`)) {
				t.Fatalf("%s (dark=%v): currentColor remained after WithExplicitColor", tc.name, dark)
			}
			parsed, perr := ui.ParseSVG(explicit)
			if perr != nil {
				t.Fatalf("%s (dark=%v): ui.ParseSVG error: %v", tc.name, dark, perr)
			}
			if unsup := parsed.Unsupported(); len(unsup) > 0 {
				t.Fatalf("%s (dark=%v): unsupported SVG elements=%v", tc.name, dark, unsup)
			}
			w, h := art.WidthPx, art.HeightPx
			if w <= 0 || h <= 0 {
				w, h = parsed.Size()
			}
			rendered = append(rendered, renderedMindmap{name: tc.name, svg: parsed, w: w, h: h})
		}

		rects := make(map[string]ui.Rect, len(rendered))
		tt := ui.NewTesterWith(func() {
			ui.Column().Style(
				style.Width(720),
				style.Height(560),
				style.Background(bg),
				style.TextColor(fg),
				style.Padding(16),
				style.Gap(12),
			).Children(func() {
				for _, item := range rendered {
					item := item
					drawW, drawH := item.w, item.h
					if drawW > 640 {
						scale := 640 / drawW
						drawW *= scale
						drawH *= scale
					}
					if drawH > 220 {
						scale := 220 / drawH
						drawW *= scale
						drawH *= scale
					}
					el := ui.Image(item.svg).Fit(ui.Contain).Style(style.Width(drawW), style.Height(drawH))
					el.Draw(func(p *ui.Painter, r ui.Rect) {
						rects[item.name] = r
						p.Image(item.svg, r, ui.Contain)
					})
				}
			})
		}, 720, 560, ui.TesterOptions{Dark: dark})
		tt.Frame()
		tt.Frame()
		img := tt.Image()
		tt.Close()

		for _, item := range rendered {
			r, ok := rects[item.name]
			if !ok || r.W <= 0 || r.H <= 0 {
				t.Fatalf("%s (dark=%v): missing drawn rect: %+v", item.name, dark, r)
			}
			box := rectToImage(r, 0).Intersect(img.Bounds())
			inkPx := 0
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					c := img.RGBAAt(x, y)
					if dark {
						if c.R > 95 || c.G > 95 || c.B > 95 {
							inkPx++
						}
					} else if c.R < 220 || c.G < 220 || c.B < 220 {
						inkPx++
					}
				}
			}
			if inkPx <= 50 {
				t.Fatalf("%s (dark=%v): insufficient visible rendered pixels: inkPx=%d", item.name, dark, inkPx)
			}
		}
	}
}

func BenchmarkMermaid_FlowchartCJK(b *testing.B) {
	mr := NewMermaidRenderer()
	ctx := context.Background()
	src := "flowchart LR\n  输入[中文输入] --> 处理{判断}\n  处理 -->|是| 输出[渲染成功]\n  处理 -->|否| 回退[错误提示]\n"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, src, true)
		if err != nil || art.IsFallback || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}
