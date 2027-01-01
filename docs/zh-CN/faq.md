# AgentScreen 常见问题（FAQ）

## 产品定位

### 什么时候真正需要 AgentScreen，而不是 `playwright --headless`？
普通 DOM/接口测试用无头 Playwright 即可。以下场景需要**真实有头虚拟显示器**：
- 需要验证 toolbar popup、`sidePanel` 或系统窗口边框的 Chrome/MV3 扩展。
- 没有无头模式的原生桌面应用（Electron、Tauri、macOS AppKit/SwiftUI、Xcode 等）。
- 需要复用宿主机真实 GPU / WebGL / ColorSync / 音频，但不想启动数 GB 虚拟机。
- 人机并行协作的本地 AI Agent QA，不能抢占鼠标焦点或弄乱主屏。

### 为什么 v0.2.0 从 Swift/ObjC 重构为纯 Go + MyGo + Vue 3？
将 macOS 桌面应用、CLI、MCP 服务、Linux X11 抓帧与 Windows 显示器后端统一到单个 `CGO_ENABLED=0` Go 模块后，消除了多工具链割裂与 Swift/ObjC/CGO 维护负担，支持 6 目标一键交叉编译，并可通过 `--headless-bridge` + Playwright 对真实控制台 UI 进行硬件安全的端到端回归测试。

### AgentScreen 能绕过反爬虫或 CAPTCHA 吗？
**不能。** 在 `Xvfb` 或 `CGVirtualDisplay` 中运行浏览器并不能躲避风控检测，AgentScreen 也不面向反检测场景。

### 为什么不内置鼠标点击、键盘输入和拖拽工具？
`playwright-cli`、`chrome-devtools-mcp`、`cua-driver` 和 `agent-desktop` 已经把操控层做得非常好。AgentScreen 专注做好**虚拟屏生命周期、焦点保护、HITL 输入租约与可核验证据清单（`agentscreen.evidence/v1`）**，与任意驱动工具自由组合。

### 和 `Fanzzzd/agent-screen`、`carleft/AgentScreen` 是什么关系？
它们是彼此独立的开源项目，恰好同名。本仓库 **`Bistutu/AgentScreen`**（Apache-2.0）聚焦跨操作系统统一契约（纯 Go macOS `purego` + Linux `MIT-SHM` + Windows 实验性 x64）、落盘优先证据清单与精简 MCP 工具面。

## 安全与信任

### 虚拟显示器等于安全沙箱吗？
**不是。** 虚拟屏上的进程仍以你的系统用户身份运行，共享文件系统、环境变量、SSH 密钥、钥匙串与剪贴板。运行不可信代码请使用 Docker、`tart` 或 MicroVM。

### 为什么强调签名、公证、非 `/tmp` 目录和 `input_lease`？
2026-12-10 Malwarebytes 披露了利用 `CGVirtualDisplay`（"HVNC Display"）隐藏恶意 Chrome 操作的 **LawfulRAT**。合法工具必须做到透明可核验：Apache-2.0 开源、正式版 Developer ID 签名与公证（`scripts/package-macos.sh` 与 CI 已集成）、用户私有 `0700`/`0600` 运行时目录、`0600` 共享内存权限，以及涉及真实输入时的显式授权边界（`input_lease`）。

## macOS

### 为什么重新编译后录屏/辅助功能权限会失效？
本地默认使用 ad-hoc 临时签名（`codesign --sign -`），每次编译都会改变 CDHash，导致 TCC 授权重置。配置持久的 `AGENTSCREEN_SIGN_IDENTITY` 可避免反复授权。

### 能否上架 Mac App Store？
不能。`CGVirtualDisplay` 属于未公开的私有 CoreGraphics SPI，不符合 App Store 审核规则（2.5.1），需采用 App Store 外直接分发。

### 为什么桌面预览正常，但 CLI `screenshot` 或 `move` 提示无权限？
先启动 `agentscreen serve` 的一方（GUI 或终端）会成为守护进程的 TCC 责任进程。建议先打开 `AgentScreen.app` 再使用 CLI。

## Linux

### 还需要安装 ImageMagick 吗？
**不需要。** AgentScreen 使用纯 Go 零 CGO 的 `jezek/xgb` + `gen2brain/shm` 后端，以 `0600` 共享内存并在附着后立即 `IPC_RMID`（不可用时自动回退 `GetImage`），仅需安装 `Xvfb`。

### 为什么 Chromium WebGL 在 `Xvfb` 下异常？
Chromium 正在退场自动 SwiftShader WebGL 回退。请切换到 Mesa `llvmpipe` 软件渲染（2026 年基准测试比 SwiftShader 省约 49% CPU）并保留 `--ozone-platform=x11`。

### GNOME 50 / Plasma 6.8 等纯 Wayland 桌面能用吗？
可以，只要系统安装了 `Xvfb`。AgentScreen 会启动独立 X11 服务，并在租约子进程中自动清除 `WAYLAND_DISPLAY` / `WAYLAND_SOCKET`。

### 如何避免 Xvfb 的 `xkbcomp` 警告破坏 JSON 解析？
使用 `--lease-file <path>` 或 `--lease-fd <n>` 获取干净的租约 JSON，同时启动阶段的 Xvfb `stderr` 已被缓冲隔离。

## Windows 与浏览器扩展

### 为什么 Windows 标记为实验性（x64 自备驱动）？
Windows 没有像 `Xvfb` 这样内置的零特权虚拟屏服务。x64 下可配合用户自行安装的 [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver) 使用；Windows 11 24H2/25H2 **ARM64** 受 KMCI/WHQL 签名墙限制，且现有 GDI `BitBlt` 在 ARM64 返回全黑 4K 画面，后续规划切换至 DXGI Desktop Duplication + WGC 双路径。

### 为什么 Chrome 137+ / 142+ 不能用 `--load-extension`？
Google 在品牌版 Chrome 137 移除了 `--load-extension`，并在 142 移除了覆盖参数。测试扩展请改用 **Chrome for Testing / Chromium**，或通过 `--remote-debugging-pipe` 调用 `Extensions.loadUnpacked`。

## MCP 与技能

### 为什么 `agentscreen_capture` 默认返回文件路径而非 base64？
大体积内联 base64 图片会迅速挤爆 Coding Agent 的上下文窗口。落盘优先返回 `< 1 KB` 的 JSON（含 `path`、`sha256`、`bytes`、`width`、`height`、`backend`、`nonUniformPixels`），既省 token 又便于审计校验。

### 如何接入 Claude Code、Codex、Cursor 或 Antigravity？
```bash
agentscreen mcp install --client claude-code,codex,cursor,antigravity --dry-run
agentscreen mcp install --client claude-code,codex,cursor,antigravity
```
安装器以原子方式（`0600`）更新配置并保留已有其他 MCP 服务。注意 Codex 默认工具超时为 60 秒。
