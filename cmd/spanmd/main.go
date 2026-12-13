package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/plugins/automation"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
	uiapp "spanmd/internal/ui"
)

const version = "0.1.0-dev"

type cliOptions struct {
	showVersion    bool
	showHelp       bool
	automationSock string
	targetPath     string
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: spanmd [OPTIONS] [file-or-dir]

Native GPU Markdown viewer and editor (pure Go + MyGo 1.0).

Options:
      --automation-sock <endpoint>  Automation IPC endpoint (SPANMD_SOCK)
  -h, --help                        Print help
      --version                     Print version
`)
}

func parseCLI(args []string, getenv func(string) string) (cliOptions, error) {
	var opts cliOptions
	parseFlags := true

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if parseFlags {
			switch {
			case arg == "--":
				parseFlags = false
				continue
			case arg == "--version" || arg == "-version":
				opts.showVersion = true
				return opts, nil
			case arg == "-h" || arg == "--help" || arg == "-help":
				opts.showHelp = true
				return opts, nil
			case arg == "--automation-sock":
				if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
					return cliOptions{}, fmt.Errorf("--automation-sock requires an endpoint value")
				}
				opts.automationSock = strings.TrimSpace(args[i+1])
				i++
				continue
			case strings.HasPrefix(arg, "--automation-sock="):
				val := strings.TrimSpace(strings.TrimPrefix(arg, "--automation-sock="))
				if val == "" {
					return cliOptions{}, fmt.Errorf("--automation-sock requires a non-empty endpoint value")
				}
				opts.automationSock = val
				continue
			case strings.HasPrefix(arg, "-") && arg != "-":
				return cliOptions{}, fmt.Errorf("unknown flag %q", arg)
			}
		}
		if opts.targetPath == "" {
			opts.targetPath = arg
		}
	}

	if opts.automationSock == "" && getenv != nil {
		opts.automationSock = strings.TrimSpace(getenv(automation.EnvAutomationSock))
	}
	return opts, nil
}

func runCLI(args []string, getenv func(string) string, stdout, stderr io.Writer, launcher func(cliOptions) error) int {
	opts, err := parseCLI(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	if opts.showVersion {
		fmt.Fprintf(stdout, "spanmd %s\n", version)
		return 0
	}
	if opts.showHelp {
		printUsage(stdout)
		return 0
	}
	if launcher != nil {
		if err := launcher(opts); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	return 0
}

func loadPathAsyncUI(winPtr *atomic.Pointer[mygo.Window], model *uiapp.WorkspaceModel, path string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		loaded, loadErr := model.LoadFromPath(ctx, path)
		if w := winPtr.Load(); w != nil {
			w.Update(func() {
				if loadErr != nil {
					model.RecordError(loadErr.Error())
					return
				}
				model.ApplyLoadedDocument(loaded)
			})
		}
	}()
}

func loadAndActivateIPC(ctx context.Context, model *uiapp.WorkspaceModel, path string) (string, error) {
	loaded, loadErr := model.LoadFromPath(ctx, path)
	if loadErr != nil {
		mygo.RunOnMain(func() {
			model.RecordError(loadErr.Error())
		})
		return "", loadErr
	}
	var activePath string
	mygo.RunOnMain(func() {
		model.ApplyLoadedDocument(loaded)
		activePath = model.DocPathSig.Peek()
	})
	return activePath, nil
}

func ipcOpenDialog(ctx context.Context, model *uiapp.WorkspaceModel, action string) (any, error) {
	var (
		dialogFn   uiapp.OpenFileDialogFunc
		defaultDir string
		activePath string
	)
	mygo.RunOnMain(func() {
		dialogFn = model.OpenFileDialogFunc()
		defaultDir = model.DefaultOpenDir()
		activePath = model.DocPathSig.Peek()
	})
	if dialogFn == nil {
		err := fmt.Errorf("file open dialog unavailable")
		mygo.RunOnMain(func() {
			model.OpenPathFallback(defaultDir, err.Error())
		})
		return nil, err
	}
	chosen, dlgErr := dialogFn(ctx, defaultDir)
	if dlgErr != nil {
		mygo.RunOnMain(func() {
			model.OpenPathFallback(defaultDir, dlgErr.Error())
		})
		return nil, dlgErr
	}
	if strings.TrimSpace(chosen) == "" {
		return map[string]any{
			"dispatched":  action,
			"opened":      false,
			"cancelled":   true,
			"active_file": activePath,
		}, nil
	}
	activePath, loadErr := loadAndActivateIPC(ctx, model, chosen)
	if loadErr != nil {
		return nil, loadErr
	}
	return map[string]any{
		"dispatched":  action,
		"opened":      true,
		"cancelled":   false,
		"active_file": activePath,
	}, nil
}

func installCrashLog() (*spanfs.CrashLogHandle, error) {
	h, err := spanfs.OpenCrashLog("spanmd", time.Now())
	if err != nil {
		return nil, err
	}
	if err := debug.SetCrashOutput(h.File(), debug.CrashOptions{}); err != nil {
		_ = h.Close()
		return nil, err
	}
	return h, nil
}

func resolveSpacesStorePath(automationSock string, getenv func(string) string) string {
	if getenv != nil {
		raw := strings.TrimSpace(getenv("SPANMD_SPACES_FILE"))
		if raw != "" {
			if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
				return ""
			}
			return raw
		}
	}
	if strings.TrimSpace(automationSock) != "" {
		return ""
	}
	return filepath.Join(spanfs.ConfigDir("spanmd"), "spaces.json")
}

func resolveBookmarksStorePath(automationSock string, getenv func(string) string) string {
	if getenv != nil {
		raw := strings.TrimSpace(getenv("SPANMD_BOOKMARKS_FILE"))
		if raw != "" {
			if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
				return ""
			}
			return raw
		}
	}
	if strings.TrimSpace(automationSock) != "" {
		return ""
	}
	return filepath.Join(spanfs.ConfigDir("spanmd"), "bookmarks.json")
}

func launchGUI(opts cliOptions) error {
	if crashLog, crashErr := installCrashLog(); crashErr == nil && crashLog != nil {
		defer func() { _ = crashLog.Close() }()
	}

	mygoSock, err := automation.BootstrapMyGoEnv(os.Args)
	if err != nil {
		return fmt.Errorf("bootstrap automation env: %w", err)
	}

	mygo.App.SetName("spanmd")
	mygo.App.SetVersion(version)

	workspaceFS := spanfs.NewDefaultFs()
	engine, err := render.NewEngineService()
	if err != nil {
		return fmt.Errorf("init render engine: %w", err)
	}
	defer func() { _ = engine.Close() }()

	reg := automation.NewRegistry()
	model := uiapp.NewWorkspaceModel(workspaceFS, engine, reg)
	model.SetMainThreadRunner(mygo.RunOnMain)
	model.SetClipboardProvider(uiapp.NewMyGoClipboardProvider())
	defer model.StopWatching()
	if storePath := resolveSpacesStorePath(opts.automationSock, os.Getenv); storePath != "" {
		model.SetSpaceStorePath(storePath)
		_ = model.LoadSpacesConfig(context.Background())
	}
	if bmPath := resolveBookmarksStorePath(opts.automationSock, os.Getenv); bmPath != "" {
		model.SetBookmarkStorePath(bmPath)
		_ = model.LoadBookmarks(context.Background())
	}

	var mygoClient *automation.MyGoClient
	if mygoSock != "" {
		mygoClient = automation.NewMyGoClient(mygoSock)
		defer func() { _ = mygoClient.Close() }()
	}

	var winPtr atomic.Pointer[mygo.Window]
	var openDialogActive atomic.Bool
	model.SetOpenFileDialogFunc(func(ctx context.Context, defaultDir string) (string, error) {
		return openNativeFileDialog(ctx, winPtr.Load(), defaultDir, &openDialogActive)
	})

	saveAndCompleteImageAsync := func(pngBytes []byte) {
		target, prepErr := model.PreparePasteImage()
		if prepErr != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			absPath, relLink, saveErr := workspaceFS.SavePastedImage(ctx, target.DocPath, pngBytes)
			if w := winPtr.Load(); w != nil {
				w.Update(func() {
					_, _ = model.CompletePasteImage(target, absPath, relLink, saveErr)
				})
			}
		}()
	}

	finishIPCPasteImage := func(ctx context.Context, action string, target uiapp.PasteImageTarget, pngBytes []byte) (any, error) {
		absPath, relLink, saveErr := workspaceFS.SavePastedImage(ctx, target.DocPath, pngBytes)
		var (
			res     uiapp.PasteResult
			compErr error
			dirty   bool
		)
		mygo.RunOnMain(func() {
			res, compErr = model.CompletePasteImage(target, absPath, relLink, saveErr)
			dirty = reg.Snapshot().Dirty
		})
		if compErr != nil {
			return nil, compErr
		}
		return uiapp.PasteDispatchPayload(action, res, dirty), nil
	}

	dispatchFromUI := func(action string) {
		trimmed := strings.TrimSpace(action)
		if trimmed == uiapp.ActionFileOpenDialog {
			defaultDir := model.DefaultOpenDir()
			dialogFn := model.OpenFileDialogFunc()
			if dialogFn == nil {
				model.OpenPathFallback(defaultDir, "file open dialog unavailable")
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				chosen, dlgErr := dialogFn(ctx, defaultDir)
				if dlgErr != nil {
					if w := winPtr.Load(); w != nil {
						w.Update(func() {
							model.OpenPathFallback(defaultDir, dlgErr.Error())
						})
					}
					return
				}
				if strings.TrimSpace(chosen) != "" {
					loadPathAsyncUI(&winPtr, model, chosen)
				}
			}()
			return
		}
		if trimmed == uiapp.ActionFileOpenPathSubmit {
			path, resolveErr := model.ResolveOpenPathInput()
			if resolveErr != nil {
				model.RecordError(resolveErr.Error())
				return
			}
			loadPathAsyncUI(&winPtr, model, path)
			return
		}
		if strings.HasPrefix(trimmed, uiapp.ActionFileOpenPrefix) {
			loadPathAsyncUI(&winPtr, model, strings.TrimSpace(strings.TrimPrefix(trimmed, uiapp.ActionFileOpenPrefix)))
			return
		}
		if trimmed == uiapp.ActionReloadDocument {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				loaded, _, loadErr := model.PrepareReload(ctx)
				if w := winPtr.Load(); w != nil {
					w.Update(func() {
						if loadErr != nil {
							model.RecordError(loadErr.Error())
							return
						}
						_ = model.ApplyReloadChecked(loaded)
					})
				}
			}()
			return
		}
		if trimmed == uiapp.ActionEditorSave {
			tx, ok := model.PrepareSave()
			if !ok {
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				writeErr := workspaceFS.WriteDocument(ctx, tx.Path, tx.Content, tx.Ending)
				if w := winPtr.Load(); w != nil {
					w.Update(func() {
						tx.Complete(writeErr)
					})
				} else {
					tx.Complete(writeErr)
				}
			}()
			return
		}
		if trimmed == uiapp.ActionEditorPaste {
			if !model.Mode().IsEditable() {
				model.RecordError("cannot paste in Read mode; switch to Source, Split, or LivePreview")
				return
			}
			payload, clipErr := uiapp.ReadClipboardPayload(model.ClipboardProvider())
			if clipErr != nil {
				model.RecordError(clipErr.Error())
				return
			}
			switch payload.Kind {
			case uiapp.ClipboardText:
				model.PasteText(payload.Text)
			case uiapp.ClipboardImagePNG:
				saveAndCompleteImageAsync(payload.PNG)
			}
			return
		}
		if strings.HasPrefix(trimmed, uiapp.ActionEditorPasteImageB64Prefix) {
			if !model.Mode().IsEditable() {
				model.RecordError("cannot paste image in Read mode; switch to Source, Split, or LivePreview")
				return
			}
			pngBytes, decErr := uiapp.DecodeBase64PNG(strings.TrimPrefix(trimmed, uiapp.ActionEditorPasteImageB64Prefix))
			if decErr != nil {
				model.RecordError(decErr.Error())
				return
			}
			saveAndCompleteImageAsync(pngBytes)
			return
		}
		_, _ = model.Dispatch(context.Background(), action)
	}

	dispatchFromIPC := func(ctx context.Context, action string) (any, error) {
		trimmed := strings.TrimSpace(action)
		if trimmed == uiapp.ActionFileOpenDialog {
			return ipcOpenDialog(ctx, model, trimmed)
		}
		if trimmed == uiapp.ActionFileOpenPathSubmit {
			var (
				path       string
				resolveErr error
			)
			mygo.RunOnMain(func() {
				path, resolveErr = model.ResolveOpenPathInput()
				if resolveErr != nil {
					model.RecordError(resolveErr.Error())
				}
			})
			if resolveErr != nil {
				return nil, resolveErr
			}
			activePath, loadErr := loadAndActivateIPC(ctx, model, path)
			if loadErr != nil {
				return nil, loadErr
			}
			return map[string]any{"dispatched": trimmed, "active_file": activePath}, nil
		}
		if strings.HasPrefix(trimmed, uiapp.ActionFileOpenPrefix) {
			activePath, loadErr := loadAndActivateIPC(ctx, model, strings.TrimSpace(strings.TrimPrefix(trimmed, uiapp.ActionFileOpenPrefix)))
			if loadErr != nil {
				return nil, loadErr
			}
			return map[string]any{"dispatched": trimmed, "active_file": activePath}, nil
		}
		if trimmed == uiapp.ActionReloadDocument {
			loaded, _, loadErr := model.PrepareReload(ctx)
			if loadErr != nil {
				mygo.RunOnMain(func() {
					model.RecordError(loadErr.Error())
				})
				return nil, loadErr
			}
			var applyErr error
			mygo.RunOnMain(func() {
				applyErr = model.ApplyReloadChecked(loaded)
			})
			if applyErr != nil {
				return nil, applyErr
			}
			return map[string]any{"dispatched": trimmed, "reloaded": true}, nil
		}
		if trimmed == uiapp.ActionEditorSave {
			var (
				tx *uiapp.SaveTx
				ok bool
			)
			mygo.RunOnMain(func() {
				tx, ok = model.PrepareSave()
			})
			if !ok {
				return map[string]any{"dispatched": trimmed, "saved": false}, nil
			}
			writeErr := workspaceFS.WriteDocument(ctx, tx.Path, tx.Content, tx.Ending)
			var dirty bool
			mygo.RunOnMain(func() {
				tx.Complete(writeErr)
				dirty = reg.Snapshot().Dirty
			})
			if writeErr != nil {
				return nil, writeErr
			}
			return map[string]any{"dispatched": trimmed, "saved": true, "path": tx.Path, "dirty": dirty}, nil
		}
		if trimmed == uiapp.ActionEditorPaste {
			var (
				editable bool
				payload  uiapp.ClipboardPayload
				clipErr  error
				target   uiapp.PasteImageTarget
				prepErr  error
				textRes  uiapp.PasteResult
				dirty    bool
			)
			mygo.RunOnMain(func() {
				editable = model.Mode().IsEditable()
				if !editable {
					model.RecordError("cannot paste in Read mode; switch to Source, Split, or LivePreview")
					return
				}
				payload, clipErr = uiapp.ReadClipboardPayload(model.ClipboardProvider())
				if clipErr != nil {
					model.RecordError(clipErr.Error())
					return
				}
				switch payload.Kind {
				case uiapp.ClipboardText:
					textRes = model.PasteText(payload.Text)
					dirty = reg.Snapshot().Dirty
				case uiapp.ClipboardImagePNG:
					target, prepErr = model.PreparePasteImage()
				default:
					dirty = reg.Snapshot().Dirty
				}
			})
			if !editable {
				return nil, fmt.Errorf("cannot paste in Read mode; switch to Source, Split, or LivePreview")
			}
			if clipErr != nil {
				return nil, clipErr
			}
			if payload.Kind != uiapp.ClipboardImagePNG {
				return uiapp.PasteDispatchPayload(trimmed, textRes, dirty), nil
			}
			if prepErr != nil {
				return nil, prepErr
			}
			return finishIPCPasteImage(ctx, trimmed, target, payload.PNG)
		}
		if strings.HasPrefix(trimmed, uiapp.ActionEditorPasteImageB64Prefix) {
			pngBytes, decErr := uiapp.DecodeBase64PNG(strings.TrimPrefix(trimmed, uiapp.ActionEditorPasteImageB64Prefix))
			if decErr != nil {
				mygo.RunOnMain(func() {
					model.RecordError(decErr.Error())
				})
				return nil, decErr
			}
			var (
				editable bool
				target   uiapp.PasteImageTarget
				prepErr  error
			)
			mygo.RunOnMain(func() {
				editable = model.Mode().IsEditable()
				if !editable {
					model.RecordError("cannot paste image in Read mode; switch to Source, Split, or LivePreview")
					return
				}
				target, prepErr = model.PreparePasteImage()
			})
			if !editable {
				return nil, fmt.Errorf("cannot paste image in Read mode; switch to Source, Split, or LivePreview")
			}
			if prepErr != nil {
				return nil, prepErr
			}
			return finishIPCPasteImage(ctx, trimmed, target, pngBytes)
		}

		var res any
		var dispatchErr error
		mygo.RunOnMain(func() {
			res, dispatchErr = model.Dispatch(ctx, action)
		})
		return res, dispatchErr
	}

	reg.SetActionDispatcher(dispatchFromIPC)

	if opts.automationSock != "" {
		var backend automation.MyGoBackend
		if mygoClient != nil {
			backend = mygoClient
		}
		bridge, berr := automation.StartBridge(automation.BridgeConfig{
			Endpoint: opts.automationSock,
			Registry: reg,
			MyGo:     backend,
		})
		if berr != nil {
			return fmt.Errorf("start automation bridge: %w", berr)
		}
		defer func() { _ = bridge.Close() }()
	}

	shell := uiapp.NewShell(model, dispatchFromUI)
	model.SetTitleCallback(func(title string) {
		if w := winPtr.Load(); w != nil {
			w.SetTitle(title)
		}
	})
	model.SetRepaintCallback(func() {
		if w := winPtr.Load(); w != nil {
			w.Update(func() {})
		}
	})
	model.SetQuitCallback(func() {
		mygo.App.Quit()
	})

	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(uiapp.BuildAppMenu(dispatchFromUI))
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:           model.WindowTitle(),
			Width:           1180,
			Height:          780,
			MinWidth:        640,
			MinHeight:       420,
			AutoHideMenuBar: true,
			BackgroundColor: "#0d1117",
			Content:         ui.View(shell.Build),
		})
		winPtr.Store(w)
		w.OnClosed(func() {
			winPtr.Store(nil)
			model.StopWatching()
			mygo.App.Quit()
		})

		if opts.targetPath != "" {
			go func(target string) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				loaded, loadErr := model.LoadFromPath(ctx, target)
				if w := winPtr.Load(); w != nil {
					w.Update(func() {
						if loadErr != nil {
							model.RecordError(loadErr.Error())
							return
						}
						model.ApplyLoadedDocument(loaded)
					})
				}
			}(opts.targetPath)
		}
	})

	return mygo.App.Run()
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, launchGUI))
}
