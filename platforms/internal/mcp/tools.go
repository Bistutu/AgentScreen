package mcp

import _ "embed"

//go:embed SKILL.md
var embeddedSkill string

// ToolDef defines a flat, client-safe MCP tool schema (no $defs/$ref/anyOf/oneOf/allOf/null).
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Meta        map[string]any `json:"_meta,omitempty"`
}

func schema(properties map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

// DefaultTools returns the tight 8-tool AgentScreen MCP surface.
func DefaultTools() []ToolDef {
	return []ToolDef{
		{
			Name:        "agentscreen_doctor",
			Description: "Inspect platform virtual-display capabilities, backend readiness, Wayland detection, and limitations.",
			InputSchema: schema(map[string]any{}),
		},
		{
			Name:        "agentscreen_create_session",
			Description: "Create a leased virtual display session for isolated QA (macOS daemon; Linux uses ephemeral `agentscreen run`).",
			InputSchema: schema(map[string]any{
				"name":   prop("string", "Optional human-readable display label."),
				"width":  prop("integer", "Display width in pixels (640-3840)."),
				"height": prop("integer", "Display height in pixels (640-3840)."),
				"ttlSec": prop("integer", "Lease lifetime in seconds (1-86400, default 1800)."),
			}),
			Meta: map[string]any{"anthropic/alwaysLoad": true},
		},
		{
			Name:        "agentscreen_list_sessions",
			Description: "List active virtual displays or non-primary virtual outputs visible to AgentScreen.",
			InputSchema: schema(map[string]any{}),
		},
		{
			Name:        "agentscreen_renew_session",
			Description: "Extend the TTL lease of an active virtual display session.",
			InputSchema: schema(map[string]any{
				"sessionId": prop("string", "Target session identifier."),
				"ttlSec":    prop("integer", "New TTL in seconds (1-86400)."),
			}, "sessionId", "ttlSec"),
		},
		{
			Name:        "agentscreen_move_windows",
			Description: "Move application windows to a virtual display session without stealing host focus.",
			InputSchema: schema(map[string]any{
				"sessionId": prop("string", "Target session or display device identifier."),
				"pid":       prop("integer", "Target process ID."),
				"title":     prop("string", "Optional exact window title."),
			}, "sessionId", "pid"),
		},
		{
			Name:        "agentscreen_capture",
			Description: "Disk-first screenshot capture returning path, SHA-256, dimensions, backend, and nonUniformPixels check (no inline base64 bloat).",
			InputSchema: schema(map[string]any{
				"sessionId": prop("string", "Optional session ID (or omit inside a Linux lease)."),
				"output":    prop("string", "Destination PNG file path."),
			}, "output"),
		},
		{
			Name:        "agentscreen_request_input_lease",
			Description: "Request a time-boxed human-approved lease (10-600s) before real host mouse/keyboard input. Never silently escalates.",
			InputSchema: schema(map[string]any{
				"seconds": prop("integer", "Requested lease duration (10-600 seconds)."),
				"reason":  prop("string", "Concise explanation shown to the human reviewer."),
			}, "seconds", "reason"),
		},
		{
			Name:        "agentscreen_close_session",
			Description: "Close a virtual display session and release underlying display resources.",
			InputSchema: schema(map[string]any{
				"sessionId": prop("string", "Target session identifier."),
				"force":     prop("boolean", "Force close even if windows remain on the display."),
			}, "sessionId"),
		},
		// Keep helper referenced so future tools reuse enumProp cleanly.
	}
}

// Resources returns static MCP resource descriptors including the embedded SKILL.md.
func Resources() []map[string]any {
	return []map[string]any{
		{
			"uri":         "agentscreen://sessions",
			"name":        "Active AgentScreen Sessions",
			"description": "JSON snapshot of visible virtual display sessions.",
			"mimeType":    "application/json",
		},
		{
			"uri":         "skill://agentscreen/SKILL.md",
			"name":        "AgentScreen Skill",
			"description": "AgentSkills-compatible workflow and safety guide for AgentScreen.",
			"mimeType":    "text/markdown",
		},
	}
}

// Prompts returns ready-to-use QA prompts for agent clients.
func Prompts() []map[string]any {
	return []map[string]any{
		{
			"name":        "agentscreen_qa_extension",
			"description": "Run focus-safe browser extension QA on an isolated AgentScreen display.",
			"arguments": []map[string]any{
				{"name": "extension_dir", "description": "Path to unpacked MV3 extension.", "required": true},
			},
		},
		{
			"name":        "agentscreen_qa_native_app",
			"description": "Verify a native desktop or Electron app on a separate display and emit evidence.",
			"arguments": []map[string]any{
				{"name": "app_command", "description": "Command or app bundle to inspect.", "required": true},
			},
		},
	}
}
