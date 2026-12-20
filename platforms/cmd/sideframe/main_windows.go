package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"sideframe.dev/platforms/internal/winmonitor"
)

var version = "0.1.0-dev"

func main() {
	winmonitor.EnableDesktopPixels()
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(`Sideframe for Windows (experimental x64 driver-dependent preview)

sideframe list [--json]
sideframe screenshot --display <device> --output <file.png>
sideframe move --display <device> --pid <pid> [--window <index>]
sideframe --version

Connect a non-primary Virtual Display Driver output before capture or move.`)
		return 0
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Printf("sideframe %s\n", version)
		return 0
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.Bool("json", false, "Emit JSON metadata")
	switch args[0] {
	case "list":
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 2
		}
		list, err := winmonitor.List()
		if err != nil {
			return fail(err)
		}
		return success(map[string]any{"ok": true, "sessions": list})
	case "move":
		device := flags.String("display", "", "Device returned by list")
		pid := flags.Uint("pid", 0, "GUI application PID")
		index := flags.Int("window", -1, "Zero-based window index")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *pid == 0 || uint64(*pid) > 0xffffffff || *index < -1 || *device == "" {
			return fail(fmt.Errorf("supply --display and --pid, with an optional --window index"))
		}
		monitor, err := winmonitor.Virtual(*device)
		if err != nil {
			return fail(err)
		}
		if err := winmonitor.Move(monitor, uint32(*pid), *index); err != nil {
			return fail(err)
		}
		return success(map[string]any{"ok": true, "session": monitor})
	case "screenshot":
		device := flags.String("display", "", "Device returned by list")
		output := flags.String("output", "", "Screenshot PNG")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *device == "" || *output == "" {
			return fail(fmt.Errorf("supply --display and --output"))
		}
		monitor, err := winmonitor.Virtual(*device)
		if err != nil {
			return fail(err)
		}
		path, err := filepath.Abs(*output)
		if err != nil {
			return fail(err)
		}
		if err := winmonitor.Screenshot(monitor, path); err != nil {
			return fail(err)
		}
		return success(map[string]any{"ok": true, "session": monitor, "path": path})
	default:
		return fail(fmt.Errorf("unknown command %q. See sideframe --help", args[0]))
	}
}

func success(reply map[string]any) int {
	if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
		return fail(err)
	}
	return 0
}

func fail(err error) int {
	json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": false, "error": err.Error()})
	return 1
}
