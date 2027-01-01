<div align="center">

<img src="./site/assets/mark.svg" alt="AgentScreen" width="76" />

# AgentScreen

**Ephemeral, focus-safe virtual displays and verifiable evidence for automated QA and AI agents.**

<p>
  <a href="https://bistutu.github.io/AgentScreen/"><img src="https://img.shields.io/badge/Website-Docs_%26_FAQ-1f4e5f?style=flat-square" alt="Website" /></a>
  <a href="https://github.com/Bistutu/AgentScreen/actions"><img src="https://img.shields.io/badge/CI-macOS_%7C_Linux_%7C_Windows-245b4a?style=flat-square" alt="CI" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-495a63?style=flat-square" alt="Apache-2.0 License" /></a>
  <a href="./docs/en/faq.md"><img src="https://img.shields.io/badge/FAQ-Read_Answers-31444f?style=flat-square" alt="FAQ" /></a>
</p>

[Website](https://bistutu.github.io/AgentScreen/) · [FAQ / Q&A](./docs/en/faq.md) · [Architecture](./docs/en/architecture.md) · [Design System](./docs/DESIGN_SYSTEM.md) · [MCP & Skills](./skills/agentscreen/SKILL.md) · [Security](./SECURITY.md) · [简体中文](./README.zh-CN.md)

</div>

---

AgentScreen gives **Playwright, browser-extension QA, native desktop apps, and coding agents** their own isolated virtual display — without stealing your cursor, polluting your primary screen, or spinning up a multi-gigabyte VM.

As of **v0.2.0**, the entire repository is a unified **pure-Go (`CGO_ENABLED=0`) + MyGo + `purego` + Vue 3 (Studio Monolith)** stack — zero Swift, zero Objective-C, zero cgo, and zero ImageMagick.

It is designed as a **display and evidence substrate**, not yet another mouse-and-keyboard desktop agent: pair AgentScreen with `playwright-cli`, CDP, `chrome-devtools-mcp`, `cua-driver`, or `agent-desktop` for DOM and UI control.

## Why AgentScreen?

- **Real headed displays, zero VM tax** — macOS creates real `CGVirtualDisplay` outputs via pure-Go `purego` with `ScreenCaptureKit` capture and a live **MyGo + Vue 3** Studio UI; Linux spawns isolated `Xvfb` workspaces captured via **pure-Go `0600` `MIT-SHM` (zero ImageMagick)**.
- **8.6–8.8× faster Linux captures than ImageMagick `import`** — Measured on Ubuntu 24.04 x86_64: `17.2 ms` (720p), `36.7 ms` (1080p), and `143.0 ms` (4K) warm end-to-end PNG capture with **0 leaked SysV SHM segments** even under `SIGKILL`.
- **Dual-protocol MCP + 12-client installer** — Ships a zero-dep Go stdio MCP server negotiating `2026-07-28` and legacy `2025-06-18` / `2025-03-26` / `2024-11-05`, **10 tight flat tools** (including macro `agentscreen_run_and_capture` and `agentscreen_assert_visual_change`), disk-first SHA-256 captures, embedded `skill://agentscreen/SKILL.md`, and `agentscreen mcp install`.
- **Honest security & limits** — Virtual displays are **not** a security sandbox. Same OS users share filesystem, keychain, and clipboard. See [SECURITY.md](./SECURITY.md) and the [FAQ](./docs/en/faq.md).

## Platform Status

| Platform | Backend | Capture | Status |
| :--- | :--- | :--- | :--- |
| **macOS 14+** | Pure-Go `purego` `CGVirtualDisplay` + local daemon + **MyGo + Vue 3** Studio | `ScreenCaptureKit` (`purego`) | **Active (Tier-1)** — source build uses ad-hoc signing until Developer ID notarization is configured |
| **Linux (`amd64`/`arm64`)** | `Xvfb` ephemeral leases + `PR_SET_CHILD_SUBREAPER` + `waitid` cleanup | Pure-Go `xgb` + `0600` `MIT-SHM` (`GetImage` fallback) | **Active (Tier-1)** — requires `Xvfb` only, zero ImageMagick |
| **Windows (`x64`)** | BYO non-primary [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver) | GDI `BitBlt` *(DXGI/WGC planned)* | **Experimental (Tier-2)** — ARM64 capture currently returns black frames under GDI + WHQL limits |

## Quick Start

### Linux (Xvfb + Pure-Go MIT-SHM)

Install `Xvfb` (`sudo apt-get install xvfb`), build the static binary, and run an isolated workspace:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o agentscreen ./cmd/agentscreen

./agentscreen doctor --json
./agentscreen run --size 1920x1080 --ttl 900 --lease-file ./lease.json -- chromium --ozone-platform=x11
./agentscreen run --size 1280x720 -- sh -c 'xsetroot -solid "#268e68"; ./agentscreen screenshot --output frame.png --json'
```

- Use `--lease-file <path>` or `--lease-fd <n>` to obtain clean JSON metadata without mixing with child/Xvfb `stderr`.
- `WAYLAND_DISPLAY` and `WAYLAND_SOCKET` are automatically unset inside leased processes.
- Exit codes: `0` ok · `1` error · `2` invalid input · `3` permission/lease denied · `4` conflict · `5` not found/unsupported · `124` TTL expired · `130` `SIGINT` · `143` `SIGTERM`.

### macOS 14+

Requires Go 1.27+ and Node 22+:

```bash
npm --prefix frontend install
bash scripts/run-all-tests.sh --e2e
bash scripts/package-macos.sh ./dist --dmg
```

```bash
./agentscreen create --name "Browser QA" --size 1920x1080 --ttl 900 --json
./agentscreen list --json
./agentscreen screenshot <session> --output ./browser-qa.png
./agentscreen move <session> --pid <pid>
./agentscreen close <session>
./agentscreen stop
```

> **Note:** Screen preview/capture requires **Screen & System Audio Recording**; moving windows of other apps requires **Accessibility**. Default local builds are ad-hoc signed, so rebuilding changes CDHash and resets TCC grants. Launch `AgentScreen.app` before CLI commands so TCC attribution belongs consistently to `AgentScreen.app`.

### Windows (Experimental x64 BYO-Display)

```powershell
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o agentscreen.exe ./cmd/agentscreen
.\agentscreen.exe list --json
.\agentscreen.exe screenshot --display '\\.\DISPLAY2' --output browser-qa.png
.\agentscreen.exe move --display '\\.\DISPLAY2' --pid 1234
```

## Development & Verification

All routine checks run strictly in hardware-safe mock mode (`AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0`):

```bash
npm run test:safety   # Static guardrails, zero legacy Swift/ObjC/C, SKILL.md & i18n parity, version parity
npm run test:go       # go vet + race-enabled Go unit/integration tests
npm run test:fe       # Vue 3 typecheck, unit tests, and production build
npm run test:e2e      # Full-stack Playwright E2E regression via --headless-bridge
npm run test:all      # Master hardware-safe verification gate (includes 6-target cross-builds)
```

## MCP Server & Agent Integration

AgentScreen includes a zero-dependency Go MCP server (`stdio` NDJSON) with 10 flat, client-safe tools, `server/discover` + `structuredContent` (`2026-07-28`), concurrent worker pool + real cancellation, disk-first SHA-256 captures, an embedded `SKILL.md` resource, and a one-command installer supporting 12 clients (`claude-code`, `codex`, `cursor`, `antigravity`, `gemini-cli`, `opencode`, `vscode`, `zed`, `cline`, `goose`, `kiro`, `lm-studio`):

```bash
./agentscreen mcp status
./agentscreen mcp install --client claude-code,codex,cursor,antigravity --dry-run
./agentscreen mcp install --client claude-code,codex,cursor,antigravity
```

Pair it with your preferred driver:

- **Web & MV3 Extensions**: `playwright-cli` or `chrome-devtools-mcp` *(Note: branded Chrome 137+ removed `--load-extension`; use Chrome for Testing / Chromium or `--remote-debugging-pipe`.)*
- **Native Desktop Controls**: `cua-driver` or `agent-desktop`

## Naming Notice

Other open-source projects also use the name `agent-screen` / `AgentScreen` (including `Fanzzzd/agent-screen` in Rust and `carleft/AgentScreen` in Swift). This repository is **`Bistutu/AgentScreen`** (Apache-2.0), focused on cross-OS QA displays, pure-Go macOS/Linux/Windows backends, structured evidence manifests (`agentscreen.evidence/v1`), and unified MCP/CLI contracts.

## Documentation & Community

- [Official Website](https://bistutu.github.io/AgentScreen/)
- [FAQ & Troubleshooting](./docs/en/faq.md) · [常见问题（中文）](./docs/zh-CN/faq.md)
- [Architecture & Contracts](./docs/en/architecture.md) · [架构与契约（中文）](./docs/zh-CN/architecture.md)
- [Design System (Studio Monolith)](./docs/DESIGN_SYSTEM.md)
- [Security Policy](./SECURITY.md) · [Contributing](./CONTRIBUTING.md)

## Credits & License

The macOS virtual-display wrapper draws inspiration from [DeskPad](https://github.com/Stengo/DeskPad), [VirtualDisplayKit](https://github.com/xocialize/VirtualDisplayKit), and [Chromium's virtual display tests](https://chromium.googlesource.com/chromium/src/+/HEAD/ui/display/mac/test/virtual_display_util_mac.mm). Built with [MyGo](https://github.com/egoist/mygo), [purego](https://github.com/ebitengine/purego), [jezek/xgb](https://github.com/jezek/xgb), and [gen2brain/shm](https://github.com/gen2brain/shm).

Licensed under the [Apache License 2.0](./LICENSE).
