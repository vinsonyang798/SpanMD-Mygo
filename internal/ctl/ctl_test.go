package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spanmd/internal/automation"
)

func TestMarkdownOutlineAndBM25CJKSearch(t *testing.T) {
	md := strings.Join([]string{
		"---",
		"title: Frontmatter Should Be Ignored",
		"---",
		"# 总览 Overview",
		"",
		"```markdown",
		"# Fenced Fake Heading",
		"```",
		"",
		"## 渲染架构",
		"SpanMD 使用纯 Go 进行数学公式渲染与表格编辑。",
		"",
		"Setext Title",
		"============",
		"Duplicate Heading",
		"",
		"## 渲染架构",
		"第二段。",
	}, "\n")

	outline := ExtractOutline(md)
	if len(outline) != 4 {
		t.Fatalf("ExtractOutline count=%d, want 4: %+v", len(outline), outline)
	}
	if outline[0].Title != "总览 Overview" || outline[0].Line != 4 {
		t.Fatalf("heading 0=%+v, want 总览 Overview at line 4", outline[0])
	}
	if outline[1].Title != "渲染架构" || outline[1].AnchorID != "渲染架构" {
		t.Fatalf("heading 1=%+v", outline[1])
	}
	if outline[2].Title != "Setext Title" || outline[2].Level != 1 {
		t.Fatalf("heading 2=%+v, want Setext level 1", outline[2])
	}
	if outline[3].AnchorID != "渲染架构-1" {
		t.Fatalf("duplicate heading slug=%q, want 渲染架构-1", outline[3].AnchorID)
	}

	it, secText, trunc, err := ExtractSection(md, "渲染架构-1", 500)
	if err != nil || trunc || !strings.Contains(secText, "第二段") || it.Line != 17 {
		t.Fatalf("ExtractSection got item=%+v trunc=%v err=%v text=%q", it, trunc, err, secText)
	}

	hits := SearchWorkspace([]SearchDoc{
		{Path: "a.md", Content: "# Notes\n无关内容。\n"},
		{Path: "b.md", Content: md, Dirty: true},
	}, "公式渲染", 10)
	if len(hits) == 0 || hits[0].Path != "b.md" || !hits[0].Dirty || hits[0].Heading != "渲染架构" {
		t.Fatalf("SearchWorkspace CJK hits=%+v, want top hit b.md dirty in section 渲染架构", hits)
	}
}

func TestSpaceAntiSplitBrainAndLiveOverlayAndSecurity(t *testing.T) {
	tmp := t.TempDir()
	notePath := filepath.Join(tmp, "mixed.md")
	outsidePath := filepath.Join(filepath.Dir(tmp), "secret-outside.md")
	_ = os.WriteFile(outsidePath, []byte("# Secret"), 0o644)
	t.Cleanup(func() { _ = os.Remove(outsidePath) })

	mixedRaw := "# Top\r\nalpha line\nmid line\r\nend line\r\n"
	if err := os.WriteFile(notePath, []byte(mixedRaw), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	subDir := filepath.Join(tmp, "docs")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested.md"), []byte("# Nested Doc\nNested keyword findme.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile nested: %v", err)
	}
	symlinkEscape := filepath.Join(tmp, "link-out.md")
	if err := os.Symlink(outsidePath, symlinkEscape); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	ctx := context.Background()

	// 1. Pre-dial failure falls back safely to headless WorkspaceFs and rejects traversal/symlink escape.
	missingSock := filepath.Join(tmp, "not-running.sock")
	spOffline := NewSpace(SpaceConfig{Root: tmp, Sock: missingSock})
	if _, stErr := spOffline.GetState(ctx); stErr == nil || !strings.Contains(stErr.Error(), "not running") {
		t.Fatalf("expected clear 'not running' error from offline GetState, got %v", stErr)
	}
	if _, bErr := spOffline.ListBounds(ctx, ""); bErr == nil || !strings.Contains(bErr.Error(), "not running") {
		t.Fatalf("expected clear 'not running' error from offline ListBounds, got %v", bErr)
	}
	if listRes, lErr := spOffline.ListFiles(ctx, "docs/", "*.md", 20); lErr != nil || listRes["count"] != 1 {
		t.Fatalf("expected nested docs/nested.md returned via Children traversal, got res=%+v err=%v", listRes, lErr)
	}
	if _, _, _, err := spOffline.ResolveWithinRoot(ctx, "../secret-outside.md"); err == nil {
		t.Fatal("expected ../ traversal rejected")
	}
	if _, _, _, err := spOffline.ResolveWithinRoot(ctx, "link-out.md"); err == nil {
		t.Fatal("expected symlink escape rejected")
	}

	// Headless ReplaceText preserves mixed LF/CRLF on untouched lines verbatim.
	res, err := spOffline.ReplaceText(ctx, "mixed.md", "", "alpha line", "ALPHA_EDITED", false)
	if err != nil {
		t.Fatalf("headless ReplaceText: %v", err)
	}
	if res["target"] != "disk" || res["line_ending"] != "MIXED" {
		t.Fatalf("unexpected headless ReplaceText result: %+v", res)
	}
	diskAfter, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	wantMixed := "# Top\r\nALPHA_EDITED\nmid line\r\nend line\r\n"
	if string(diskAfter) != wantMixed {
		t.Fatalf("MIXED line endings corrupted:\ngot:  %q\nwant: %q", string(diskAfter), wantMixed)
	}

	// 2. Post-dial accept + drop NEVER falls back to disk I/O (anti-split-brain).
	dropSock := filepath.Join(tmp, "drop.sock")
	ln, err := net.Listen("unix", dropSock)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(dropSock)
	}()
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	spDrop := NewSpace(SpaceConfig{Root: tmp, Sock: dropSock, Timeout: time.Second})
	if _, err := spDrop.ReadDocument(ctx, "mixed.md", 1, 10, 100, 10000); err == nil {
		t.Fatal("expected post-dial drop NOT to fall back silently to headless ReadDocument")
	}
	if _, err := spDrop.ReplaceText(ctx, "mixed.md", "", "ALPHA_EDITED", "SPLIT_BRAIN", false); err == nil {
		t.Fatal("expected post-dial drop NOT to fall back silently to headless disk write")
	}
	diskVerify, _ := os.ReadFile(notePath)
	if strings.Contains(string(diskVerify), "SPLIT_BRAIN") {
		t.Fatalf("split-brain wrote to disk after accepted connection dropped!")
	}

	// 3. Connected live GUI mock overlay: unsaved buffer returned on Read/Search and edited via doc.apply_edit:.
	liveSock := filepath.Join(tmp, "live.sock")
	reg := automation.NewRegistry()
	var mu sync.Mutex
	liveContent := "# Top\nUnsaved Live Buffer TokenXYZ"
	liveSHA := SHA256Hex(liveContent)
	var appliedActions []string

	reg.SetActionDispatcher(func(_ context.Context, action string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		appliedActions = append(appliedActions, action)
		switch {
		case action == "workspace.info":
			return map[string]any{
				"workspace_root": tmp,
				"active_file":    notePath,
				"editor_mode":    "source",
				"open_tabs":      []string{notePath},
				"open_docs": []map[string]any{{
					"path":        notePath,
					"dirty":       true,
					"line_ending": "MIXED",
					"sha256":      liveSHA,
					"line_count":  CountLinesLF(liveContent),
				}},
			}, nil
		case action == "doc.read:"+notePath || action == "doc.read":
			return map[string]any{
				"path":           notePath,
				"workspace_root": tmp,
				"is_open":        true,
				"dirty":          true,
				"line_ending":    "MIXED",
				"content":        liveContent,
				"sha256":         liveSHA,
				"line_count":     CountLinesLF(liveContent),
				"outline":        ExtractOutline(liveContent),
			}, nil
		case strings.HasPrefix(action, "doc.apply_edit:"):
			var req struct {
				OldText string `json:"old_text"`
				NewText string `json:"new_text"`
			}
			_ = json.Unmarshal([]byte(strings.TrimPrefix(action, "doc.apply_edit:")), &req)
			liveContent = strings.Replace(liveContent, req.OldText, req.NewText, 1)
			liveSHA = SHA256Hex(liveContent)
			return map[string]any{
				"path":         notePath,
				"sha256":       liveSHA,
				"replacements": 1,
				"dirty":        true,
			}, nil
		default:
			return map[string]any{"dispatched": action}, nil
		}
	})
	bridge, err := automation.StartBridge(automation.BridgeConfig{
		Endpoint: liveSock,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer func() { _ = bridge.Close() }()

	spLive := NewSpace(SpaceConfig{Root: tmp, Sock: liveSock})
	readLive, err := spLive.ReadDocument(ctx, "mixed.md", 1, 20, 100, 10000)
	if err != nil {
		t.Fatalf("live ReadDocument: %v", err)
	}
	if readLive["source"] != "gui" || readLive["dirty"] != true || !strings.Contains(readLive["content"].(string), "TokenXYZ") {
		t.Fatalf("expected live unsaved GUI buffer overlay, got %+v", readLive)
	}

	searchLive, err := spLive.Search(ctx, "TokenXYZ", 5)
	if err != nil {
		t.Fatalf("live Search: %v", err)
	}
	if searchLive["count"].(int) != 1 {
		t.Fatalf("expected search to find TokenXYZ in live dirty overlay, got %+v", searchLive)
	}

	editLive, err := spLive.ReplaceText(ctx, "mixed.md", liveSHA, "TokenXYZ", "TokenUPDATED", false)
	if err != nil {
		t.Fatalf("live ReplaceText: %v", err)
	}
	if editLive["target"] != "gui" {
		t.Fatalf("expected edit routed via live GUI, got %+v", editLive)
	}
}

func TestMCPDualFramingSchemaParityAndReadOnly(t *testing.T) {
	tmp := t.TempDir()
	mdPath := filepath.Join(tmp, "guide.md")
	if err := os.WriteFile(mdPath, []byte("# Guide\nHello MCP world.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	space := NewSpace(SpaceConfig{Root: tmp})
	roReg := NewToolRegistry(true)

	// Confirm read-only registry blocks mutating tools.
	if _, err := roReg.Call(context.Background(), space, "replace_text", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected replace_text disabled in read-only ToolRegistry")
	}

	// 1. NDJSON framing round-trip.
	srv := &MCPServer{Space: space, Registry: roReg, Version: "test-1.0"}
	var ndIn bytes.Buffer
	ndIn.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read_document","arguments":{"path":"guide.md"}}}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"replace_text","arguments":{}}}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":6,"method":"resources/list"}` + "\n")
	ndIn.WriteString(`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"spanmd:///guide.md"}}` + "\n")
	ndIn.WriteString(`{invalid-json` + "\n")

	var ndOut bytes.Buffer
	if err := srv.Serve(context.Background(), &ndIn, &ndOut); err != nil {
		t.Fatalf("MCP NDJSON Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(ndOut.String()), "\n")
	// 8 responses (notification emits nothing, invalid JSON emits parse error before EOF).
	if len(lines) != 8 {
		t.Fatalf("expected 8 NDJSON response lines, got %d:\n%s", len(lines), ndOut.String())
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	specs := roReg.Specs()
	if len(listResp.Result.Tools) != len(specs) {
		t.Fatalf("MCP tools/list len=%d != ToolRegistry.Specs len=%d", len(listResp.Result.Tools), len(specs))
	}
	for i, sp := range specs {
		if listResp.Result.Tools[i].Name != sp.Name {
			t.Fatalf("schema drift at %d: %q != %q", i, listResp.Result.Tools[i].Name, sp.Name)
		}
	}
	if !strings.Contains(lines[3], "Hello MCP world.") || !strings.Contains(lines[4], `-32602`) || !strings.Contains(lines[5], `spanmd:///guide.md`) || !strings.Contains(lines[6], "Hello MCP world.") || !strings.Contains(lines[7], `-32700`) {
		t.Fatalf("unexpected MCP NDJSON outputs:\n%s", ndOut.String())
	}

	// 2. Content-Length LSP framing round-trip.
	frame := func(s string) string {
		return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(s), s)
	}
	var clIn bytes.Buffer
	clIn.WriteString(frame(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	clIn.WriteString(frame(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_workspace","arguments":{"query":"Hello"}}}`))
	var clOut bytes.Buffer
	if err := srv.Serve(context.Background(), &clIn, &clOut); err != nil {
		t.Fatalf("MCP Content-Length Serve: %v", err)
	}
	outStr := clOut.String()
	if !strings.HasPrefix(outStr, "Content-Length:") || !strings.Contains(outStr, "guide.md") {
		t.Fatalf("unexpected Content-Length MCP response:\n%s", outStr)
	}
}

func TestAskOpenAIAnthropicDryRunAndNilOnDelta(t *testing.T) {
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "arch.md")
	if err := os.WriteFile(docPath, []byte("# Architecture\nSpanMD stores documents cleanly via WorkspaceFs.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	space := NewSpace(SpaceConfig{Root: tmp})
	ctx := context.Background()

	// 1. DryRun works locally with zero network and nil OnDelta.
	dryRes, err := Ask(ctx, space, AskConfig{DryRun: true}, "WorkspaceFs")
	if err != nil || !dryRes.DryRun || !strings.Contains(dryRes.Answer, "arch.md") {
		t.Fatalf("DryRun failed: res=%+v err=%v", dryRes, err)
	}

	// 2. OpenAI multi-turn tool call loop + read-only tool schema check.
	oaiTurn := 0
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []map[string]any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, tool := range body.Tools {
			fn, _ := tool["function"].(map[string]any)
			if fn["name"] == "replace_text" || fn["name"] == "create_document" {
				t.Errorf("read-only Ask exposed mutating tool %v", fn["name"])
			}
		}
		oaiTurn++
		w.Header().Set("Content-Type", "application/json")
		if oaiTurn == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"search_workspace","arguments":"{\"query\":\"WorkspaceFs\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Answer from arch.md via WorkspaceFs."}}]}`))
	}))
	defer oaiSrv.Close()

	var streamed strings.Builder
	oaiRes, err := Ask(ctx, space, AskConfig{
		Provider: "openai",
		BaseURL:  oaiSrv.URL,
		APIKey:   "test-key",
		Model:    "gpt-test",
		OnDelta:  func(s string) { streamed.WriteString(s) },
	}, "How are docs stored?")
	if err != nil {
		t.Fatalf("OpenAI Ask failed: %v", err)
	}
	if oaiRes.Steps != 2 || len(oaiRes.ToolCalls) != 1 || oaiRes.ToolCalls[0].Tool != "search_workspace" || !strings.Contains(streamed.String(), "arch.md") {
		t.Fatalf("unexpected OpenAI AskResult: %+v streamed=%q", oaiRes, streamed.String())
	}

	// 3. Anthropic multi-turn tool call loop with nil OnDelta.
	antTurn := 0
	antSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		antTurn++
		w.Header().Set("Content-Type", "application/json")
		if antTurn == 1 {
			_, _ = w.Write([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"read_document","input":{"path":"arch.md"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"Verified arch.md via Anthropic loop."}]}`))
	}))
	defer antSrv.Close()

	antRes, err := Ask(ctx, space, AskConfig{
		Provider: "anthropic",
		BaseURL:  antSrv.URL,
		APIKey:   "ant-key",
		Model:    "claude-test",
	}, "Summarize arch.md")
	if err != nil {
		t.Fatalf("Anthropic Ask failed: %v", err)
	}
	if antRes.Steps != 2 || len(antRes.ToolCalls) != 1 || antRes.ToolCalls[0].Tool != "read_document" || !strings.Contains(antRes.Answer, "Anthropic loop") {
		t.Fatalf("unexpected Anthropic AskResult: %+v", antRes)
	}
}
