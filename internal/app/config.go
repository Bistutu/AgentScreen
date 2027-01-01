package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const studioConfigFilename = "studio.json"

type studioPreferences struct {
	Appearance     Appearance      `json:"appearance"`
	Language       Language        `json:"language"`
	StreamSettings *StreamSettings `json:"streamSettings,omitempty"`
}

func defaultStreamSettings() StreamSettings {
	return StreamSettings{
		FPS:         30,
		NativeSize:  false,
		ShowsCursor: true,
		Paused:      false,
	}
}

func defaultPreferences() studioPreferences {
	return studioPreferences{
		Appearance: AppearanceSystem,
		Language:   LanguageSystem,
	}
}

// NormalizeAppearance clamps an appearance string to system, light, or dark.
func NormalizeAppearance(raw Appearance) Appearance {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case string(AppearanceLight):
		return AppearanceLight
	case string(AppearanceDark):
		return AppearanceDark
	default:
		return AppearanceSystem
	}
}

// NormalizeLanguage clamps a language string to system, en, or zh-Hans.
func NormalizeLanguage(raw Language) Language {
	trimmed := strings.TrimSpace(string(raw))
	switch strings.ToLower(trimmed) {
	case "en", "en-us", "en-gb":
		return LanguageEN
	case "zh", "zh-hans", "zh-cn", "zh-sg":
		return LanguageZhHans
	default:
		return LanguageSystem
	}
}

// NormalizeLayoutMode clamps a layout mode string to stage or wall.
func NormalizeLayoutMode(raw LayoutMode) LayoutMode {
	if strings.EqualFold(strings.TrimSpace(string(raw)), string(LayoutWall)) {
		return LayoutWall
	}
	return LayoutMode(LayoutStage)
}

// NormalizeStreamSettings clamps FPS to 15, 30, or 60.
func NormalizeStreamSettings(in StreamSettings) StreamSettings {
	out := in
	switch {
	case in.FPS <= 15:
		out.FPS = 15
	case in.FPS <= 30:
		out.FPS = 30
	default:
		out.FPS = 60
	}
	return out
}

func resolveConfigDir(explicit string) string {
	if d := strings.TrimSpace(explicit); d != "" {
		return d
	}
	if env := strings.TrimSpace(os.Getenv("AGENTSCREEN_CONFIG_DIR")); env != "" {
		return env
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return filepath.Join(os.TempDir(), "AgentScreen")
	}
	return filepath.Join(base, "AgentScreen")
}

func loadStudioPreferences(configDir string) studioPreferences {
	prefs := defaultPreferences()
	path := filepath.Join(configDir, studioConfigFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		return prefs
	}
	var parsed studioPreferences
	if err := json.Unmarshal(data, &parsed); err != nil {
		return prefs
	}
	prefs.Appearance = NormalizeAppearance(parsed.Appearance)
	prefs.Language = NormalizeLanguage(parsed.Language)
	if parsed.StreamSettings != nil {
		s := NormalizeStreamSettings(*parsed.StreamSettings)
		prefs.StreamSettings = &s
	}
	return prefs
}

// saveStudioPreferences writes studio.json atomically via temp file + fsync + rename.
// os.CreateTemp creates temp files with 0600 permissions directly.
func saveStudioPreferences(configDir string, prefs studioPreferences) error {
	if configDir == "" {
		return nil
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	prefs.Appearance = NormalizeAppearance(prefs.Appearance)
	prefs.Language = NormalizeLanguage(prefs.Language)
	if prefs.StreamSettings != nil {
		s := NormalizeStreamSettings(*prefs.StreamSettings)
		prefs.StreamSettings = &s
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal studio preferences: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(configDir, "studio-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp preferences file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp preferences file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp preferences file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp preferences file: %w", err)
	}
	target := filepath.Join(configDir, studioConfigFilename)
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("rename preferences file: %w", err)
	}
	cleanup = false
	return nil
}
