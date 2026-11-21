# Sideframe

Sideframe 给自动化任务一块独立的屏幕。macOS 版创建真实系统显示器，可以在没有实时预览时继续使用。桌面 App 和 CLI 共用同一个本地服务。

## 试用 macOS 版

解压后双击 Sideframe.app。点击「新建显示器」并选分辨率。用「预览」打开画面，关闭预览可继续运行屏幕内的应用。显示器菜单可保存 PNG、复制会话 ID 或关闭显示器。

屏幕预览和截图需要在系统设置中授权「屏幕与系统音频录制」。CLI 移动其他 App 的窗口需要「辅助功能」。Traces 和截图应放在本轮证据目录。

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

需要 Xcode 及 macOS SDK、Swift 6 和 Node.js 22。用 `swift test --enable-code-coverage` 运行 Swift 单测。执行 `scripts/package-macos.sh <输出目录>` 构建通用安装包。默认构建使用临时签名，仅供内部试用。

Sideframe 的显示器封装参考了 [DeskPad](https://github.com/Stengo/DeskPad)、[VirtualDisplayKit](https://github.com/xocialize/VirtualDisplayKit) 和 [Chromium 的多显示器测试](https://chromium.googlesource.com/chromium/src/+/HEAD/ui/display/mac/test/virtual_display_util_mac.mm)。`CGVirtualDisplay` 是 macOS 私有 API。ScreenCaptureKit 用于一次性截图和按需预览。

浏览器回归执行 `npm ci`、`npx playwright install chromium` 后运行 `npm run test:playwright -- <证据目录>`。原生回归使用 `npm run test:macos -- <证据目录>`。macOS 回归需要图形登录会话。测试仅操作独立屏幕和浏览器配置。用 `SIDEFRAME_EXTENSION_DIR` 指定解包后的 FluentRead 发布包，并设置 `SIDEFRAME_TRANSLATION_URL=fixture`，可验证英文段落的翻译、恢复和再次翻译。焦点安全 helper 的安装与指定方式见 [Codex Skill](codex-skills/sideframe-playwright-test/SKILL.md)。

## Linux X11

Linux 版通过 Xvfb 启动独立 X11 桌面。进程退出或租约到期即释放。安装 `Xvfb`，截图还需 ImageMagick 的 `import`。实际连接的显示器与 Wayland 拓扑由当前桌面环境管理。

```bash
./sideframe doctor --json
./sideframe run --size 1920x1080 --ttl 900 -- chromium --ozone-platform=x11
./sideframe run --size 1280x720 -- sh -c 'xsetroot -solid "#268e68"; ./sideframe screenshot --output frame.png'
```

## Windows 技术预览

Windows 命令行可枚举当前桌面显示器。截图和窗口移动面向已由兼容驱动接入的非主扩展屏。x64 运行器已通过 4K 虚拟屏截图和窗口移动。ARM64 已通过独立屏接入和窗口移动，整屏截图仍有黑屏问题。 [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver)

```powershell
.\sideframe.exe list --json
.\sideframe.exe screenshot --display '\\.\DISPLAY2' --output browser-qa.png
.\sideframe.exe move --display '\\.\DISPLAY2' --pid 1234
```

## Windows 与 Linux 验收

使用远程系统运行验收。在 GitHub Actions 中运行 `Native Linux and Windows tests`。Linux 两种架构安装 Xvfb，实际验证 720p、4K、截图、并发会话和到期清理。Windows 两种架构运行 Go 单测、Win32 ABI 检查和 CLI。Windows 运行器有交互桌面时会额外枚举屏幕，并检查主屏拒绝截图。 [工作流](.github/workflows/native-platforms.yml) · [运行器规格](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)

在临时 GitHub Windows 运行器上验收 4K 时，手动运行工作流并勾选 `verify_hosted_driver`。测试使用固定版本的签名驱动，结束后释放测试设备。使用预先配置扩展屏的专用远程 Windows 11 机器时，给运行器添加 `sideframe-display` 标签并勾选 `verify_driver`。两种方式都检查窗口位置、前台窗口、截图尺寸和画面像素。 [Windows 回归脚本](scripts/verify-windows.ps1)
