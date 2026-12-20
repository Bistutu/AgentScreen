# AgentScreen 架构与契约

AgentScreen 采用 **「统一 Go 控制面 + 极薄原生显示宿主」** 架构：

- **控制面（`platforms/cmd/agentscreen`、`platforms/internal/{protocol,evidence,mcp,geometry}`）**：单一 Go CLI、`agentscreen/v1` 信封与统一退出码、`agentscreen.evidence/v1` 证据清单、纯 Go 双协议 MCP stdio 服务（协商 `2026-07-28` 及 `2025-06-18` / `2025-03-26` / `2024-11-05`）、嵌入式 `SKILL.md` 及 12 客户端原子安装器 `mcp install`。
- **Linux 后端（`platforms/internal/x11`）**：零 CGO `Xvfb` 瞬态租约（`PR_SET_CHILD_SUBREAPER` + `waitid(WNOWAIT)` 先于 `Kill(-pgid)`、`0600` 随机 `MIT-MAGIC-COOKIE-1`、清除 `WAYLAND_DISPLAY`/`WAYLAND_SOCKET`、缓冲 Xvfb 启动 stderr、`--lease-file`/`--lease-fd`），以及纯 Go `jezek/xgb` + `gen2brain/shm`（`0600` 权限 + 附着后立即 `IPC_RMID`，支持自动回退 `GetImage`）。
- **macOS 宿主（`Sources/DisplayCore`、`Sources/VirtualDisplayBridge`、`Sources/AgentScreen`）**：私有 `CGVirtualDisplay` Objective-C 桥接（专用串行队列、全量 selector 探测、`serialNum`/`serialNumber` 防护、可选 HiDPI 220ppi、`@autoreleasepool` 释放、显式 `-disconnect`）、`ScreenCaptureKit` 截图/预览、`AXUIElement` 窗口移动、SwiftUI 控制台，运行时目录迁至 Darwin 每用户私有临时目录。
- **Windows 实验性后端（`platforms/internal/winmonitor`）**：零外部依赖 Win32 枚举（包级复用 `syscall.NewCallback`）、支持裸 `ROOT\MTTVDD`、非主扩展屏防误触校验与 `SetWindowPos` 移动。

## 统一信封（`agentscreen/v1`）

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

## 证据清单（`agentscreen.evidence/v1`）

以原子方式写入 `agentscreen-manifest.json`（`0600`），强制校验产物路径未逃逸证据目录（防御路径穿越与符号链接），记录 SHA-256、`nonUniformPixels`、`focusAudit` 与 `cleanup`。

## 统一退出码

`0` 成功 · `1` 运行错误 · `2` 参数错误 · `3` 权限/租约拒绝 · `4` 冲突/超额/忙 · `5` 未找到/离线/平台不支持 · `124` 超时 · `130` `SIGINT` · `143` `SIGTERM`
