# AgentScreen FAQ (Q&A)

## Product & Positioning

### When do I actually need AgentScreen instead of `playwright --headless`?
Use headless Playwright for ordinary DOM/API tests. Use AgentScreen when you need a **real headed display**:
- Chrome/MV3 extensions with toolbar popups, `sidePanel`, or OS-level window chrome.
- Native desktop apps (Electron, Tauri, macOS AppKit/SwiftUI, Xcode, Finder) that have no headless mode.
- Real host GPU / WebGL / ColorSync / audio behavior without spinning up a full VM.
- Side-by-side local AI agent QA where stealing focus or moving the user's cursor is unacceptable.

### Why did AgentScreen v0.2.0 migrate from Swift/ObjC to pure Go + MyGo + Vue 3?
Unifying the macOS desktop app, CLI, MCP server, Linux X11 capture, and Windows monitor backend into a single `CGO_ENABLED=0` Go module eliminates toolchain splits, removes Swift/ObjC/cgo complexity, enables instant 6-target cross-compilation, and allows deterministic headless browser E2E testing of the exact Studio UI (`--headless-bridge` + Playwright).

### Does AgentScreen bypass anti-bot or CAPTCHA systems?
No. Running Chromium inside `Xvfb` or `CGVirtualDisplay` does **not** make automation invisible to bot detection, and AgentScreen is not built for bypassing protections.

### Why doesn't AgentScreen include click/type/drag computer-use tools?
That layer is already well served by `playwright-cli`, `chrome-devtools-mcp`, `cua-driver`, and `agent-desktop`. AgentScreen stays focused on **display lifecycle, focus safety, HITL input leases, and verifiable evidence (`agentscreen.evidence/v1`)** so you can compose it with the best driver for each job.

### How does `Bistutu/AgentScreen` relate to `Fanzzzd/agent-screen` or `carleft/AgentScreen`?
They are independent open-source projects that share the name. `Bistutu/AgentScreen` (Apache-2.0) focuses on a unified pure-Go cross-OS architecture (macOS `purego` + Linux `MIT-SHM` + experimental Windows x64), disk-first QA evidence manifests, and minimal MCP surface area.

## Security & Trust

### Is a virtual display a security sandbox?
**No.** A process running on a virtual display still runs as your OS user and shares your filesystem, environment, SSH keys, Keychain, and clipboard. Never run untrusted code solely behind a virtual display — use containers or VMs (`tart`, Docker, MicroVMs) for security isolation.

### Why are signing, notarization, and visible indicators important after LawfulRAT?
On Dec 10, 2026, Malwarebytes documented **LawfulRAT**, which abused `CGVirtualDisplay` ("HVNC Display") to run hijacked browsers off-screen. Legitimate tools must be unmistakably transparent: Apache-2.0 source, Developer ID notarization (supported in `scripts/package-macos.sh` & CI), private `0700`/`0600` runtime dirs (no predictable `/tmp`), `0600` SysV SHM, explicit `input_lease` consent before real host input, and visible active-screen status.

## macOS

### Why do Screen Recording or Accessibility permissions reset after rebuilding?
Local builds default to ad-hoc signing (`codesign --sign -`), which changes the binary CDHash on every rebuild and invalidates macOS TCC grants. Use a persistent Developer ID certificate (`AGENTSCREEN_SIGN_IDENTITY`) for stable grants.

### Does `CGVirtualDisplay` work on the Mac App Store?
No. `CGVirtualDisplay` is an undocumented private CoreGraphics SPI, which disqualifies Mac App Store submission (Guideline 2.5.1). AgentScreen distributes directly outside the App Store.

### Why does Preview work while CLI `screenshot` or `move` reports missing permission?
Whichever process launches `agentscreen serve` first (GUI app or Terminal) becomes its responsible TCC process on macOS. Opening `AgentScreen.app` first avoids split attribution.

## Linux

### Do I need ImageMagick installed?
**No.** AgentScreen uses a pure-Go zero-CGO X11 backend (`jezek/xgb` + `gen2brain/shm`) with `0600` SysV shared memory (immediately marked `IPC_RMID` after attach) and automatic `GetImage` fallback. You only need `Xvfb`.

### Why did Chromium WebGL stop working under `Xvfb`?
Chromium has been retiring automatic SwiftShader WebGL fallback. Use Mesa `llvmpipe` software rendering (which also uses ~49% less CPU than SwiftShader in 2026 benchmarks) and keep `--ozone-platform=x11`.

### Does AgentScreen work on GNOME 50 / Plasma 6.8 Wayland-only desktops?
Yes, as long as `Xvfb` is installed. AgentScreen starts an isolated X11 server independent of your host compositor and unsets `WAYLAND_DISPLAY` / `WAYLAND_SOCKET` inside the leased child environment.

### How do I avoid Xvfb `xkbcomp` warnings breaking JSON parsing?
Pass `--lease-file <path>` or `--lease-fd <n>` to `agentscreen run` instead of parsing `stderr`. Xvfb startup stderr is also buffered so legacy `--json` output stays clean on success.

## Windows & Browser Extensions

### Why is Windows marked Experimental (x64 BYO-display)?
Windows lacks a built-in zero-privilege virtual monitor server like `Xvfb`. On x64, AgentScreen works with a user-installed [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver). On Windows 11 24H2/25H2 **ARM64**, strict KMCI/WHQL signing blocks non-WHQL IddCx drivers, and current GDI `BitBlt` capture produces black 4K frames — DXGI Desktop Duplication + WGC support is planned next.

### Why won't `--load-extension` work in Google Chrome 137+ / 142+?
Google removed `--load-extension` from branded Chrome 137 and removed the override flag in Chrome 142. Use **Chrome for Testing / Chromium** or load unpacked extensions over `--remote-debugging-pipe` (`Extensions.loadUnpacked`).

## MCP & Skills

### Why does `agentscreen_capture` return a file path instead of inline base64?
Large inline base64 PNGs quickly exhaust coding-agent context windows. Disk-first replies return `{ path, sha256, bytes, width, height, backend, nonUniformPixels }` in under 1 KB so agents can inspect metadata cheaply and open the file only when needed.

### How do I install AgentScreen into Claude Code, Codex, Cursor, or Antigravity?
Run:
```bash
agentscreen mcp install --client claude-code,codex,cursor,antigravity --dry-run
agentscreen mcp install --client claude-code,codex,cursor,antigravity
```
Existing MCP servers in your config files are preserved, and writes are atomic (`0600`). Note that Codex defaults to a 60s MCP tool timeout.
