---
name: sideframe-playwright-test
description: Verify Sideframe virtual displays, native preview, or a headed Playwright browser on a Sideframe-owned macOS screen. Use the FluentRead browser skills for ordinary FluentRead acceptance and use this skill when Sideframe is the display under test.
---

# Sideframe Playwright 回归

从本机的 Sideframe 源码目录构建。若工作区有证据目录，将结果存入其中的新子目录。

```sh
swift test --enable-code-coverage
npm ci
npx playwright install chromium
npm run test:macos -- <证据目录>
npm run test:playwright -- <证据目录>
```

- 使用有图形登录会话的 macOS。命令行默认为 `.build/debug/sideframe`，试用安装包验收用 `SIDEFRAME_BIN` 指向 App 内的实际可执行文件。原生预览回归还需要 debug 可执行文件，可用 `SIDEFRAME_DEBUG_BIN` 指定。保留记录中的实际二进制与系统版本。
- Playwright 优先用项目锁定的 Chromium。已有对应版本的本地依赖时，`SIDEFRAME_PLAYWRIGHT_ROOT` 可指向包含 `playwright` 的包目录。macOS 焦点保护用已安装的 FluentRead 网页翻译技能 helper，或用 `SIDEFRAME_FOCUS_SAFE_HELPER` 指定其绝对路径。侧屏专项锁定测试创建的显示器，窗口放置失败就记录失败。普通 FluentRead 回归继续用其技能规定的选屏顺序。
- 用 `--background` 机制启动新 App 实例及独立 profile，通过 CDP 操作页签。检查截图上的活动页签与测试页面一致。不要使用系统输入、`bringToFront` 或日常浏览器 profile。
- 使用 `SIDEFRAME_EXTENSION_DIR` 可验证指定解包的 Chromium 扩展。核对 manifest 版本以及该扩展自己的 service worker。扩展加载、页面操作与真实翻译是不同断言。配合 `SIDEFRAME_TRANSLATION_URL=fixture` 用本地英文页验证翻译、恢复及再翻译，保留 CDP 运行时诊断。正式的 FluentRead 验收继续使用 FluentRead 专项技能。
- 回归结束确认 Sideframe 会话为空。保存 `macos.json`、`playwright.json` 和相关窗口截图。只关闭本轮创建的浏览器或虚拟显示器。Screen Recording 及 Accessibility 权限按本次场景获取。
