# WorkBuddy 与 Trae 多账号自动签到工具 · CheckinPulse

在 Windows 10/11 上为 **WorkBuddy（CodeBuddy 国内版）和 Trae 国内版** 每日自动签到，集中查看多个账号的签到结果、剩余积分和授权状态。支持开机自启、系统托盘、唤醒补签和桌面通知。

**[下载最新版 EXE](https://github.com/WhitePaper520/workbuddy-trae-auto-checkin/releases/latest/download/CheckinPulse.exe)** · [完整包与校验文件](https://github.com/WhitePaper520/workbuddy-trae-auto-checkin/releases/latest) · [构建状态](https://github.com/WhitePaper520/workbuddy-trae-auto-checkin/actions/workflows/release.yml)

## 开始使用

1. 在 Windows x64 上运行 `CheckinPulse.exe`。需要 Microsoft Edge WebView2 Runtime。若还需要命令行工具，下载 Release 中的 ZIP 并解压。
2. 点击「添加账号」，选择 WorkBuddy 或 Trae，在平台官方页面完成授权。也可手动导入登录令牌。
3. 点击「立即全部签到」，查看各账号的结果和积分。可以在「签到日志」中查看失败原因。
4. 在「设置」调整签到时间、随机延迟、开机自启和通知方式。关闭主窗口默认保留托盘进程，右键托盘图标可退出。

默认签到时间为每天 08:30，随机延迟默认上限为 15 分钟。程序需要在本机运行且能联网。开启补签后，启动或休眠唤醒时会检查当天未完成的账号。临时网络错误会自动重试，授权失效时请重新登录。

### Trae 设备号

优先采用手填或服务端绑定的 15～16 位数字设备号。缺少有效绑定时，程序会在当前 Windows 用户的 TRAE SOLO CN 和 Trae CN 客户端近期 `logs/*/alog.log` 中按账号匹配设备号。无法唯一匹配时，请在账号管理中填写真实设备号。账号 ID 不能代替设备号。

### 数据与隐私

账号配置、签到日志和凭证保存在 `%LOCALAPPDATA%\CheckinPulse\`。登录令牌使用当前 Windows 用户的 DPAPI 加密，保存在 `secrets.dpapi`。登录、续期、签到和查询积分会向对应平台发送必要的认证信息。请勿上传本地数据目录或含账号信息的截图。

这是非官方客户端，平台接口和规则可能变化。请自行确认平台条款允许你的使用方式。协议实现参考了 [yongchangxu/auto-checkin](https://github.com/yongchangxu/auto-checkin)。

## 命令行

在解压目录中运行以下命令。桌面端与 CLI 共用本机数据，操作同一账号时请避免并发写入。

```powershell
.\checkinpulse-cli.exe status
.\checkinpulse-cli.exe login --platform workbuddy --label 主力号
.\checkinpulse-cli.exe login --platform trae --label Trae主力
.\checkinpulse-cli.exe checkin
```

## 本机构建

项目使用 Go、Wails v2、Vue 3、TypeScript 和 Naive UI。在 Windows x64 上安装 Go 1.26 或更高版本、Node.js 24、npm 和 PowerShell 7，在仓库根目录运行

```powershell
pwsh -NoProfile -File .\scripts\release.ps1 -Version 0.1.1
```

脚本执行前端类型检查、资源生成和 Go 单元测试，生成桌面端、包含 CLI 的 ZIP 包及 SHA-256 校验文件。输出位于 `releases/v0.1.1/`。可使用 `Get-FileHash .\CheckinPulse.exe` 核对下载文件。

## 维护者发布流程

本项目以 Forgejo 的 `origin` 为主仓库。服务端推送镜像会将提交和标签同步到公开的 GitHub 仓库。**推送前请确认所有分支、标签和历史记录都可公开。** 请在主仓库合并改动，避免直接向镜像推送。

```powershell
# 同步日常提交
git push origin main

# 发布新版本。将示例版本号换成尚未使用的版本号
git tag v0.1.2
git push origin v0.1.2
```

也可以在干净的 main 分支上执行 `pwsh -File .\scripts\release.ps1 -Version 0.1.2 -Publish`，一次推送分支和标签。该命令只推送到主仓库。自行克隆的仓库需另行配置服务端镜像。

GitHub 收到 `v主版本.次版本.修订号` 标签后，[Windows Release 工作流](.github/workflows/release.yml) 自动测试、编译并发布到 GitHub Releases。`v0.1.2-beta.1` 这类带后缀的标签会发布为预发行版。普通分支推送不会生成发布包。
