package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

func openNativeFileDialog(ctx context.Context, win *mygo.Window, defaultDir string, active *atomic.Bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := probeNativeFileDialog(probeCtx); err != nil {
		return "", err
	}
	if !active.CompareAndSwap(false, true) {
		return "", fmt.Errorf("file open dialog is already open")
	}
	type openRes struct {
		paths []string
		err   error
	}
	ch := make(chan openRes, 1)
	go func() {
		defer active.Store(false)
		paths, dlgErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "Open Markdown File",
			DefaultPath: defaultDir,
			Filters: []mygo.FileFilter{
				{Name: "Markdown Files", Extensions: []string{"md", "markdown", "mdown", "mkd", "txt"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		ch <- openRes{paths: paths, err: dlgErr}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			return "", res.err
		}
		if len(res.paths) == 0 {
			return "", nil
		}
		return res.paths[0], nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
