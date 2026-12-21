---
name: agentscreen
description: Provision ephemeral, focus-safe virtual displays for headed Playwright, browser-extension, and native desktop QA with structured evidence manifests. Use when automation needs a real display without stealing the user's focus or polluting their main screen.
license: Apache-2.0
compatibility: macOS 14+ (CGVirtualDisplay + ScreenCaptureKit), Linux (Xvfb + pure-Go MIT-SHM), Windows x64 (experimental, BYO Virtual Display Driver)
allowed-tools: Bash(agentscreen:*) mcp__agentscreen__*
---

# AgentScreen

Use AgentScreen as a **display and evidence substrate** — pair it with `playwright-cli`, CDP, `chrome-devtools-mcp`, `cua-driver`, or `agent-desktop` for DOM and UI interactions. The MCP server exposes **10 flat tools** (including 2 single-turn macro tools) over dual `2026-07-28` / `2025-06-18` stdio.

## Safety Boundaries

- Virtual displays are **NOT a security sandbox**. Same OS user shares filesystem, keychain, and clipboard.
- Never silently escalate to real mouse/keyboard input. Request a time-boxed `input_lease` (10–600 s) with explicit user consent when host input is required.
- Never use a user's default Chrome profile for automated extension QA; create a fresh temporary `--user-data-dir`.
- Chrome 137+ removed `--load-extension` in branded Chrome (override removed in Chrome 142). Use Chrome for Testing / Chromium or `--remote-debugging-pipe` with `Extensions.loadUnpacked`.

## Recommended Workflow

1. **Check capabilities first**: run `agentscreen doctor --json` (or MCP tool `agentscreen_doctor`).
2. **Prefer macro tools over multi-turn chatter**:
   - `agentscreen_run_and_capture`: provision an ephemeral virtual display, optionally run a command, wait `settleMs`, capture a disk-first PNG (SHA-256 + `nonUniformPixels`), optionally write `agentscreen-manifest.json`, and tear down cleanly in **1 LLM turn**.
   - `agentscreen_assert_visual_change`: compare `before`/`after` PNGs (or poll a live session up to `timeoutMs`) using **exact RGB diffing** (never perceptual `dHash`, which misses small toasts/badges) and return `changed`, `changedPercent`, `changedPixels`, and `boundingBox`.
3. **Linux ephemeral QA (CLI)**:
   ```bash
   agentscreen run --size 1920x1080 --ttl 900 --lease-file ./lease.json -- <command>
   ```
   Inside the leased process, capture screenshots without ImageMagick:
   ```bash
   agentscreen screenshot --output ./evidence/frame.png --json
   ```
   Check `nonUniformPixels: true` so blank/black captures never pass silently.
4. **macOS persistent display QA**:
   - Create a display with bounded TTL (`create --name "Browser QA" --size 1920x1080 --ttl 900 --json`).
   - Capture screenshots with `screenshot <session> --output ./evidence/frame.png`.
   - Always close displays when finished (`close <session>`).
5. **Disk-first MCP captures**: prefer returning file paths + SHA-256 digests (`agentscreen_capture` / `agentscreen_run_and_capture`) instead of inline base64 images to preserve context tokens.
6. **Windows (experimental x64)**: enumerate with `agentscreen list --json` and target only non-primary recognized virtual displays. ARM64 virtual capture is currently unsupported due to WHQL signing and GDI black-frame limits.

## Exit Codes

`0` ok · `1` runtime error · `2` invalid input · `3` permission/lease denied · `4` conflict/capacity · `5` not found/unsupported · `124` TTL expired · `130` SIGINT · `143` SIGTERM
