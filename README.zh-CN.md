<div align="center">

<img src="./site/assets/mark.svg" alt="AgentScreen" width="76" />

# AgentScreen

**面向 Playwright、浏览器扩展、原生桌面应用与 AI Agent 的瞬态、不抢焦点虚拟显示器与证据底座。**

<p>
  <a href="https://bistutu.github.io/AgentScreen/zh/"><img src="https://img.shields.io/badge/官网-文档与问答-1f4e5f?style=flat-square" alt="官网" /></a>
  <a href="https://github.com/Bistutu/AgentScreen/actions"><img src="https://img.shields.io/badge/CI-macOS_%7C_Linux_%7C_Windows-245b4a?style=flat-square" alt="CI" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/协议-Apache_2.0-495a63?style=flat-square" alt="Apache-2.0" /></a>
  <a href="./docs/zh-CN/faq.md"><img src="https://img.shields.io/badge/FAQ-常见问题-31444f?style=flat-square" alt="FAQ" /></a>
</p>

[官方网站](https://bistutu.github.io/AgentScreen/zh/) · [常见问题（FAQ）](./docs/zh-CN/faq.md) · [架构与契约](./docs/zh-CN/architecture.md) · [设计规范](./docs/DESIGN_SYSTEM.md) · [MCP 与技能](./skills/agentscreen/references/zh-Hans.md) · [安全说明](./SECURITY.md) · [English](./README.md)

</div>

---

AgentScreen 为自动化任务提供一块**独立的虚拟屏幕**——不抢占你的鼠标与焦点、不打扰主桌面，也不需要启动几个 GB 的虚拟机。

自 **v0.2.0** 起，整个仓库已统一重构为 **纯 Go（`CGO_ENABLED=0`）+ MyGo + `purego` + Vue 3（Studio Monolith）** 架构——零 Swift、零 Objective-C、零 CGO、零 ImageMagick。

它定位为**显示与证据底座**，而非又一个通用鼠标键盘代操 Agent：页面点击、输入与 DOM/控件操控请组合 `playwright-cli`、CDP、`chrome-devtools-mcp`、`cua-driver` 或 `agent-desktop` 使用。

## 为什么选择 AgentScreen？

- **真实独立屏幕，零虚拟机开销**：macOS 通过纯 Go `purego` 调用 `CGVirtualDisplay` 与 `ScreenCaptureKit`，配合 **MyGo + Vue 3** 桌面实时控制台；Linux 启动隔离 `Xvfb` 会话，使用**纯 Go `0600` `MIT-SHM` 抓帧（无需 ImageMagick）**。
- **Linux 抓帧比 ImageMagick `import` 快 8.6–8.8×**：Ubuntu 24.04 x86_64 实测常驻端到端 PNG 抓取为 `17.2 ms`（720p）、`36.7 ms`（1080p）、`143.0 ms`（4K），即使遭遇 `SIGKILL` 也保证 **0 个 SysV 共享内存残留**。
- **双协议 MCP + 12 客户端一键安装**：内置零第三方依赖的 Go stdio MCP 服务（协商 `2026-07-28` 及 `2025-06-18` / `2025-03-26` / `2024-11-05`），提供 **10 个精简扁平工具**（含 `agentscreen_run_and_capture` 与 `agentscreen_assert_visual_change` 宏工具）、落盘优先 SHA-256 截图、嵌入式 `skill://agentscreen/SKILL.md` 及 `agentscreen mcp install`。
- **诚实的安全边界**：虚拟显示器**不是**安全沙箱，同一操作系统用户仍共享文件系统、钥匙串与剪贴板。详情见 [SECURITY.md](./SECURITY.md) 与 [FAQ](./docs/zh-CN/faq.md)。

## 平台支持矩阵

| 平台 | 后端方案 | 截图采集 | 当前状态 |
| :--- | :--- | :--- | :--- |
| **macOS 14+** | 纯 Go `purego` `CGVirtualDisplay` + 本地守护进程 + **MyGo + Vue 3** 控制台 | `ScreenCaptureKit`（`purego`） | **主力支持（Tier-1）** — 本地构建默认临时签名，公开发布需配置 Developer ID 与公证 |
| **Linux (`amd64`/`arm64`)** | `Xvfb` 瞬态租约 + `PR_SET_CHILD_SUBREAPER` + `waitid` 回收 | 纯 Go `xgb` + `0600` `MIT-SHM`（自动回退 `GetImage`） | **主力支持（Tier-1）** — 仅需 `Xvfb`，无需 ImageMagick |
| **Windows (`x64`)** | 用户自备非主 [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver) | GDI `BitBlt` *（规划升级 DXGI/WGC）* | **实验性预览（Tier-2）** — ARM64 受 WHQL 与 GDI 黑帧限制暂不可用 |

## 快速开始

### Linux（Xvfb + 纯 Go MIT-SHM）

```bash
sudo apt-get install -y xvfb
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o agentscreen ./cmd/agentscreen

./agentscreen doctor --json
./agentscreen run --size 1920x1080 --ttl 900 --lease-file ./lease.json -- chromium --ozone-platform=x11
./agentscreen run --size 1280x720 -- sh -c 'xsetroot -solid "#268e68"; ./agentscreen screenshot --output frame.png --json'
```

- 推荐使用 `--lease-file <path>` 或 `--lease-fd <n>` 读取纯净租约 JSON，避免与子进程或 Xvfb `stderr` 混杂。
- 启动租约子进程时会自动移除 `WAYLAND_DISPLAY` / `WAYLAND_SOCKET`。
- 统一退出码：`0` 成功 · `1` 运行错误 · `2` 参数错误 · `3` 权限/租约拒绝 · `4` 冲突 · `5` 未找到/不支持 · `124` 超时 · `130` `SIGINT` · `143` `SIGTERM`。

### macOS 14+

需要 Go 1.27+ 与 Node 22+：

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

> **提示**：预览与截图需授权「屏幕与系统音频录制」，移动其他应用窗口需授权「辅助功能」。默认临时签名每次重编译会重置 TCC 权限；建议先打开 `AgentScreen.app` 再调 CLI，使权限归属统一到 `AgentScreen.app`。

### Windows（实验性 x64 自备驱动）

```powershell
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o agentscreen.exe ./cmd/agentscreen
.\agentscreen.exe list --json
.\agentscreen.exe screenshot --display '\\.\DISPLAY2' --output browser-qa.png
.\agentscreen.exe move --display '\\.\DISPLAY2' --pid 1234
```

## 开发与安全验证

所有日常检查均在硬件安全的 mock 模式下运行（`AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0`）：

```bash
npm run test:safety   # 静态门禁：零 Swift/ObjC/C 残留、SKILL.md 与 i18n 一致性、版本号对齐
npm run test:go       # go vet + 开启 -race 的 Go 单元/集成测试
npm run test:fe       # Vue 3 类型检查、单元测试与生产构建
npm run test:e2e      # 通过 --headless-bridge 驱动真实 Chromium 的 E2E 回归测试
npm run test:all      # 总控安全验收门禁（含 6 平台交叉编译）
```

## MCP 服务与 Agent 集成

```bash
./agentscreen mcp status
./agentscreen mcp install --client claude-code,codex,cursor,antigravity --dry-run
./agentscreen mcp install --client claude-code,codex,cursor,antigravity
```

支持 12 个主流客户端：`claude-code`、`codex`、`cursor`、`antigravity`、`gemini-cli`、`opencode`、`vscode`、`zed`、`cline`、`goose`、`kiro`、`lm-studio`。

## 同名说明

GitHub 上存在其他同名开源项目（如 Rust 编写的 `Fanzzzd/agent-screen`、Swift 编写的 `carleft/AgentScreen`）。本仓库为 **`Bistutu/AgentScreen`**（Apache-2.0），专注于跨平台 QA 虚拟屏底座、纯 Go macOS/Linux/Windows 后端、结构化证据清单（`agentscreen.evidence/v1`）与统一 MCP/CLI 契约。

## 致谢与协议

macOS 虚拟显示器封装参考了 [DeskPad](https://github.com/Stengo/DeskPad)、[VirtualDisplayKit](https://github.com/xocialize/VirtualDisplayKit) 与 [Chromium 多显示器测试](https://chromium.googlesource.com/chromium/src/+/HEAD/ui/display/mac/test/virtual_display_util_mac.mm)；项目基于 [MyGo](https://github.com/egoist/mygo)、[purego](https://github.com/ebitengine/purego)、[jezek/xgb](https://github.com/jezek/xgb) 与 [gen2brain/shm](https://github.com/gen2brain/shm) 构建。

项目基于 [Apache License 2.0](./LICENSE) 开源。
