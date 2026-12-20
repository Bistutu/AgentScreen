# Contributing to AgentScreen

Thank you for helping improve AgentScreen!

## Development Prerequisites

- **Go 1.24+** (control plane, MCP server, Linux & Windows backends)
- **Xvfb** on Linux (`sudo apt-get install xvfb x11-utils x11-xserver-utils` — **no ImageMagick required**)
- **Xcode / Swift 6** on macOS 14+ (optional for macOS host changes)
- **Node.js 22+** (for JS QA script checks and browser verification)

## Running Tests

```bash
# Go control plane, MCP, evidence, protocol, Linux X11, Windows cross-vet
cd platforms
go vet ./...
go test -race -cover ./...
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=windows GOARCH=arm64 go vet ./...

# Static Linux binary + end-to-end Xvfb regression
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tmp/agentscreen ./cmd/agentscreen
cd ..
sh scripts/verify-linux.sh /tmp/agentscreen /tmp/agentscreen-qa.png

# macOS Swift unit tests (on macOS)
swift test --enable-code-coverage

# Node QA script syntax checks
for s in scripts/*.mjs; do node --check "$s"; done
```

## Conventions

- Keep `skills/agentscreen/SKILL.md` and `platforms/internal/mcp/SKILL.md` byte-identical.
- Never introduce GPL/AGPL dependencies into the Go binary or macOS app bundle (project is Apache-2.0).
- Update both `docs/en/` and `docs/zh-CN/` when changing user-facing CLI flags, exit codes, or MCP tools.
- Never commit secrets, personal filesystem paths, or tokens.
