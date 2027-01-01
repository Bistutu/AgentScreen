//go:build !darwin

package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/cli"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/service"
	"github.com/egoist/mygo"
)

func platformDesktopHooks(_ displaycore.BackendKind, headless bool) app.PlatformHooks {
	if headless {
		return app.PlatformHooks{}
	}
	return app.PlatformHooks{
		SaveDialog: func(defaultFilename string) (string, bool, error) {
			path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
				Title:       "Save Screenshot",
				DefaultPath: defaultFilename,
				Filters: []mygo.FileFilter{
					{Name: "PNG Image", Extensions: []string{"png"}},
				},
				CreateDirectories: true,
			})
			if err != nil {
				return "", false, err
			}
			if strings.TrimSpace(path) == "" {
				return "", true, nil
			}
			return path, false, nil
		},
		CopyPNGToClipboard: func(png []byte) error {
			return mygo.Clipboard.WriteImage(png)
		},
		RevealInFinder: func(path string) error {
			mygo.Shell.ShowItemInFolder(path)
			return nil
		},
	}
}

func runCLIMode(args []string) int {
	rem, _, backendOverride, gErr := cli.ExtractGlobalFlags(args)
	if gErr != nil {
		return cli.Run(args, nil)
	}
	if len(rem) > 0 && (rem[0] == "serve" || rem[0] == "mcp") {
		fmt.Fprintf(os.Stderr, "agentscreen: use the platform CLI binary for %q on this OS\n", rem[0])
		return 1
	}
	resolved := service.ResolveBackendKind(backendOverride)
	svc := service.NewDisplayServiceForBackend(resolved, displaycore.SystemClock{}, displaycore.MaximumDisplays, nil)
	defer svc.Shutdown()
	return cli.Run(args, func(req displaycore.DisplayRequest, _ bool, _ displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		return svc.Respond(context.Background(), req), nil
	})
}
