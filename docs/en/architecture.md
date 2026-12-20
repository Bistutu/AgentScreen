# AgentScreen Architecture & Contracts

AgentScreen converges on a **Unified Go Control Plane + Thin Native Display Hosts** architecture:

- **Control Plane (`platforms/cmd/agentscreen`, `platforms/internal/{protocol,evidence,mcp,geometry}`)**: Single Go CLI, `agentscreen/v1` envelope & canonical exit codes, `agentscreen.evidence/v1` manifest writer, pure-Go dual-protocol MCP stdio server (`2026-07-28` + `2025-06-18` / `2025-03-26` / `2024-11-05`), embedded `SKILL.md`, and 12-client atomic `mcp install`.
- **Linux Backend (`platforms/internal/x11`)**: Zero-CGO `Xvfb` lease runner with `PR_SET_CHILD_SUBREAPER`, `waitid(WNOWAIT)` before `Kill(-pgid)`, `0600` CSPRNG `MIT-MAGIC-COOKIE-1`, stripped `WAYLAND_DISPLAY`/`WAYLAND_SOCKET`, buffered Xvfb startup stderr, `--lease-file`/`--lease-fd`, and pure-Go `jezek/xgb` + `gen2brain/shm` (`0600` + immediate `IPC_RMID`) root-window capture with `GetImage` fallback.
- **macOS Host (`Sources/DisplayCore`, `Sources/VirtualDisplayBridge`, `Sources/AgentScreen`)**: Private `CGVirtualDisplay` Objective-C bridge (dedicated serial queue, full selector probes, guarded `serialNum`/`serialNumber`, optional HiDPI 220 ppi, `@autoreleasepool` hygiene, explicit `-disconnect`), `ScreenCaptureKit` capture/preview, `AXUIElement` mover, SwiftUI dashboard, and per-user Darwin temporary runtime dir.
- **Windows Experimental Backend (`platforms/internal/winmonitor`)**: Zero-dep Win32 monitor enumeration (package-level reused `syscall.NewCallback`), bare & instance `ROOT\MTTVDD` matching, non-primary extended-display guards, and `SetWindowPos` movement.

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
