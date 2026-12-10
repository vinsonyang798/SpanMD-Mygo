package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spanmd/internal/automation"
)

const version = "0.1.0-dev"

const requestTimeout = 10 * time.Second

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: spmdctl [--sock <endpoint>] <command>

SpanMD headless automation & introspection CLI (SPANMD_SOCK).

Options:
      --sock <endpoint>  Automation socket path or endpoint (env: SPANMD_SOCK)
  -h, --help             Print help
      --version          Print version

Commands:
  ping                   Check connectivity with a running SpanMD instance
  state                  Fetch current AppStateSnapshot JSON
  bounds [semantic_id]   Query committed bounds or a single SemanticId
  action <name>          Dispatch a named SpanMD action
  capture <out.png>      Capture settled window PNG output
`)
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithEnv(args, os.Getenv, stdout, stderr)
}

func runWithEnv(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var sock string
	var pos []string
	parseFlags := true

	for i := 0; i < len(args); i++ {
		arg := args[i]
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

	if sock == "" && getenv != nil {
		sock = strings.TrimSpace(getenv(automation.EnvAutomationSock))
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
		encoded, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "error: encode capture summary: %v\n", err)
			return 1
		}
		_, _ = stdout.Write(append(encoded, '\n'))
		return 0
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

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
