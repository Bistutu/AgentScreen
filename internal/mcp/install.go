package mcp

import (
	"bytes"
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
	Key    string // top-level JSON object key ("mcpServers", "servers", "mcp", or "context_servers")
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
		{Name: "cline", Format: "json", Key: "mcpServers", Path: func(h string) string {
			return filepath.Join(h, ".cline", "data", "settings", "cline_mcp_settings.json")
		}},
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

// Install updates selected MCP client config files atomically while preserving existing entries and symlinks.
// When clients is empty (--all), only clients whose config file or parent config directory already exists are touched.
func Install(home, binaryPath string, clients []string, dryRun, uninstall bool) ([]InstallResult, error) {
	specs := SupportedClients()
	byName := make(map[string]ClientSpec, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
	}
	detectOnly := len(clients) == 0
	selected := clients
	if detectOnly {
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
		if detectOnly && !clientTargetDetected(home, target) {
			results = append(results, InstallResult{Client: name, Path: target, Action: "skipped", Message: "client config directory not found"})
			continue
		}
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

func clientTargetDetected(home, target string) bool {
	if _, err := os.Lstat(target); err == nil {
		return true
	}
	parent := filepath.Dir(target)
	if filepath.Clean(parent) == filepath.Clean(home) {
		return false
	}
	info, err := os.Stat(parent)
	return err == nil && info.IsDir()
}

func applyJSON(spec ClientSpec, path, binaryPath string, dryRun, uninstall bool) (InstallResult, error) {
	readPath, err := resolveWritablePath(path, uninstall)
	if err != nil {
		if os.IsNotExist(err) && uninstall {
			return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "not installed"}, nil
		}
		return InstallResult{}, err
	}
	root := map[string]any{}
	if raw, err := os.ReadFile(readPath); err == nil {
		cleaned := stripJSONC(raw)
		if strings.TrimSpace(string(cleaned)) != "" {
			if err := json.Unmarshal(cleaned, &root); err != nil {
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
		return InstallResult{Client: spec.Name, Path: path, Action: "removed"}, writeAtomic0600(readPath, append(data, '\n'))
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
	return InstallResult{Client: spec.Name, Path: path, Action: "installed"}, writeAtomic0600(readPath, append(data, '\n'))
}

func applyTOML(spec ClientSpec, path, binaryPath string, dryRun, uninstall bool) (InstallResult, error) {
	const header = "[mcp_servers.agentscreen]"
	readPath, err := resolveWritablePath(path, uninstall)
	if err != nil {
		if os.IsNotExist(err) && uninstall {
			return InstallResult{Client: spec.Name, Path: path, Action: "skipped", Message: "not installed"}, nil
		}
		return InstallResult{}, err
	}
	raw := ""
	if data, err := os.ReadFile(readPath); err == nil {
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
		return InstallResult{Client: spec.Name, Path: path, Action: "removed"}, writeAtomic0600(readPath, []byte(cleaned))
	}
	escaped := strings.ReplaceAll(binaryPath, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	block := fmt.Sprintf("\n%s\ncommand = \"%s\"\nargs = [\"mcp\", \"serve\"]\ntool_timeout_sec = 700\nstartup_timeout_sec = 30\n", header, escaped)
	updated := strings.TrimRight(cleaned, "\n") + "\n" + block
	if strings.TrimSpace(cleaned) == "" {
		updated = strings.TrimLeft(block, "\n")
	}
	if dryRun {
		return InstallResult{Client: spec.Name, Path: path, Action: "would_install"}, nil
	}
	return InstallResult{Client: spec.Name, Path: path, Action: "installed"}, writeAtomic0600(readPath, []byte(updated))
}

// resolveWritablePath preserves symlinks (e.g. dotfiles repos) by resolving to the real target path.
// Dangling symlinks return an error rather than being overwritten.
func resolveWritablePath(path string, _ bool) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path, nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return path, nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve symlink %q: %w", path, err)
	}
	targetInfo, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !targetInfo.Mode().IsRegular() {
		return "", fmt.Errorf("symlink %q does not point to a regular file", path)
	}
	return resolved, nil
}

// stripJSONC removes // comments, /* */ comments, and trailing commas outside string literals.
func stripJSONC(src []byte) []byte {
	var noComments bytes.Buffer
	noComments.Grow(len(src))
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			noComments.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) {
					noComments.WriteByte('\n')
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					if src[i] == '\n' {
						noComments.WriteByte('\n')
					}
					i++
				}
				i++ // skip '/'
				continue
			}
		}
		noComments.WriteByte(c)
	}

	// Second pass: drop trailing commas immediately preceding '}' or ']' outside strings.
	inter := noComments.Bytes()
	var out bytes.Buffer
	out.Grow(len(inter))
	inString = false
	escaped = false
	for i := 0; i < len(inter); i++ {
		c := inter[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(inter) && (inter[j] == ' ' || inter[j] == '\t' || inter[j] == '\r' || inter[j] == '\n') {
				j++
			}
			if j < len(inter) && (inter[j] == '}' || inter[j] == ']') {
				continue
			}
		}
		out.WriteByte(c)
	}
	return out.Bytes()
}

// removeTOMLSection removes header (e.g. [mcp_servers.agentscreen]) AND any child subtables
// such as [mcp_servers.agentscreen.env], ignoring commented headers and collapsing extra blank lines.
// Untouched files are returned byte-for-byte unchanged so --uninstall never rewrites them.
func removeTOMLSection(content, header string) string {
	tableName := strings.TrimSuffix(strings.TrimPrefix(header, "["), "]")
	subPrefix := tableName + "."
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	removed := false
	for _, line := range lines {
		if name, ok := parseTOMLTableHeader(line); ok {
			if name == tableName || strings.HasPrefix(name, subPrefix) {
				skipping = true
				removed = true
				continue
			}
			skipping = false
		}
		if !skipping {
			out = append(out, line)
		}
	}
	if !removed {
		return content
	}
	// Collapse consecutive blank lines introduced by section removal.
	collapsed := make([]string, 0, len(out))
	prevBlank := false
	for _, line := range out {
		blank := strings.TrimSpace(line) == ""
		if blank && prevBlank {
			continue
		}
		prevBlank = blank
		collapsed = append(collapsed, line)
	}
	res := strings.Join(collapsed, "\n")
	res = strings.TrimRight(res, "\n")
	if res == "" {
		return ""
	}
	return res + "\n"
}

func parseTOMLTableHeader(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	if strings.HasPrefix(trimmed, "[[") {
		end := strings.Index(trimmed[2:], "]]")
		if end <= 0 {
			return "", false
		}
		rest := strings.TrimSpace(trimmed[2+end+2:])
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return "", false
		}
		name := strings.TrimSpace(trimmed[2 : 2+end])
		if name == "" || strings.ContainsAny(name, ",=\"'") {
			return "", false
		}
		return name, true
	}
	end := strings.IndexByte(trimmed, ']')
	if end <= 1 {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[end+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return "", false
	}
	name := strings.TrimSpace(trimmed[1:end])
	if name == "" || strings.ContainsAny(name, ",=\"'") {
		return "", false
	}
	return name, true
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
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	renamed = true
	return nil
}
