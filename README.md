# CheckinPulse

**CheckinPulse** 是一款面向 Windows 10/11 的桌面多账号自动签到程序，使用 Go、Wails v2、Vue 3、TypeScript 和 Naive UI 构建，支持 **WorkBuddy（腾讯 CodeBuddy 国内版）** 与 **Trae（字节 Trae Work 国内版）** 的每日签到与积分查询。

## 下载与使用

从 [GitHub Releases 下载最新版](https://github.com/WhitePaper520/CheckinPulse/releases/latest)。Windows x64 用户可直接运行 CheckinPulse.exe，需要命令行工具时请下载 ZIP 包并解压。运行环境需要 Microsoft Edge WebView2。可用 `Get-FileHash .\CheckinPulse.exe` 对照发布页的 SHA256SUMS.txt。

首次启动后点击「添加账号」，在对应平台的官方页面完成授权。Trae 优先使用手填或服务端绑定的 15～16 位数字设备号。缺少有效绑定时，程序会从当前用户的 TRAE SOLO CN 和 Trae CN 客户端近期 `logs/*/alog.log` 中按账号匹配设备号。若无法唯一匹配，请在账号管理中填写真实设备号。请勿将账号 ID 当成设备号。

协议实现参考了 [yongchangxu/auto-checkin](https://github.com/yongchangxu/auto-checkin)。

## 一期核心特性

- **多账号隔离管理**：支持浏览器一键 OAuth 登录与手动导入 Token / RefreshToken 兜底；账号凭证与状态完全隔离。
- **自动续期与防漏签调度**：
  - 全局定时签到时间（默认 `08:30`）+ 可配置随机延迟（`0~60` 分钟）；
  - 启动 / 休眠唤醒自动补签当天未完成账号；
  - 临时网络错误自动退避重试（授权失效不重试，立即告警）。
- **原生 Windows 系统集成**：
  - `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 免管理员开机自启动（带 `--minimized` 静默进托盘）；
  - 纯 Go Win32 `Shell_NotifyIconW` 系统托盘（左键唤起窗口，右键：显示主窗口 / 立即全部签到 / 打开数据目录 / 退出）；
  - 关闭窗口默认最小化到托盘（可配置），单实例防重复启动。
- **Windows 桌面弹窗通知**：自动签到完成弹出汇总通知，授权失效即时告警；支持在设置中切换「汇总 + 异常 / 仅失败 / 关闭」，Toast 失败时自动回退托盘气泡通知。
- **本地加密存储**：数据存放在 `%LOCALAPPDATA%\CheckinPulse\`。所有 Token/RefreshToken 使用 **Windows DPAPI** 加密存储在 `secrets.dpapi` 中，`config.json` 与 `logs.json` 不含明文 Token 且自动脱敏。
- **同源 CLI**：随包提供 `checkinpulse-cli.exe`，方便命令行调试与排查。

## 二期预留扩展

代码层已预留以下抽象接口，后续可无缝扩展：
- `core.Provider`：WorkBuddy 成长中心任务（Buddy 旅行礼物、开盲盒、断登补签等）。
- `core.Notifier`：企业微信、PushPlus、Server酱、Bark 等外部推送渠道。

## 目录结构

```text
CheckinPulse/
├── scripts/
│   ├── build-desktop.ps1       # 前端构建、Windows 资源、Go 测试与打包
│   └── release.ps1             # 本地发布包、双远端同步与版本发布
└── src/
    ├── Frontend/               # Vue 3 + TypeScript + Vite + Naive UI
    └── Go/
        ├── internal/
        │   ├── core/           # 模型、DPAPI、原子存储、调度器、业务服务
        │   ├── workbuddy/      # WorkBuddy 协议实现与单测
        │   └── trae/           # Trae 协议实现与单测
        └── cmd/
            ├── checkinpulse/   # Wails v2 桌面端（托盘、自启、Toast）
            └── checkinpulse-cli/ # 同源 CLI
```

## 本机构建与验证

### 环境要求

- Windows 10 / 11（x64）
- Microsoft Edge WebView2 Runtime（Win11 默认自带）
- Go 1.26+
- Node.js 24+ 与 npm
- PowerShell 7（`pwsh`）

### 运行单元测试与构建

```powershell
# 从项目根目录运行，执行前端类型检查、构建和 Go 测试，生成 EXE、ZIP、SHA256SUMS.txt
pwsh -NoProfile -File .\scripts\release.ps1 -Version 0.1.0
```

输出目录为 `releases/v0.1.0/`。构建脚本会从 `src/Frontend/public/mark.svg` 生成 10 种尺寸的图标，嵌入桌面端与 CLI 的 Windows 资源。

### 维护者同步与发布

使用 HTTPS 配置两个 Git 远端，`origin` 指向个人 Forgejo 仓库，`github` 指向 GitHub 仓库，地址以 `.git` 结尾。通过 Git 凭据管理器登录，需有推送代码和管理版本的权限。发布前在 main 分支提交改动，确认所有待同步代码均可公开。

```powershell
# 只同步 main 到两个远端
pwsh -NoProfile -File .\scripts\release.ps1 -SyncOnly

# 构建并测试，推送 main 与新标签，向两边的 Releases 上传同一份文件
pwsh -NoProfile -File .\scripts\release.ps1 -Version 0.1.1 -Publish
```

两个远端顺序更新。上传中断后可在同一提交重新执行原命令，保留本地 `releases` 目录可复用原包。日常 `git push origin main` 仅更新个人仓库。

### CLI 用法

```powershell
.\checkinpulse-cli.exe status
.\checkinpulse-cli.exe login --platform workbuddy --label 主力号
.\checkinpulse-cli.exe login --platform trae --label Trae主力 --device-id 1234567890123456
.\checkinpulse-cli.exe checkin
.\checkinpulse-cli.exe checkin --account <账号ID>
```

## 安全与免责声明

- 登录令牌保存在本机 `%LOCALAPPDATA%\CheckinPulse\secrets.dpapi`，使用当前 Windows 用户的 DPAPI 加密。登录、续期、签到及查询积分时会向对应平台发送必要的认证信息。请勿公开本地数据目录。
- 本项目使用非官方接口实现自动签到，接口随时可能变动，请自行评估平台服务条款风险后使用。
