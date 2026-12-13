package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestPR_A3_LiveDocReadOutlineWorkspaceInfoAndApplyEdit(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "note.md")
	otherPath := filepath.Join(tmp, "closed.md")
	crlfContent := "# Intro\r\nalpha token\r\n\r\n## Details\r\nbeta token\r\ntoken repeat\r\n"
	if err := os.WriteFile(docPath, []byte(crlfContent), 0o644); err != nil {
		t.Fatalf("WriteFile docPath: %v", err)
	}
	if err := os.WriteFile(otherPath, []byte("# Closed\n"), 0o644); err != nil {
		t.Fatalf("WriteFile otherPath: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	// Read-only introspection works in ModeRead.
	infoPayload, err := model.Dispatch(ctx, ActionWorkspaceInfo)
	if err != nil {
		t.Fatalf("ActionWorkspaceInfo: %v", err)
	}
	infoMap := infoPayload.(map[string]any)
	if got := infoMap["active_file"]; got != docPath {
		t.Fatalf("workspace.info active_file=%v, want %q", got, docPath)
	}
	if got := infoMap["workspace_root"]; got != tmp {
		t.Fatalf("workspace.info workspace_root=%v, want %q", got, tmp)
	}

	readPayload, err := model.Dispatch(ctx, ActionDocRead)
	if err != nil {
		t.Fatalf("ActionDocRead: %v", err)
	}
	readMap := readPayload.(map[string]any)
	if readMap["is_open"] != true || readMap["line_ending"] != "CRLF" {
		t.Fatalf("doc.read unexpected payload: %+v", readMap)
	}
	origSHA, _ := readMap["sha256"].(string)
	if len(origSHA) != 64 {
		t.Fatalf("doc.read expected 64-char sha256, got %q", origSHA)
	}

	closedPayload, err := model.Dispatch(ctx, ActionDocReadPrefix+otherPath)
	if err != nil {
		t.Fatalf("ActionDocReadPrefix closed: %v", err)
	}
	if closedMap := closedPayload.(map[string]any); closedMap["is_open"] != false {
		t.Fatalf("expected closed file is_open=false, got %+v", closedMap)
	}

	outlinePayload, err := model.Dispatch(ctx, ActionDocOutline)
	if err != nil {
		t.Fatalf("ActionDocOutline: %v", err)
	}
	outlineBytes, _ := json.Marshal(outlinePayload)
	if !strings.Contains(string(outlineBytes), `"title":"Details"`) || !strings.Contains(string(outlineBytes), `"line":4`) {
		t.Fatalf("unexpected doc.outline JSON: %s", string(outlineBytes))
	}

	// Edit rejected in Read mode.
	if _, err := model.Dispatch(ctx, ActionDocApplyEditPrefix+`{"old_text":"alpha","new_text":"ALPHA"}`); err == nil {
		t.Fatal("expected doc.apply_edit rejected in ModeRead")
	}

	// Switch to Source mode and verify expected_sha256 guard + replace_all single-step undo + CRLF fidelity.
	model.SetMode(doc.ModeSource)

	if _, err := model.Dispatch(ctx, ActionDocApplyEditPrefix+`{"expected_sha256":"deadbeef","old_text":"alpha","new_text":"ALPHA"}`); err == nil {
		t.Fatal("expected expected_sha256 mismatch to reject edit")
	}
	if _, err := model.Dispatch(ctx, ActionDocApplyEditPrefix+`{"old_text":"token","new_text":"T"}`); err == nil {
		t.Fatal("expected ambiguous old_text without replace_all to fail")
	}

	editAllJSON, _ := json.Marshal(DocEditRequest{
		Path:           docPath,
		ExpectedSHA256: origSHA,
		OldText:        "token",
		NewText:        "TOKEN",
		ReplaceAll:     true,
	})
	editAllRes, err := model.Dispatch(ctx, ActionDocApplyEditPrefix+string(editAllJSON))
	if err != nil {
		t.Fatalf("replace_all Dispatch failed: %v", err)
	}
	editAllMap := editAllRes.(map[string]any)
	if editAllMap["replacements"] != 3 || editAllMap["dirty"] != true || editAllMap["line_ending"] != "CRLF" {
		t.Fatalf("unexpected replace_all response: %+v", editAllMap)
	}
	sess := model.ActiveSession()
	diskAfterReplace := sess.SerializedString()
	wantAfterReplace := "# Intro\r\nalpha TOKEN\r\n\r\n## Details\r\nbeta TOKEN\r\nTOKEN repeat\r\n"
	if diskAfterReplace != wantAfterReplace {
		t.Fatalf("CRLF fidelity mismatch after replace_all:\ngot:  %q\nwant: %q", diskAfterReplace, wantAfterReplace)
	}

	// Single Ctrl+Z must revert all 3 replacements atomically.
	if !model.Undo() {
		t.Fatal("expected Undo() true")
	}
	if got := sess.SerializedString(); got != crlfContent {
		t.Fatalf("single-step Undo did not restore original CRLF content:\ngot:  %q\nwant: %q", got, crlfContent)
	}

	// Line-range edit (line 2: "alpha token" -> "alpha line-edited").
	lineJSON, _ := json.Marshal(DocEditRequest{
		StartLine: 2,
		EndLine:   2,
		NewText:   "alpha line-edited",
	})
	if _, err := model.Dispatch(ctx, ActionDocApplyEditPrefix+string(lineJSON)); err != nil {
		t.Fatalf("line-range apply_edit failed: %v", err)
	}
	gotLineDisk := sess.SerializedString()
	if !strings.Contains(gotLineDisk, "# Intro\r\nalpha line-edited\r\n") {
		t.Fatalf("expected line-range edit preserving CRLF, got %q", gotLineDisk)
	}
}
