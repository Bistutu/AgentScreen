# Sideframe

Sideframe 给自动化任务一块独立的屏幕。macOS 版创建真实系统显示器，可以在没有实时预览时继续使用。桌面 App 和 CLI 共用同一个本地服务。

> **许可证**：[Apache-2.0](LICENSE)。  
> **安全边界说明**：虚拟显示器**不是**安全沙箱（同一 OS 用户仍共享文件系统、钥匙串与剪贴板），仅用于隔离窗口画面与自动化测试证据。

## 试用 macOS 版

解压后双击 Sideframe.app。点击「新建显示器」并选分辨率。用「预览」打开画面，关闭预览可继续运行屏幕内的应用。显示器菜单可保存 PNG、复制会话 ID 或关闭显示器。

屏幕预览和截图需要在系统设置中授权「屏幕与系统音频录制」。CLI 移动其他 App 的窗口需要「辅助功能」。Traces 和截图应放在本轮证据目录。

> **已知限制（v0.1）**：
> - 默认构建使用临时（ad-hoc）签名，每次重新编译会变化 CDHash 并导致 TCC 授权失效；公开发布前需接入 Developer ID 签名与公证。
> - CLI 与 GUI 共享同一个 `sideframe serve` 守护进程；若由终端先启动守护进程，TCC 授权会归属终端而非 `Sideframe.app`（v2 规划将统一通过 LaunchServices 唤醒宿主 App）。
> - 在 Dashboard 打开时执行 `sideframe stop` 可能会在 2 秒轮询时重新拉起本地服务。

```bash
./sideframe create --name "Browser QA" --size 1920x1080 --ttl 900 --json
./sideframe list --json
./sideframe screenshot <session> --output ./browser-qa.png
./sideframe move <session> --pid <pid>
./sideframe close <session>
./sideframe stop
```

使用 `./sideframe --help` 查看命令。CLI 会话默认 30 分钟，可用 `renew` 延期。桌面创建的显示器会保留到手动关闭或本地服务停止。App 关闭或预览隐藏时，持续捕获会停止。系统可能会重新排列虚拟显示器上的窗口。

## 开发

需要 Xcode 及 macOS SDK、Swift 6、Go 1.24+ 和 Node.js 22+。用 `swift test --enable-code-coverage` 运行 Swift 单测。执行 `scripts/package-macos.sh <输出目录>` 构建通用安装包（默认先跑 `swift test`，可通过 `SIDEFRAME_SKIP_TESTS=1` 跳过）。

Sideframe 的显示器封装参考了 [DeskPad](https://github.com/Stengo/DeskPad)、[VirtualDisplayKit](https://github.com/xocialize/VirtualDisplayKit) 和 [Chromium 的多显示器测试](https://chromium.googlesource.com/chromium/src/+/HEAD/ui/display/mac/test/virtual_display_util_mac.mm)。`CGVirtualDisplay` 是 macOS 私有 API。ScreenCaptureKit 用于一次性截图和按需预览。

浏览器回归执行 `npm ci`、`npx playwright install chromium` 后运行 `npm run test:playwright -- <证据目录>`。原生回归使用 `npm run test:macos -- <证据目录>`。macOS 回归需要图形登录会话。聚焦安全 helper 可通过 `SIDEFRAME_FOCUS_SAFE_HELPER` 指定（扩展诊断 helper 通过 `SIDEFRAME_EXTENSION_DIAGNOSTICS_HELPER` 指定），参考 [Codex Skill](codex-skills/sideframe-playwright-test/SKILL.md)。

## Linux X11（纯 Go 零 ImageMagick）

Linux 版通过 `Xvfb` 启动独立 X11 桌面，进程退出、信号中断（`SIGINT` 返回 `130`，`SIGTERM` 返回 `143`）或租约到期（返回 `124`）即清理。仅需安装 `Xvfb`，截图已切换为纯 Go `xgb` + `0600` `MIT-SHM`（不可用时自动回退 `GetImage`），**无需安装 ImageMagick**。

```bash
./sideframe doctor --json
./sideframe run --size 1920x1080 --ttl 900 --lease-file ./lease.json -- chromium --ozone-platform=x11
./sideframe run --size 1280x720 -- sh -c 'xsetroot -solid "#268e68"; ./sideframe screenshot --output frame.png --json'
```

推荐脚本调用时使用 `--lease-file <path>` 或 `--lease-fd <n>` 获取干净的租约 JSON（避免与子进程 stderr 混杂）。启动子进程时会自动移除 `WAYLAND_DISPLAY` / `WAYLAND_SOCKET`。

## Windows 实验性预览（x64 BYO 显示器）

Windows 命令行目前为 **实验性 x64 技术预览**，用于枚举当前桌面显示器，并面向用户自备兼容驱动接入的非主扩展屏截图与移动窗口。 [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver)

- **x64**：在托管 runner 上已完成 4K 虚拟屏探测验证。
- **ARM64**：受 Windows 11 24H2/25H2 KMCI/WHQL 驱动签名政策限制，且当前 GDI `BitBlt` 抓取仍存在全黑帧问题，暂不宣称可用（规划在后续阶段切换为 DXGI Desktop Duplication + WGC 双路径）。

```powershell
.\sideframe.exe list --json
.\sideframe.exe screenshot --display '\\.\DISPLAY2' --output browser-qa.png
.\sideframe.exe move --display '\\.\DISPLAY2' --pid 1234
```

## CI 与验收

GitHub Actions 工作流 `Native Linux, macOS, and Windows tests` 覆盖：
- **Linux (`amd64` / `arm64`)**：`go vet`、`go test -race`、零 CGO 静态编译，以及无 ImageMagick 的真实 `Xvfb` 720p/1080p/1440p/竖屏/4K 像素校验、私有 X11 认证、并发会话、TTL 与快速失败检查。
- **macOS (`macos-15`)**：`swift test --enable-code-coverage`、`swift build` 及 CLI 冒烟。
- **Windows (`amd64` / `arm64`)**：`go vet`、Go 单测、Win32 ABI 检查与 CLI 校验；手动触发 `verify_hosted_driver` 可运行临时签名驱动探测（ARM64 暂标 `continue-on-error`），专用 `sideframe-display` runner 可勾选 `verify_driver`。 [工作流](.github/workflows/native-platforms.yml) · [Windows 回归脚本](scripts/verify-windows.ps1)
