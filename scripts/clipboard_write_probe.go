//go:build ignore

package main

import (
	"fmt"
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: clipboard_write_probe <png-path> [fallback-text]")
		os.Exit(2)
	}
	pngPath := os.Args[1]
	textPayload := "text-should-lose-to-png"
	if len(os.Args) >= 3 {
		textPayload = os.Args[2]
	}

	pngBytes, err := os.ReadFile(pngPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read png %q: %v\n", pngPath, err)
		os.Exit(1)
	}

	mygo.App.SetName("spanmd-clip-writer")

	writeClip := func() {
		data := transfer.New(transfer.NewItem(
			transfer.Bytes(transfer.PNG, pngBytes),
			transfer.Bytes(transfer.Text, []byte(textPayload)),
		))
		if err := mygo.Clipboard.Write(data, mygo.ClipboardOptions{Concealed: true}); err != nil {
			fmt.Fprintf(os.Stdout, "CLIPBOARD_WRITE_ERR:%v\n", err)
		} else {
			fmt.Fprintln(os.Stdout, "CLIPBOARD_WRITTEN")
		}
		_ = os.Stdout.Sync()
	}

	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "Clipboard",
				Submenu: []*mygo.MenuItem{
					{
						Label:       "Write PNG",
						Accelerator: "CmdOrCtrl+Shift+C",
						Click:       func(_ *mygo.MenuItem, _ *mygo.Window) { writeClip() },
					},
				},
			},
		}))
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:  "spanmd-clip-writer",
			Width:  260,
			Height: 120,
			Content: ui.View(func() {
				ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyC, writeClip)
				root := ui.Column().
					Focusable().
					Style(
						style.Width(style.Fill),
						style.Height(style.Fill),
						style.Background(style.RGB(18, 22, 28)),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Padding(12),
					).
					Children(func() {
						ui.Button("Write PNG").
							Style(style.Padding(6, 12)).
							OnClick(writeClip)
					})
				root.Focus()
			}),
		})
		w.OnClosed(func() {
			mygo.App.Quit()
		})
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "App.Run: %v\n", err)
		os.Exit(1)
	}
}
