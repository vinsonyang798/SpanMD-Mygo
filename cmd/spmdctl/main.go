package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const version = "0.1.0-dev"

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: spmdctl [--sock <endpoint>] <command>

SpanMD headless automation & introspection CLI (SPANMD_SOCK).

Options:
      --sock <endpoint>  Automation socket path or Windows named pipe (env: SPANMD_SOCK)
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
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--version" || arg == "-version":
			fmt.Fprintf(stdout, "spmdctl %s\n", version)
			return 0
		case arg == "-h" || arg == "--help" || arg == "-help":
			printUsage(stdout)
			return 0
		case arg == "--sock":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(stderr, "error: --sock requires an endpoint value")
				return 2
			}
			i++
		case strings.HasPrefix(arg, "--sock="):
			if strings.TrimPrefix(arg, "--sock=") == "" {
				fmt.Fprintln(stderr, "error: --sock requires a non-empty endpoint value")
				return 2
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "error: unknown flag %q\n", arg)
			return 2
		default:
			pos = append(pos, arg)
		}
	}

	if len(pos) == 0 {
		fmt.Fprintln(stderr, "error: missing command (run spmdctl --help for usage)")
		return 2
	}

	switch pos[0] {
	case "ping", "state", "bounds", "action", "capture":
		fmt.Fprintf(stderr, "error: command %q IPC bridge lands in PR-07\n", pos[0])
		return 2
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", pos[0])
		return 2
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
