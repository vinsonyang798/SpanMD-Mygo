//go:build ignore

package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"spanmd/internal/render"
)

func readProcVmRSSMiB() float64 {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kib, err := strconv.ParseFloat(fields[1], 64)
				if err == nil {
					return kib / 1024.0
				}
			}
		}
	}
	return 0
}

func main() {
	startupRSS := readProcVmRSSMiB()

	t0 := time.Now()
	eng, err := render.NewEngineService()
	coldInitMs := float64(time.Since(t0).Nanoseconds()) / 1e6
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewEngineService failed: %v\n", err)
		os.Exit(1)
	}
	defer eng.Close()

	ctx := context.Background()
	errCount := 0

	mathCorpus := []struct {
		latex    string
		display  bool
		wantTier render.Tier
	}{
		{`E = mc^2`, false, render.TierDirect},
		{`\text{速度 } v = \frac{s}{t}`, false, render.TierDegradeRender},
		{`\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`, true, render.TierDirect},
		{`\boxed{E = mc^2} + \cancel{x}`, true, render.TierDirect},
		{`\text{速度 } v = \frac{s}{t}`, true, render.TierDegradeRender},
		{`x^2 + y^2 = 1 \tag{1}`, true, render.TierDegradeRender},
		{`\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}`, true, render.TierDegradeRender},
		{`\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}`, true, render.TierDegradeRender},
		{`\text{旋转矩阵 } R(\theta) = \begin{pmatrix} \cos\theta & -\sin\theta \\ \sin\theta & \cos\theta \end{pmatrix}`, true, render.TierDegradeRender},
		{`\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}`, true, render.TierDegradeRender},
		{`\textcolor{#ff6b6b}{\text{重点}}:\; \colorbox{yellow}{a + b} + \textcolor{notacolor}{c} + \textcolor[RGB]{255,107,107}{\text{红字}}`, true, render.TierDegradeRender},
		{`\ce{CO2 + H2O <=> H2CO3}`, true, render.TierSourcePill},
		{`\frac{1}{`, true, render.TierErrorCard},
	}

	for _, tc := range mathCorpus {
		art, err := eng.RenderMath(ctx, render.MathRequest{LaTeX: tc.latex, Display: tc.display})
		if err != nil || art.Tier != tc.wantTier {
			errCount++
			fmt.Fprintf(os.Stderr, "math error on %q: err=%v art=%+v\n", tc.latex, err, art)
		}
		if (tc.wantTier == render.TierDirect || tc.wantTier == render.TierDegradeRender) && len(art.SVG) == 0 {
			errCount++
			fmt.Fprintf(os.Stderr, "math empty SVG on %q\n", tc.latex)
		}
	}

	mermaidCorpus := []string{
		"flowchart LR\n  A[Start] --> B{Decision}\n  B -->|Yes| C[Done]\n",
		"flowchart LR\n  输入[中文输入] --> 处理{判断}\n  处理 -->|是| 输出[渲染成功]\n",
		"sequenceDiagram\n  用户->>编辑器: 输入中文\n  编辑器-->>预览: 增量渲染\n",
		"classDiagram\n  class WorkspaceFs {\n    +ReadDocument()\n    +Watch()\n  }\n  WorkspaceFs <|-- LocalFs\n",
		"stateDiagram-v2\n  [*] --> Read\n  Read --> LivePreview\n  LivePreview --> Source\n",
		"erDiagram\n  DOCUMENT ||--o{ BLOCK : contains\n  BLOCK ||--o{ SPAN : holds\n",
		"gantt\n  title SpanMD Port\n  section Spike\n  Render :a1, 2026-12-09, 2d\n",
		"pie title Modules\n  \"ui\" : 45\n  \"doc\" : 25\n  \"render\" : 20\n  \"fs\" : 10\n",
	}

	for i, src := range mermaidCorpus {
		dia, err := eng.RenderMermaid(ctx, src, true)
		if err != nil || dia.IsFallback || len(dia.SVG) == 0 {
			errCount++
			fmt.Fprintf(os.Stderr, "mermaid[%d] failed: err=%v dia=%+v\n", i, err, dia)
		}
	}

	badDia, err := eng.RenderMermaid(ctx, "not a mermaid diagram @@@", true)
	if err != nil || !badDia.IsFallback || badDia.ErrorMsg == "" {
		errCount++
		fmt.Fprintf(os.Stderr, "invalid mermaid did not fallback cleanly: err=%v dia=%+v\n", err, badDia)
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	postCorpusRSS := readProcVmRSSMiB()
	postCorpusHeap := float64(ms.HeapAlloc) / (1024.0 * 1024.0)

	for i := 0; i < 100; i++ {
		tex := fmt.Sprintf(`\text{速度}_{%d} v = \int_0^1 x^%d\,dx \tag{%d}`, i, (i%9)+1, i+1)
		art, err := eng.RenderMath(ctx, render.MathRequest{LaTeX: tex, Display: true})
		if err != nil || art.Tier != render.TierDegradeRender || len(art.SVG) == 0 {
			errCount++
			fmt.Fprintf(os.Stderr, "100-loop formula %d failed: err=%v\n", i, err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&ms)
	post100RSS := readProcVmRSSMiB()
	post100Heap := float64(ms.HeapAlloc) / (1024.0 * 1024.0)

	fmt.Printf("STARTUP_RSS_MIB=%.2f COLD_INIT_MS=%.3f POST_CORPUS_RSS_MIB=%.2f POST_CORPUS_HEAP_MIB=%.2f POST_100_RSS_MIB=%.2f POST_100_HEAP_MIB=%.2f ERRORS=%d\n",
		startupRSS, coldInitMs, postCorpusRSS, postCorpusHeap, post100RSS, post100Heap, errCount)
	if errCount > 0 {
		os.Exit(1)
	}
}
