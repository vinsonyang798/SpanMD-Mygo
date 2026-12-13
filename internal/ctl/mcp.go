package ctl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

const MaxMCPMessageBytes = 4 << 20

type MCPServer struct {
	Space    *Space
	Registry *ToolRegistry
	Version  string
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *MCPServer) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if s.Registry == nil {
		s.Registry = NewToolRegistry(false)
	}
	br := bufio.NewReaderSize(r, 64*1024)
	bw := bufio.NewWriter(w)
	lastContentLength := false

	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		payload, useCL, err := readMCPFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			_ = writeMCPFrame(bw, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: err.Error()},
			}, lastContentLength)
			return err
		}
		lastContentLength = useCL

		var req rpcRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			if wErr := writeMCPFrame(bw, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			}, useCL); wErr != nil {
				return wErr
			}
			continue
		}

		isNotification := len(bytes.TrimSpace(req.ID)) == 0 || bytes.Equal(bytes.TrimSpace(req.ID), []byte("null"))
		resp := s.handleRequest(ctx, req)
		if isNotification && resp == nil {
			continue
		}
		if resp == nil {
			continue
		}
		if wErr := writeMCPFrame(bw, *resp, useCL); wErr != nil {
			return wErr
		}
	}
}

func readMCPFrame(br *bufio.Reader) ([]byte, bool, error) {
	for {
		b, err := br.Peek(1)
		if err != nil {
			return nil, false, err
		}
		if b[0] == ' ' || b[0] == '\t' || b[0] == '\r' || b[0] == '\n' {
			_, _ = br.ReadByte()
			continue
		}
		break
	}
	first, err := br.Peek(1)
	if err != nil {
		return nil, false, err
	}
	if first[0] == '{' || first[0] == '[' {
		line, err := readBoundedLine(br, MaxMCPMessageBytes)
		if err != nil {
			return nil, false, err
		}
		return bytes.TrimSpace(line), false, nil
	}

	contentLen := -1
	for {
		line, err := readBoundedLine(br, 16*1024)
		if err != nil {
			return nil, true, err
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			break
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
			n, convErr := strconv.Atoi(strings.TrimSpace(v))
			if convErr != nil || n < 0 || n > MaxMCPMessageBytes {
				return nil, true, fmt.Errorf("invalid Content-Length %q", v)
			}
			contentLen = n
		}
	}
	if contentLen < 0 {
		return nil, true, errors.New("missing Content-Length header")
	}
	buf := make([]byte, contentLen)
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil, true, err
	}
	return buf, true, nil
}

func readBoundedLine(br *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(out)+len(frag) > limit {
			return nil, fmt.Errorf("frame exceeds %d bytes", limit)
		}
		out = append(out, frag...)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if len(out) > 0 && errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, err
		}
	}
}

func writeMCPFrame(bw *bufio.Writer, v any, useCL bool) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if useCL {
		if _, err := fmt.Fprintf(bw, "Content-Length: %d\r\n\r\n", len(raw)); err != nil {
			return err
		}
		if _, err := bw.Write(raw); err != nil {
			return err
		}
	} else {
		if _, err := bw.Write(raw); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
	}
	return bw.Flush()
}

func (s *MCPServer) handleRequest(ctx context.Context, req rpcRequest) *rpcResponse {
	id := req.ID
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}

	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		return nil
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		proto := "2024-11-05"
		switch params.ProtocolVersion {
		case "2025-03-26", "2024-11-05":
			proto = params.ProtocolVersion
		}
		ver := s.Version
		if ver == "" {
			ver = "0.1.0-dev"
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "spmdctl",
					"version": ver,
				},
			},
		}
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{}}
	case "tools/list":
		specs := s.Registry.Specs()
		tools := make([]map[string]any, 0, len(specs))
		for _, sp := range specs {
			tools = append(tools, map[string]any{
				"name":        sp.Name,
				"description": sp.Description,
				"inputSchema": sp.InputSchema,
			})
		}
		return &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"tools": tools}}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()},
			}
		}
		if _, ok := s.Registry.Lookup(params.Name); !ok {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32602, Message: fmt.Sprintf("unknown or disabled tool %q", params.Name)},
			}
		}
		res, callErr := s.Registry.Call(ctx, s.Space, params.Name, params.Arguments)
		if callErr != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Result: map[string]any{
					"content": []map[string]any{{"type": "text", "text": callErr.Error()}},
					"isError": true,
				},
			}
		}
		encoded, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			encoded = []byte(fmt.Sprintf("%v", res))
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(encoded)}},
				"isError": false,
			},
		}
	case "resources/list":
		if s.Space == nil {
			return &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"resources": []any{}}}
		}
		res, err := s.Space.ListFiles(ctx, "", "", 200)
		if err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32000, Message: err.Error()},
			}
		}
		files, _ := res["files"].([]FileItem)
		resources := make([]map[string]any, 0, len(files))
		for _, f := range files {
			if !isSearchableDocExt(f.Path) {
				continue
			}
			resources = append(resources, map[string]any{
				"uri":      "spanmd:///" + strings.TrimPrefix(f.RelPath, "/"),
				"name":     f.RelPath,
				"mimeType": "text/markdown",
			})
		}
		return &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"resources": resources}}
	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32602, Message: "invalid resources/read params: " + err.Error()},
			}
		}
		rel, ok := parseSpanMDURI(params.URI)
		if !ok {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32602, Message: fmt.Sprintf("unsupported resource URI %q", params.URI)},
			}
		}
		docRes, readErr := s.Space.ReadDocument(ctx, rel, 1, 0, 1000, 100000)
		if readErr != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32000, Message: readErr.Error()},
			}
		}
		txt, _ := docRes["content"].(string)
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"contents": []map[string]any{{
					"uri":      params.URI,
					"mimeType": "text/markdown",
					"text":     txt,
				}},
			},
		}
	default:
		if len(bytes.TrimSpace(req.ID)) == 0 || bytes.Equal(bytes.TrimSpace(req.ID), []byte("null")) {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)},
		}
	}
}

func parseSpanMDURI(rawURI string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil || u.Scheme != "spanmd" {
		return "", false
	}
	rel := strings.TrimPrefix(u.Path, "/")
	if rel == "" {
		return "", false
	}
	return rel, true
}
