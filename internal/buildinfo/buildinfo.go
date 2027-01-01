package buildinfo

import "fmt"

// Build-time metadata populated via -ldflags "-X github.com/Bistutu/AgentScreen/internal/buildinfo.<var>=...".
var (
	Version   = "0.2.0"
	Commit    = "dev"
	BuildDate = ""
)

// Info returns a compact human-readable build identifier string.
func Info() string {
	if BuildDate != "" {
		return fmt.Sprintf("AgentScreen %s (%s, %s)", Version, Commit, BuildDate)
	}
	return fmt.Sprintf("AgentScreen %s (%s)", Version, Commit)
}
