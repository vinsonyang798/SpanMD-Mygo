package render

import (
	"bytes"
	"context"
	"strings"
	"testing"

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

func TestMermaidAllFamiliesAndThemes(t *testing.T) {
	mr := NewMermaidRenderer()
	ctx := context.Background()

	cases := append(phaseG1MermaidCorpus(), mermaidTestCase{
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
