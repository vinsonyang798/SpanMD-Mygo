//go:build ignore

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"spanmd/internal/render"
)

type soakManifest struct {
	ByteSize           int                    `json:"byte_size"`
	HeadingCount       int                    `json:"heading_count"`
	TableCount         int                    `json:"table_count"`
	FormulaCount       int                    `json:"formula_count"`
	MermaidCount       int                    `json:"mermaid_count"`
	ExpectedTierCounts [4]int                 `json:"expected_tier_counts"`
	CorpusMetrics      render.MetricsSnapshot `json:"corpus_metrics"`
}

func main() {
	mdOut := flag.String("md-out", "", "output Markdown path")
	metaOut := flag.String("meta-out", "", "output manifest JSON path")
	flag.Parse()

	if *mdOut == "" || *metaOut == "" {
		fmt.Fprintln(os.Stderr, "usage: go run scripts/gen_soak_doc.go --md-out <path> --meta-out <path>")
		os.Exit(2)
	}

	doc := render.GenerateDenseSoakMarkdown(render.DefaultSoakDocConfig())

	eng, err := render.NewEngineService()
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewEngineService: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = eng.Close() }()

	ctx := context.Background()
	corpusMetrics, err := render.EvaluateFormulaCorpus(ctx, eng, doc.FormulaRequests)
	if err != nil {
		fmt.Fprintf(os.Stderr, "EvaluateFormulaCorpus: %v\n", err)
		os.Exit(1)
	}
	for i, src := range doc.MermaidSources {
		art, derr := eng.RenderMermaid(ctx, src, true)
		if derr != nil || art == nil || art.IsFallback || len(art.SVG) == 0 {
			fmt.Fprintf(os.Stderr, "RenderMermaid[%d] failed: err=%v art=%+v\n", i, derr, art)
			os.Exit(1)
		}
	}

	manifest := soakManifest{
		ByteSize:           doc.ByteSize,
		HeadingCount:       doc.HeadingCount,
		TableCount:         doc.TableCount,
		FormulaCount:       len(doc.FormulaRequests),
		MermaidCount:       len(doc.MermaidSources),
		ExpectedTierCounts: doc.ExpectedTierCounts,
		CorpusMetrics:      corpusMetrics,
	}

	if err := os.MkdirAll(filepath.Dir(*mdOut), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "MkdirAll md: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*mdOut, []byte(doc.Markdown), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "WriteFile md: %v\n", err)
		os.Exit(1)
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "MarshalIndent manifest: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(*metaOut), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "MkdirAll meta: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*metaOut, append(encoded, '\n'), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "WriteFile meta: %v\n", err)
		os.Exit(1)
	}
}
