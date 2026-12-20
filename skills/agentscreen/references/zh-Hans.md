# AgentScreen 使用指南（简体中文）

AgentScreen 是面向 **Playwright、浏览器扩展（MV3 / popup / sidePanel）与原生桌面应用** 的瞬态、不抢焦点虚拟显示器与证据底座。页面点击和 DOM/控件操作请配合 `playwright-cli`、CDP、`chrome-devtools-mcp`、`cua-driver` 或 `agent-desktop` 使用。

## 安全边界

- 虚拟显示器**不是**安全沙箱（同一操作系统用户共享文件系统、钥匙串与剪贴板）。
- 不得静默抢占真实鼠标/键盘；需要真实输入时必须先申请有时限的 `input_lease`（10–600 秒）并经用户明确同意。
- 自动化扩展测试务必使用独立临时 `--user-data-dir`，避免污染默认 Chrome 配置。
- 品牌版 Chrome 137+ 已移除 `--load-extension`（142 移除覆盖开关），请使用 Chrome for Testing / Chromium 或 BiDi 管道加载扩展。

## 推荐流程

1. 先执行 `agentscreen doctor --json`（或 MCP 工具 `agentscreen_doctor`）探测能力。
2. **Linux 无头隔离测试**：`agentscreen run --size 1920x1080 --ttl 900 --lease-file ./lease.json -- <命令>`；租约内调用 `agentscreen screenshot --output ./evidence/frame.png --json`（纯 Go `0600` MIT-SHM，无需 ImageMagick），并校验 `nonUniformPixels`。
3. **macOS 独立屏测试**：`create` 创建带 TTL 的显示器 → `screenshot` 落盘证据 → 结束后务必 `close`。
4. **Windows 实验性 x64**：先 `list --json`，仅面向非主扩展虚拟输出操作；ARM64 暂不支持整屏抓取。

## 退出码

`0` 成功 · `1` 运行错误 · `2` 参数错误 · `3` 权限/租约拒绝 · `4` 冲突/超额 · `5` 未找到/不支持 · `124` 超时 · `130` `SIGINT` · `143` `SIGTERM`
