package buildinfo

import (
	"strings"
	"testing"
)

func TestInfo(t *testing.T) {
	origV, origC, origD := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = origV, origC, origD
	})

	if Version == "" {
		t.Fatal("default Version must not be empty")
	}
	Version, Commit, BuildDate = "0.2.0", "abc1234", ""
	if got := Info(); got != "AgentScreen 0.2.0 (abc1234)" {
		t.Fatalf("Info() = %q, want %q", got, "AgentScreen 0.2.0 (abc1234)")
	}
	BuildDate = "2027-01-01T00:00:00Z"
	got := Info()
	if !strings.Contains(got, "2027-01-01T00:00:00Z") || !strings.Contains(got, "abc1234") {
		t.Fatalf("Info() with BuildDate = %q", got)
	}
}
