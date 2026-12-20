package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ClientSpec describes how an AI coding client stores MCP server entries.
type ClientSpec struct {
	Name   string
	Format string // "json" or "toml"
	Key    string // top-level JSON object key ("mcpServers" or "servers")
	Path   func(home string) string
}

// SupportedClients lists the 12 supported MCP client configurations.
func SupportedClients() []ClientSpec {
	return []ClientSpec{
		{Name: "claude-code", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".claude.json") }},
		{Name: "codex", Format: "toml", Key: "mcp_servers", Path: func(h string) string {
			if codex := os.Getenv("CODEX_HOME"); codex != "" {
				return filepath.Join(codex, "config.toml")
			}
			return filepath.Join(h, ".codex", "config.toml")
		}},
		{Name: "cursor", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".cursor", "mcp.json") }},
		{Name: "antigravity", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".gemini", "config", "mcp_config.json") }},
		{Name: "gemini-cli", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".gemini", "settings.json") }},
		{Name: "opencode", Format: "json", Key: "mcp", Path: func(h string) string { return filepath.Join(h, ".config", "opencode", "opencode.json") }},
		{Name: "vscode", Format: "json", Key: "servers", Path: func(h string) string { return filepath.Join(h, ".vscode", "mcp.json") }},
		{Name: "zed", Format: "json", Key: "context_servers", Path: func(h string) string { return filepath.Join(h, ".config", "zed", "settings.json") }},
		{Name: "cline", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".cline", "data", "settings", "cline_mcp_settings.json") }},
		{Name: "goose", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".config", "goose", "mcp.json") }},
		{Name: "kiro", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".kiro", "settings", "mcp.json") }},
		{Name: "lm-studio", Format: "json", Key: "mcpServers", Path: func(h string) string { return filepath.Join(h, ".lmstudio", "mcp.json") }},
	}
}

// InstallResult describes a single planned or applied client configuration change.
type InstallResult struct {
	Client  string `json:"client"`
	Path    string `json:"path"`
	Action  string `json:"action"` // "installed", "removed", "would_install", "would_remove", "skipped"
	Message string `json:"message,omitempty"`
}

// Install updates selected MCP client config files atomically while preserving existing entries.
func Install(home, binaryPath string, clients []string, dryRun, uninstall bool) ([]InstallResult, error) {
	specs := SupportedClients()
	byName := make(map[string]ClientSpec, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
	}
	selected := clients
	if len(selected) == 0 {
		selected = make([]string, 0, len(specs))
		for _, s := range specs {
			selected = append(selected, s.Name)
		}
		sort.Strings(selected)
	}
	results := make([]InstallResult, 0, len(selected))
	for _, name := range selected {
		spec, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown MCP client %q", name)
		}
		target := spec.Path(home)
		var res InstallResult
		var err error
		if spec.Format == "toml" {
			res, err = applyTOML(spec, target, binaryPath, dryRun, uninstall)
		} else {
			res, err = applyJSON(spec, target, binaryPath, dryRun, uninstall)
		}
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", name, target, err)
		}
		results = append(results, res)
	}
	return results, nil
}

func applyJSON(spec ClientSpec, path, binaryPath string, dryRun, uninstall bool) (InstallResult, error) {
	root := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if strings.TrimSpace(string(raw)) != "" {
			if err := json.Unmarshal(raw, &root); err != nil {
				return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "existing file is not valid JSON"}, nil
			}
		}
	} else if !os.IsNotExist(err) {
		return InstallResult{}, err
	}
	if uninstall {
		if m, ok := root[spec.Key].(map[string]any); ok {
			if _, exists := m["agentscreen"]; !exists {
				return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "not installed"}, nil
			}
			delete(m, "agentscreen")
		} else {
			return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "not installed"}, nil
		}
		if dryRun {
			return InstallResult{Client: spec.Name, Path: path, Action: "would_remove"}, nil
		}
		data, err := json.MarshalIndent(root, "", "  ")
		if err != nil {
			return InstallResult{}, err
		}
		return InstallResult{Client: spec.Name, Path: path, Action: "removed"}, writeAtomic0600(path, append(data, '\n'))
	}

	section, ok := root[spec.Key].(map[string]any)
	if !ok {
		section = map[string]any{}
		root[spec.Key] = section
	}
	section["agentscreen"] = map[string]any{
		"command": binaryPath,
		"args":    []string{"mcp", "serve"},
	}
	if dryRun {
		return InstallResult{Client: spec.Name, Path: path, Action: "would_install"}, nil
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return InstallResult{}, err
	}
	return InstallResult{Client: spec.Name, Path: path, Action: "installed"}, writeAtomic0600(path, append(data, '\n'))
}

func applyTOML(spec ClientSpec, path, binaryPath string, dryRun, uninstall bool) (InstallResult, error) {
	const header = "[mcp_servers.agentscreen]"
	raw := ""
	if data, err := os.ReadFile(path); err == nil {
		raw = string(data)
	} else if !os.IsNotExist(err) {
		return InstallResult{}, err
	}
	cleaned := removeTOMLSection(raw, header)
	if uninstall {
		if cleaned == raw {
			return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "not installed"}, nil
		}
		if dryRun {
			return InstallResult{Client: spec.Name, Path: path, Action: "would_remove"}, nil
		}
		return InstallResult{Client: spec.Name, Path: path, Action: "removed"}, writeAtomic0600(path, []byte(cleaned))
	}
	escaped := strings.ReplaceAll(binaryPath, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	block := fmt.Sprintf("\n%s\ncommand = \"%s\"\nargs = [\"mcp\", \"serve\"]\n", header, escaped)
	updated := strings.TrimRight(cleaned, "\n") + "\n" + block
	if strings.TrimSpace(cleaned) == "" {
		updated = strings.TrimLeft(block, "\n")
	}
	if dryRun {
		return InstallResult{Client: spec.Name, Path: path, Action: "would_install"}, nil
	}
	return InstallResult{Client: spec.Name, Path: path, Action: "installed", Message: "tip: Codex defaults to a 60s tool timeout"}, writeAtomic0600(path, []byte(updated))
}

func removeTOMLSection(content, header string) string {
	lines := strings.Split(content, "\n")
	var out []string
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == header {
			skipping = true
			continue
		}
		if skipping && strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			skipping = false
		}
		if !skipping {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func writeAtomic0600(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agentscreen-mcp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
