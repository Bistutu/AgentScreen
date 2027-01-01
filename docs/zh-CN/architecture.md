# AgentScreen 架构与契约

自 **v0.2.0** 起，AgentScreen 全面收敛为单一统一的 **纯 Go（`CGO_ENABLED=0`）+ MyGo + `purego` + Vue 3（Studio Monolith）** 架构，**零 Swift、零 Objective-C、零 CGO**。

## 仓库结构

- **桌面宿主（`.` 与 `mygo.json`）**：MyGo 桌面应用，通过 `//go:embed` 内嵌 `frontend/dist`，暴露 `StudioService` RPC、`stateUpdated`/`previewFrame` 事件、`preview://` 自定义帧协议，以及供硬件安全浏览器 E2E 验收使用的 `--headless-bridge 127.0.0.1:<port>` 模式。
- **控制台前端（`frontend/`）**：Vue 3 + TypeScript + Tailwind CSS v4 + Vite + `mygo-runtime`，完整实现 Studio Monolith 设计规范（浅色/深色自适应主题、EN/zh-Hans 100% 键对齐、聚焦/多屏/侧边栏/独立弹出/新建/权限设置视图，以及 `MyGoBridge` / `HttpBridge` / `MockBridge` 三模式自动切换）。
- **核心控制面（`internal/{buildinfo,geometry,protocol,safety,displaycore,mockengine,stream,service,cli}`）**：
  - `displaycore`：数据模型、`DisplayRegistry`（上限 6、最小堆 TTL 过期、发布/订阅）、`SerialPool`（LIFO）、`WireCodec` v2（12 字节大端头 + 小端元数据 + 原始 PNG 附件，自动兼容 v1 JSON），以及有界 Unix Socket 传输（macOS 通过 `purego` 调用 `getpeereid`，Linux 使用 `SO_PEERCRED`）。
  - `safety`：硬件安全互锁，在 `testing.Testing()`、`AGENTSCREEN_BACKEND=mock` 或 `AGENTSCREEN_ALLOW_REAL_DISPLAY=0` 下强制阻断真实显示调用，并校验非主屏 ID。
  - `mockengine`：零硬件模拟引擎（`0x5F000001+`、预置 PID `1001`/`1002`）与合成动画帧生成器（JPEG 实时预览 + PNG/SHA-256 截图）。
  - `stream`：多路汇流 `DisplayStreamHub`（聚合聚焦/弹出/多屏/侧边栏档位，帧合并，零订阅或暂停时立即停流清缓冲）。
  - `service` 与 `cli`：`DisplayService`（完整支持 10 个操作、对齐 TTL 定时器、`DirectClient`）与 CLI 参数解析/格式化/退出码。
- **原生平台后端**：
  - **macOS（`internal/macos/`）**：100% 纯 Go `purego` 绑定 `libobjc`、`CoreGraphics`、`ApplicationServices`、`AppKit` 与 `ScreenCaptureKit`（动态 selector 探测创建 `CGVirtualDisplay`、HiDPI 220ppi、`SCScreenshotManager`/`SCStream` 抓帧、批量 `AXUIElement` 移动与回滚、TCC 权限与剪贴板/访达辅助）。
  - **Linux（`internal/x11/`）**：零 CGO `Xvfb` 瞬态租约（`PR_SET_CHILD_SUBREAPER` + `waitid(WNOWAIT)`、`0600` 随机 `MIT-MAGIC-COOKIE-1`、清除 Wayland 变量、`--lease-file`/`--lease-fd`），以及纯 Go `jezek/xgb` + `gen2brain/shm`（`0600` 权限 + 附着后立即 `IPC_RMID`，自动回退 `GetImage`）。
  - **Windows（`internal/winmonitor/`）**：零外部依赖 Win32 枚举、支持裸 `ROOT\MTTVDD`、非主屏防误触校验与 `SetWindowPos` 移动。
- **证据、MCP 与工具二进制（`internal/{evidence,mcp}`、`cmd/{agentscreen,pngcheck,render-icon}`）**：统一 `agentscreen` CLI、`agentscreen.evidence/v1` 清单写入器、双协议 MCP stdio 服务（`2026-07-28` + `2025-06-18` / `2025-03-26` / `2024-11-05`）、字节级一致的嵌入式 `SKILL.md`、12 客户端原子 `mcp install`、PNG 校验器与纯 Go SDF 图标生成器（`assets/icon.png` + `assets/AgentScreen.icns`）。
- **测试夹具与脚本（`testdata/fixtures/`、`scripts/`）**：隔离 QA 夹具、`verify-safety.mjs`、`verify-cli.mjs`、`verify-local.mjs`、`verify-bundle.mjs`、`e2e-regression.mjs`、`package-macos.sh` 与 `run-all-tests.sh`。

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
