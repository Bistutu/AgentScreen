package mcp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallPreservesExistingEntriesAndUninstalls(t *testing.T) {
	home := t.TempDir()
	cursorPath := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursorPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorPath, []byte(`{"mcpServers":{"other":{"command":"echo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Install(home, "/usr/local/bin/agentscreen", []string{"cursor", "codex"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Action != "installed" || res[1].Action != "installed" {
		t.Fatalf("unexpected install result: %+v", res)
	}
	raw, _ := os.ReadFile(cursorPath)
	if !strings.Contains(string(raw), `"other"`) || !strings.Contains(string(raw), `"agentscreen"`) {
		t.Fatalf("cursor config lost existing server: %s", raw)
	}
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if codexEnv := os.Getenv("CODEX_HOME"); codexEnv != "" {
		codexPath = filepath.Join(codexEnv, "config.toml")
	}
	if _, err := Install(home, "/usr/local/bin/agentscreen", []string{"cursor", "codex"}, false, true); err != nil {
		t.Fatal(err)
	}
	tomlAfter, _ := os.ReadFile(codexPath)
	if strings.Contains(string(tomlAfter), "agentscreen") {
		t.Fatalf("codex uninstall left section behind: %s", tomlAfter)
	}
	if _, err := os.Stat(cursorPath); err != nil {
		t.Fatal(err)
	}
}

func TestInstallJSONCCommentsStringsAndTrailingCommas(t *testing.T) {
	home := t.TempDir()
	zedPath := filepath.Join(home, ".config", "zed", "settings.json")
	if err := os.MkdirAll(filepath.Dir(zedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	jsonc := "// User Zed config\n{\n  /* block comment */\n  \"theme\": \"One Dark\",\n  \"url\": \"https://example.com/a//b\",\n}\n"
	if err := os.WriteFile(zedPath, []byte(jsonc), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Install(home, "/usr/local/bin/agentscreen", []string{"zed"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Action != "installed" {
		t.Fatalf("expected JSONC installed, got %+v", res[0])
	}
	raw, _ := os.ReadFile(zedPath)
	s := string(raw)
	if !strings.Contains(s, "https://example.com/a//b") || !strings.Contains(s, `"context_servers"`) || !strings.Contains(s, `"agentscreen"`) {
		t.Fatalf("unexpected updated Zed JSON: %s", s)
	}

	// Truly corrupt JSON must still be skipped safely.
	badPath := filepath.Join(home, ".cursor", "mcp.json")
	_ = os.MkdirAll(filepath.Dir(badPath), 0o700)
	_ = os.WriteFile(badPath, []byte("{broken json"), 0o600)
	resBad, err := Install(home, "/usr/local/bin/agentscreen", []string{"cursor"}, false, false)
	if err != nil || resBad[0].Action != "skipped" {
		t.Fatalf("expected corrupt JSON skipped, got res=%+v err=%v", resBad, err)
	}
}

func TestInstallTOMLSubtableRemovalAndTimeouts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := "# keep comment\n[other]\nkey = \"val\"\n\n[mcp_servers.agentscreen]\ncommand = \"old\"\n# [not-a-header]\n[mcp_servers.agentscreen.env]\nFOO = \"1\"\n\n[[profiles]]\nname = \"default\"\n\n[later]\nenabled = true\n"
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(home, "/bin/agentscreen", []string{"codex"}, false, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(codexPath)
	s := string(after)
	if strings.Contains(s, "[mcp_servers.agentscreen.env]") || strings.Contains(s, `FOO = "1"`) {
		t.Fatalf("orphaned subtable remained after reinstall:\n%s", s)
	}
	if !strings.Contains(s, "tool_timeout_sec = 700") || !strings.Contains(s, "startup_timeout_sec = 30") {
		t.Fatalf("missing codex timeouts:\n%s", s)
	}
	if !strings.Contains(s, "[other]") || !strings.Contains(s, "[[profiles]]") || !strings.Contains(s, "[later]") || !strings.Contains(s, "# keep comment") {
		t.Fatalf("lost unrelated TOML sections:\n%s", s)
	}
	if _, err := Install(home, "/bin/agentscreen", []string{"codex"}, false, true); err != nil {
		t.Fatal(err)
	}
	afterUn, _ := os.ReadFile(codexPath)
	if strings.Contains(string(afterUn), "agentscreen") {
		t.Fatalf("agentscreen remained after uninstall:\n%s", afterUn)
	}
}

func TestInstallPreservesDotfilesSymlink(t *testing.T) {
	home := t.TempDir()
	realCfg := filepath.Join(t.TempDir(), "dotfiles-claude.json")
	if err := os.WriteFile(realCfg, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(home, ".claude.json")
	if err := os.Symlink(realCfg, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows runner: %v", err)
		}
		t.Fatal(err)
	}
	res, err := Install(home, "/bin/agentscreen", []string{"claude-code"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Action != "installed" {
		t.Fatalf("expected installed, got %+v", res[0])
	}
	info, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was clobbered into a regular file")
	}
	targetData, _ := os.ReadFile(realCfg)
	if !strings.Contains(string(targetData), "agentscreen") {
		t.Fatalf("dotfiles target file was not updated: %s", targetData)
	}
}

func TestInstallAllSkipsMissingClientsInEmptyHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	res, err := Install(home, "/bin/agentscreen", nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Action != "skipped" {
			t.Fatalf("expected all skipped in empty HOME, got %+v", r)
		}
		if _, err := os.Lstat(r.Path); err == nil {
			t.Fatalf("created phantom config file %s", r.Path)
		}
	}

	// Explicit --client still creates cleanly.
	exp, err := Install(home, "/bin/agentscreen", []string{"cursor"}, false, false)
	if err != nil || exp[0].Action != "installed" {
		t.Fatalf("explicit --client failed: %+v err=%v", exp, err)
	}
}

func TestUninstallTOMLUntouchedFileNotRewritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	// Deliberately includes extra blank lines and no trailing newline.
	orig := "[other]\nkey = \"val\"\n\n\n[another]\nenabled = true"
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Install(home, "/bin/agentscreen", []string{"codex"}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Action != "skipped" {
		t.Fatalf("expected untouched config.toml skipped on --uninstall, got %+v", res[0])
	}
	after, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != orig {
		t.Fatalf("untouched config.toml was rewritten:\ngot:  %q\nwant: %q", string(after), orig)
	}
}
