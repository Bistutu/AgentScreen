## Summary

Describe what changed and why.

## Checklist

- [ ] Go checks pass (`cd platforms && go vet ./... && go test -race ./...`)
- [ ] Cross-platform impact checked (macOS / Linux / Windows experimental x64)
- [ ] `skills/agentscreen/SKILL.md` and `platforms/internal/mcp/SKILL.md` kept in sync if touched
- [ ] `docs/en/` and `docs/zh-CN/` updated if CLI/MCP behavior changed
- [ ] No secrets, tokens, or personal filesystem paths added
