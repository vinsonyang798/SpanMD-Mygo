package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const version = "0.1.0-dev"

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: spanmd [OPTIONS] [file-or-dir]

Native GPU Markdown viewer and editor (pure Go + MyGo 1.0).

Options:
      --automation-sock <endpoint>  Automation IPC endpoint (SPANMD_SOCK)
  -h, --help                        Print help
      --version                     Print version
`)
}

func run(args []string, stdout, stderr io.Writer) int {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--version" || arg == "-version":
			fmt.Fprintf(stdout, "spanmd %s\n", version)
			return 0
		case arg == "-h" || arg == "--help" || arg == "-help":
			printUsage(stdout)
			return 0
		case arg == "--automation-sock":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(stderr, "error: --automation-sock requires an endpoint value")
				return 2
			}
			i++
		case strings.HasPrefix(arg, "--automation-sock="):
			if strings.TrimPrefix(arg, "--automation-sock=") == "" {
				fmt.Fprintln(stderr, "error: --automation-sock requires a non-empty endpoint value")
				return 2
			}
		case arg == "--":
			i = len(args)
		case strings.HasPrefix(arg, "-") && arg != "-":
			fmt.Fprintf(stderr, "error: unknown flag %q\n", arg)
			return 2
		}
	}

	fmt.Fprintf(stdout, "spanmd %s: CLI stub ready; GUI shell lands in PR-08\n", version)
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
