# AgentScreen Architecture & Contracts

As of **v0.2.0**, AgentScreen uses a single unified **Pure-Go (`CGO_ENABLED=0`) + MyGo + `purego` + Vue 3 (Studio Monolith)** architecture with **zero Swift, zero Objective-C, and zero cgo**.

## Repository Layout

- **Root Desktop App (`.` & `mygo.json`)**: MyGo desktop host embedding `frontend/dist` (`//go:embed`), exposing `StudioService` RPC + `stateUpdated`/`previewFrame` events, custom `preview://` frame scheme, and `--headless-bridge 127.0.0.1:<port>` mode for hardware-safe browser E2E testing.
- **Studio Frontend (`frontend/`)**: Vue 3 + TypeScript + Tailwind CSS v4 + Vite + `mygo-runtime` implementing the Studio Monolith design system (adaptive Light/Dark themes, EN/zh-Hans catalogs with 100% parity, Stage/Wall/Sidebar/Pop-out/Create/Permissions views, and auto-switching `MyGoBridge` / `HttpBridge` / `MockBridge`).
- **Core Control Plane (`internal/{buildinfo,geometry,protocol,safety,displaycore,mockengine,stream,service,cli}`)**:
  - `displaycore`: Models, `DisplayRegistry` (cap 6, min-heap TTL expiration, pub/sub), `SerialPool` (LIFO), `WireCodec` v2 (12-byte BE header + LE metadata + raw PNG attachment, legacy v1 JSON auto-detect), and bounded Unix socket transport (`getpeereid` via `purego` on macOS, `SO_PEERCRED` on Linux).
  - `safety`: Hardware interlock rejecting unguarded display creation under `testing.Testing()`, `AGENTSCREEN_BACKEND=mock`, or `AGENTSCREEN_ALLOW_REAL_DISPLAY=0`, plus main-display guards.
  - `mockengine`: Zero-hardware display engine (`0x5F000001+`, pre-seeded PID `1001`/`1002`) with synthetic animated stage frame generation (JPEG preview + PNG/SHA-256 capture).
  - `stream`: Multi-sink `DisplayStreamHub` aggregating Stage/Popout/Wall/Sidebar profiles, coalescing frames, and stopping capture immediately when idle or paused.
  - `service` & `cli`: `DisplayService` handling all 10 operations, aligned TTL timer, `DirectClient`, and CLI parser/formatter/exit-code parity.
- **Platform Backends**:
  - **macOS (`internal/macos/`)**: 100% pure-Go `purego` bindings for `libobjc`, `CoreGraphics`, `ApplicationServices`, `AppKit`, and `ScreenCaptureKit` (`CGVirtualDisplay` creation with dynamic selector probes, HiDPI 220ppi, `SCScreenshotManager`/`SCStream` live capture, batched `AXUIElement` window moving with rollback, TCC permissions, clipboard/Finder helpers).
  - **Linux (`internal/x11/`)**: Zero-CGO `Xvfb` lease runner (`PR_SET_CHILD_SUBREAPER`, `waitid(WNOWAIT)`, `0600` `MIT-MAGIC-COOKIE-1`, stripped Wayland vars, `--lease-file`/`--lease-fd`) and pure-Go `jezek/xgb` + `gen2brain/shm` (`0600` + immediate `IPC_RMID`, `GetImage` fallback).
  - **Windows (`internal/winmonitor/`)**: Zero-dep Win32 monitor enumeration, bare/instance `ROOT\MTTVDD` detection, non-primary guards, and `SetWindowPos` movement.
- **Evidence, MCP & CLI Binaries (`internal/{evidence,mcp}`, `cmd/{agentscreen,pngcheck,render-icon}`)**: Unified `agentscreen` CLI, `agentscreen.evidence/v1` manifest writer, dual-protocol MCP stdio server (`2026-07-28` + `2025-06-18` / `2025-03-26` / `2024-11-05`), embedded byte-identical `SKILL.md`, 12-client atomic `mcp install`, PNG pixel checker, and pure-Go SDF icon generator (`assets/icon.png` + `assets/AgentScreen.icns`).
- **Fixtures & Scripts (`testdata/fixtures/`, `scripts/`)**: Isolated QA fixtures, `verify-safety.mjs`, `verify-cli.mjs`, `verify-local.mjs`, `verify-bundle.mjs`, `e2e-regression.mjs`, `package-macos.sh`, and `run-all-tests.sh`.

## Unified Envelope (`agentscreen/v1`)

```json
{
  "schema": "agentscreen/v1",
  "ok": true,
  "command": "agentscreen_capture",
  "data": {
    "path": "/path/to/frame.png",
    "sha256": "...",
    "bytes": 13328,
    "width": 1920,
    "height": 1080,
    "backend": "mit-shm",
    "nonUniformPixels": true
  }
}
```

## Evidence Manifest (`agentscreen.evidence/v1`)

Written atomically as `agentscreen-manifest.json` (`0600`), verifying every artifact resides inside the evidence directory (rejecting symlink escapes and path traversal), recording SHA-256 digests, `nonUniformPixels`, `focusAudit`, and `cleanup`.

## Canonical Exit Codes

| Code | Meaning |
| :---: | :--- |
| `0` | Success |
| `1` | Runtime / backend error |
| `2` | Invalid input / usage |
| `3` | Permission or `input_lease` denied |
| `4` | Conflict / capacity / busy |
| `5` | Not found / offline / unsupported platform |
| `124` | TTL or lease timeout |
| `130` | `SIGINT` |
| `143` | `SIGTERM` |
