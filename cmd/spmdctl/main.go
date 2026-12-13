package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"spanmd/internal/automation"
	"spanmd/internal/ctl"
)

const version = "0.1.0-dev"

const requestTimeout = 10 * time.Second

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: spmdctl [--sock <endpoint>] [--root <dir>] <command>

SpanMD headless automation, MCP server & workspace AI CLI (SPANMD_SOCK).

Options:
      --sock <endpoint>  Automation socket path or endpoint (env: SPANMD_SOCK)
      --root <dir>       Workspace root directory (for headless/MCP/Ask commands)
  -h, --help             Print help
      --version          Print version

Live GUI IPC Commands:
  ping                   Check connectivity with a running SpanMD instance
  state                  Fetch current AppStateSnapshot JSON
  bounds [semantic_id]   Query committed bounds or a single SemanticId
  action <name>          Dispatch a named SpanMD action
  capture <out.png>      Capture settled window PNG output

Workspace, MCP & AI Commands:
  mcp                    Run stdio MCP server (NDJSON & Content-Length framing)
  ask <question|->       Ask workspace AI Q&A agent (supports --dry-run, --provider)
  tools                  List registered tool schemas as JSON
  search <query>         Run hybrid BM25 + CJK search across workspace docs
  read <path>            Read document lines & outline (prefers live GUI buffer)
`)
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithEnv(args, os.Getenv, stdout, stderr)
}

func runWithEnv(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	return runWithIO(args, getenv, os.Stdin, stdout, stderr)
}

func runWithIO(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	var sock, root string
	var pos []string
	parseFlags := true

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(pos) > 0 && isWorkspaceSubcommand(pos[0]) {
			pos = append(pos, args[i:]...)
			break
		}
		if parseFlags {
			switch {
			case arg == "--":
				parseFlags = false
				continue
			case arg == "--version" || arg == "-version":
				fmt.Fprintf(stdout, "spmdctl %s\n", version)
				return 0
			case arg == "-h" || arg == "--help" || arg == "-help":
				printUsage(stdout)
				return 0
			case arg == "--sock":
				if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
					fmt.Fprintln(stderr, "error: --sock requires an endpoint value")
					return 2
				}
				sock = strings.TrimSpace(args[i+1])
				i++
				continue
			case strings.HasPrefix(arg, "--sock="):
				val := strings.TrimSpace(strings.TrimPrefix(arg, "--sock="))
				if val == "" {
					fmt.Fprintln(stderr, "error: --sock requires a non-empty endpoint value")
					return 2
				}
				sock = val
				continue
			case arg == "--root":
				if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
					fmt.Fprintln(stderr, "error: --root requires a directory path")
					return 2
				}
				root = strings.TrimSpace(args[i+1])
				i++
				continue
			case strings.HasPrefix(arg, "--root="):
				val := strings.TrimSpace(strings.TrimPrefix(arg, "--root="))
				if val == "" {
					fmt.Fprintln(stderr, "error: --root requires a non-empty directory path")
					return 2
				}
				root = val
				continue
			case strings.HasPrefix(arg, "-"):
				fmt.Fprintf(stderr, "error: unknown flag %q\n", arg)
				return 2
			}
		}
		pos = append(pos, arg)
	}

	if len(pos) == 0 {
		fmt.Fprintln(stderr, "error: missing command (run spmdctl --help for usage)")
		return 2
	}

	if sock == "" && getenv != nil {
		sock = strings.TrimSpace(getenv(automation.EnvAutomationSock))
	}

	switch pos[0] {
	case "mcp":
		return runMCP(pos[1:], root, sock, stdin, stdout, stderr)
	case "ask":
		return runAsk(pos[1:], root, sock, stdin, stdout, stderr)
	case "tools":
		return runTools(pos[1:], stdout, stderr)
	case "search":
		return runSearch(pos[1:], root, sock, stdout, stderr)
	case "read":
		return runRead(pos[1:], root, sock, stdout, stderr)
	}

	var req automation.Request
	var captureOutPath string

	switch pos[0] {
	case "ping":
		if len(pos) != 1 {
			fmt.Fprintln(stderr, "error: ping does not accept positional arguments")
			return 2
		}
		req = automation.Request{Cmd: automation.CmdPing}
	case "state":
		if len(pos) != 1 {
			fmt.Fprintln(stderr, "error: state does not accept positional arguments")
			return 2
		}
		req = automation.Request{Cmd: automation.CmdGetState}
	case "bounds":
		if len(pos) > 2 {
			fmt.Fprintln(stderr, "error: usage: spmdctl bounds [semantic_id]")
			return 2
		}
		if len(pos) == 2 {
			if strings.TrimSpace(pos[1]) == "" {
				fmt.Fprintln(stderr, "error: semantic_id must be non-empty")
				return 2
			}
			req = automation.Request{Cmd: automation.CmdGetBounds, SemanticID: pos[1]}
		} else {
			req = automation.Request{Cmd: automation.CmdListBounds}
		}
	case "action":
		if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
			fmt.Fprintln(stderr, "error: usage: spmdctl action <name>")
			return 2
		}
		req = automation.Request{Cmd: automation.CmdDispatchAction, Action: pos[1]}
	case "capture":
		if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
			fmt.Fprintln(stderr, "error: usage: spmdctl capture <out.png>")
			return 2
		}
		captureOutPath = pos[1]
		req = automation.Request{Cmd: automation.CmdCapture}
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", pos[0])
		return 2
	}

	if sock == "" {
		fmt.Fprintf(stderr, "error: missing socket endpoint: pass --sock <endpoint> or set %s\n", automation.EnvAutomationSock)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, err := automation.SendRequest(ctx, sock, req)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if resp.Status != automation.StatusOK {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = "automation command failed"
		}
		fmt.Fprintf(stderr, "error: %s\n", msg)
		return 1
	}

	if captureOutPath != "" {
		var payload automation.CapturePayload
		if err := json.Unmarshal(resp.Data, &payload); err != nil {
			fmt.Fprintf(stderr, "error: decode capture response: %v\n", err)
			return 1
		}
		if !automation.HasPNGSignature(payload.PNG) {
			fmt.Fprintln(stderr, "error: server capture response did not contain valid PNG bytes")
			return 1
		}
		dir := filepath.Dir(captureOutPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(stderr, "error: create capture output directory: %v\n", err)
				return 1
			}
		}
		if err := os.WriteFile(captureOutPath, payload.PNG, 0o644); err != nil {
			fmt.Fprintf(stderr, "error: write capture PNG %q: %v\n", captureOutPath, err)
			return 1
		}
		summary := map[string]any{
			"path":   captureOutPath,
			"width":  payload.Width,
			"height": payload.Height,
			"bytes":  len(payload.PNG),
		}
		return printJSON(stdout, stderr, summary)
	}

	if len(bytes.TrimSpace(resp.Data)) == 0 {
		_, _ = fmt.Fprintln(stdout, "null")
		return 0
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, resp.Data, "", "  "); err != nil {
		fmt.Fprintf(stderr, "error: format response JSON: %v\n", err)
		return 1
	}
	formatted.WriteByte('\n')
	_, _ = stdout.Write(formatted.Bytes())
	return 0
}

func isWorkspaceSubcommand(cmd string) bool {
	switch cmd {
	case "mcp", "ask", "tools", "search", "read":
		return true
	default:
		return false
	}
}

func printJSON(stdout, stderr io.Writer, v any) int {
	encoded, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
		return 1
	}
	_, _ = stdout.Write(append(encoded, '\n'))
	return 0
}

func newSubFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func runMCP(args []string, root, sock string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("mcp", stderr)
	fs.StringVar(&root, "root", root, "workspace root")
	fs.StringVar(&sock, "sock", sock, "SpanMD GUI socket")
	readOnly := fs.Bool("read-only", false, "expose only read-only workspace tools")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "error: mcp accepts no positional arguments")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &ctl.MCPServer{
		Space:    ctl.NewSpace(ctl.SpaceConfig{Root: root, Sock: sock}),
		Registry: ctl.NewToolRegistry(*readOnly),
		Version:  version,
	}
	if err := srv.Serve(ctx, stdin, stdout); err != nil && ctx.Err() == nil {
		fmt.Fprintf(stderr, "error: mcp server: %v\n", err)
		return 1
	}
	return 0
}

func runTools(args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("tools", stderr)
	readOnly := fs.Bool("read-only", false, "show only read-only tools")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "error: tools accepts no positional arguments")
		return 2
	}
	reg := ctl.NewToolRegistry(*readOnly)
	specs := reg.Specs()
	items := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		items = append(items, map[string]any{
			"name":        sp.Name,
			"description": sp.Description,
			"read_only":   sp.ReadOnly,
			"inputSchema": sp.InputSchema,
		})
	}
	return printJSON(stdout, stderr, map[string]any{
		"count": len(items),
		"tools": items,
	})
}

func runSearch(args []string, root, sock string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("search", stderr)
	fs.StringVar(&root, "root", root, "workspace root")
	fs.StringVar(&sock, "sock", sock, "SpanMD GUI socket")
	limit := fs.Int("limit", ctl.DefaultMaxSearchLimit, "maximum search results")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		fmt.Fprintln(stderr, "error: usage: spmdctl search [--root <dir>] [--limit N] <query>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	space := ctl.NewSpace(ctl.SpaceConfig{Root: root, Sock: sock})
	res, err := space.Search(ctx, query, *limit)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(stdout, stderr, res)
}

func runRead(args []string, root, sock string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("read", stderr)
	fs.StringVar(&root, "root", root, "workspace root")
	fs.StringVar(&sock, "sock", sock, "SpanMD GUI socket")
	startLine := fs.Int("start", 1, "1-based start line")
	endLine := fs.Int("end", 0, "1-based inclusive end line")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "error: usage: spmdctl read [--root <dir>] [--start N] [--end M] [path]")
		return 2
	}
	path := ""
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	space := ctl.NewSpace(ctl.SpaceConfig{Root: root, Sock: sock})
	res, err := space.ReadDocument(ctx, path, *startLine, *endLine, 200, ctl.DefaultMaxReadChars)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(stdout, stderr, res)
}

func runAsk(args []string, root, sock string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("ask", stderr)
	fs.StringVar(&root, "root", root, "workspace root")
	fs.StringVar(&sock, "sock", sock, "SpanMD GUI socket")
	provider := fs.String("provider", "", "AI provider: openai|anthropic")
	baseURL := fs.String("base-url", "", "custom API base URL")
	apiKey := fs.String("api-key", "", "API key (or OPENAI_API_KEY / ANTHROPIC_API_KEY)")
	model := fs.String("model", "", "model identifier")
	maxSteps := fs.Int("max-steps", ctl.DefaultMaxAskSteps, "maximum tool-call turns")
	allowWrite := fs.Bool("allow-write", false, "enable write/edit tools during Q&A")
	asJSON := fs.Bool("json", false, "output structured JSON response")
	dryRun := fs.Bool("dry-run", false, "run local retrieval without remote AI HTTP call")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	question := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if question == "-" && stdin != nil {
		raw, err := io.ReadAll(io.LimitReader(stdin, 256*1024))
		if err != nil {
			fmt.Fprintf(stderr, "error: read question from stdin: %v\n", err)
			return 1
		}
		question = strings.TrimSpace(string(raw))
	}
	if question == "" {
		fmt.Fprintln(stderr, "error: usage: spmdctl ask [--root <dir>] [--dry-run] <question|->")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	space := ctl.NewSpace(ctl.SpaceConfig{Root: root, Sock: sock})
	var onDelta func(string)
	if !*asJSON {
		onDelta = func(s string) {
			_, _ = io.WriteString(stdout, s)
		}
	}
	res, err := ctl.Ask(ctx, space, ctl.AskConfig{
		Provider:   *provider,
		BaseURL:    *baseURL,
		APIKey:     *apiKey,
		Model:      *model,
		MaxSteps:   *maxSteps,
		AllowWrite: *allowWrite,
		DryRun:     *dryRun,
		OnDelta:    onDelta,
	}, question)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		return printJSON(stdout, stderr, res)
	}
	if !strings.HasSuffix(res.Answer, "\n") {
		_, _ = fmt.Fprintln(stdout)
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
