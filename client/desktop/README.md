# 接上AI Desktop

基于 CC Switch v4.0.20 的精简派生版。仅提供 Claude Code / Codex 的接入、安装、启动、连接检查、修复、全部恢复、余额和客服。上游提交与原文件摘要见 `upstream.json`，MIT 许可证见 `LICENSE`。

## 开发

需要 Node.js 22+、pnpm 10.12.3、Go 1.26、Rust stable，以及对应平台的 Tauri 2 系统依赖。Linux 开发机需要 GTK 3、WebKit2GTK 4.1、pkg-config；正式包仅面向 Windows 10+、macOS 12+。

```sh
cd client/desktop
pnpm install --frozen-lockfile
pnpm dev
```

`pnpm dev` 自动编译随应用打包的 Go 后台程序。业务操作使用私有管道，前端只能调用状态查询和固定动作；本机 47391 端口只保留网站使用的 `/hello` 探测，不提供操作 API。

共享目录不支持符号链接时，仓库的 `.npmrc` 使用平铺依赖和可执行文件包装脚本；也可把仓库复制到本机文件系统构建。

## 日常验证

在 `client/desktop` 运行 `pnpm verify:quick`。先准备依赖和 Go 模块缓存。完整运行还需要 Bash、Python 3、jq 和 PowerShell，缺少对应工具时部分子用例会跳过。命令使用临时用户目录检查版本、来源、接口、类型、首次接入、安装和恢复、离线发布保护。每个必选 Go 测试都要实际执行通过。脚本不安装依赖、不读真实账户、不签名、不发布。

其中 `pnpm smoke:engine` 启动真实的 Go 引擎和本机回环模拟网关，检查两个助手的配置、模型和恢复。引擎退出后，新进程必须能用各自保存的测试凭据读取目录。Unix 会载入临时 Bash 配置，Windows 隔离环境仅读取临时文件，避免写入真实注册表。另需实机确认从开始菜单、Dock 和新终端打开官方应用后的行为。

## 构建与测试

以下为完整的本地验证步骤，发布前另做原生安装、升级和恢复验收。

```sh
cd client/core && go test ./...
cd ../runtime && go test -race ./...
cd ../app && go test ./...
cd ../desktop
pnpm verify:source
pnpm verify:contract
pnpm test:release
pnpm typecheck
pnpm test
pnpm smoke:engine
pnpm build:renderer
pnpm build:engine
cd src-tauri && cargo fmt --check && cargo test --locked
```

**正式发布会改变所有用户的下载入口。** `.github/workflows/desktop.yml` 的普通分支测试与构建不触发正式发布。推送 `client-v*` 标签或在手动运行时选择 `publish_to_server`，会在打包和签名校验通过后调用 `publish-desktop-r2.yml` 更新生产 R2。单独调用后者也属于发布操作。仅测试时不要创建或推送发布标签、勾选发布选项或运行发布工作流。

四个平台分别验证，Windows ARM64 的运行时测试拆为互补两组。主分支和标签仅在同仓库、同提交、已通过且四份构建产物齐备等条件满足时复用。无法验证来源时重新构建。实机验收必须区分交叉编译、模拟测试和实际安装。

跨架构编译后台程序可明确指定 `node scripts/build-engine.mjs --target aarch64-apple-darwin`；桌面包通过 `CARGO_BUILD_TARGET` 设置同一目标。不要混用其他目标或其他来源的后台程序。

## Windows 安装和权限排查

先确认能否从开始菜单打开原版。新版本安装失败时，保留原来的桌面版、命令行和配置。已能正常使用的客户无需重装。

遇到 `0x80073CF6` 时先看同一次部署的具体事件。如果 `windows.appExecutionAlias` 和 `0x80070005` 同时出现，Windows 在创建命令行别名时拒绝了访问。停止重复下载和提权，优先核对目录权限。只有外层注册失败码时，仍需排查占用、依赖、系统服务或策略。

在 `client/desktop` 运行 `pnpm build:windows-check Jieshang-Windows-Permissions-Check.cmd` 可以生成独立只读工具。让客户在发生故障的 Windows 账户下双击。工具仅输出三个目录的权限概况和最近七天该账号相关的安装错误摘要，无需管理员权限，不上传、不修复。客服只需要这一窗口的结果，不要索取原始日志。

| 输出 | 含义 |
| --- | --- |
| `Profile: user-only` | 用户主目录关闭了权限继承，且仅发现当前账号的一条可继承完全控制规则。 |
| `no-system`、`no-admins`、`no-both` | 分别未找到 SYSTEM、Administrators、两者的直接或继承允许条目。 |
| `entries` | 找到了两项允许条目，仍需结合有效权限及部署事件判断。 |
| `unknown`、`skipped`、`missing` | 无法读取、跳过检查或目录不存在。 |

已核查的 Windows 版本 beta.18 和 beta.21 至 beta.26 在补写或恢复 `.claude.json` 时会尝试改写用户主目录权限。子目录可能[继承这些变更](https://learn.microsoft.com/en-us/windows/win32/secauthz/automatic-propagation-of-inheritable-aces)，直到下次安装或更新 Codex 才暴露问题。已完成 Claude 首次设置时会跳过补写。单独导入 Codex 的复现中没有触发主目录改权。只凭当前权限和安装记录无法确定变更来源。

修订后的客户端只对文件设置权限，不会自动改动已受影响的目录。若问题仍在，交由管理员核对用户主目录、`%LOCALAPPDATA%\Microsoft` 和 `WindowsApps` 的继承来源、组织策略和已有备份。切勿递归重置、接管目录或对所有用户统一授权。

如果提示“未能设置终端路径”，说明系统无法保存供外部终端查找命令的 PATH 设置。已配置的助手仍可从接上AI点“用命令行打开”。如果提示“Windows 未能保存 Codex 的用户设置”或“未能保存 Windows 用户设置”，则需核对当前账号写入用户环境变量的权限。以上两种情况都无需重新下载桌面版。

权限处理好后，单独重试失败的桌面版。对于注册、权限或文件占用错误，客户端在 24 小时内优先复用同一操作已下载的包。重新检查架构、目标版本、文件完整性和包身份，安装时仍由 Windows 验证签名。检查未通过时不会把缓存当成已安装的应用。

## Windows 桌面版启动检查

接上AI 的「检查启动项」和独立工具共用 `client/runtime/repair/registration.ps1`。在 `client/desktop` 目录执行 `pnpm build:windows-repair Jieshang-Windows-Repair.cmd` 可以生成单个文件。命令会拒绝覆盖已有文件。生成工具不会安装或发布客户端。

客户在出现问题的 Windows 账户下双击，首次仅检查。若启动项正常，先尝试打开原版本。只有检查发现异常、用户明确确认、应用已退出并且包身份及位置复查一致，才为当前用户重新注册现有应用。工具不会提升权限、强退、卸载或重置。若 Windows 仍拒绝注册，选 8 查看最近七天的相关错误码，勿收集原始日志。历史记录不能用来判断当前应用是否可用。

`pnpm test:release` 包含成品命令检查。PowerShell 用例在 Windows 使用系统 PowerShell，在其他平台需要 `pwsh`。这些用例使用模拟应用包，实机验收还要验证开始菜单与原有会话能否打开。

## 测试服务

测试服务只支持构建时指定：

```sh
JIESHANGAI_TEST_ORIGIN=http://192.168.116.22:18080 pnpm build
```

该版本在界面中标记为测试版，不能替换正式网站下载文件。运行时的 `JIESHANGAI_ORIGIN`、`JIESHANGAI_WEB` 以及深链参数均不能修改桌面版服务地址。命令行优先使用国内镜像，镜像不可用或缺少目标版本时尝试官方 npm 源。Windows 桌面版优先检查本地安装包和指定主镜像，再从可用的商店直连源、备用镜像和官网中选择下载源。仅在首次安装的直连源均不可用时尝试 winget。

## 升级与恢复

- 新旧客户端共用现有设备 ID、授权文件和 `~/.jieshangai` 配置与备份记录，不接管原版 CC Switch 的数据。
- 新应用接管 `jieshangai://` 协议。本机探测端口被旧版或其他程序占用时，客户端照常工作，只是网页暂时探测不到它，深链接入不受影响。
- “全部恢复设置”同时恢复两个助手的 CLI 和 Claude GUI 接入配置，不卸载 CLI / GUI，不删除研究文件，不作废网页连接；如需停用，请前往网页账户页。
- 有效备份原样恢复。没有备份时只清理本站设置。还原需要覆盖手动修改的配置时，先在 `~/.jieshangai/` 保存 `*.recovery.*` 副本。副本可能含有密钥，请留在本机，不要发给客服。
- 两个助手都改过同一份托管 Skill 时，最后停用的版本保留在 `~/.jieshangai/skills/files/`，先停用的版本留在 `~/.jieshangai/skills/recovery/`。只改过一份时，优先保留改动。
- 断网时保留已配置助手的本机启动入口，发送消息仍需联网。收到明确的停用或权限拒绝后，联网点击「重新检查」。付费测试会在发送前核对助手、付费方、线路和模型，失败时不会自动补发。
- 接上AI 检查更新成功后隔 24 小时再检查，失败时隔 30 分钟重试，用户确认后才安装。更新包验证独立公钥签名和签名内版本。助手沿各自安装来源更新。保留 MIT 许可及上游归属。
- Windows 上，单个助手的注册或权限错误不会让另一个助手跳过微软商店。商店缺失、安装源不可用或探测超时时，两个助手暂时跳过该通道 5 分钟。

## 发布前人工验收

每个目标架构确认：安装与卸载、深链冷启动与重复唤起、WebView2/系统拦截、中文和空格路径、助手安装与终端启动、旧版升级、全部恢复、网页停止设备连接、客服与充值入口。未完成的目标标为待验收，不能宣称正式可用。

## 安装机制

已检测到的应用可以直接接入。检查结果不确定时先重新检查，避免误装。安装任务在卡片中运行，可独立取消，成功的组件不会因另一组件失败而回滚。托管 CLI 自动准备私有 Node.js，并在验证后尝试写入当前用户的终端路径。下载有超时、断点续传、校验和缓存，不无限重试。Windows 当前用户安装包内带完整 WebView2 安装程序；包体增大用于避免终端用户再从海外拉取 WebView2。

四平台离线资源由对应原生 CI 机器准备：`pnpm build:engine` 后运行 `node scripts/prepare-offline.mjs`，再 `pnpm build --config tauri.offline.conf.json`。也可手动触发桌面 CI 并勾选 `offline`。目录必须不存在，失败会清理不完整输出。完整资源包含已验证的两种 CLI 和官方 GUI 安装文件，可能达到数 GB；不包含用户密钥或构建机的系统工具。正常在线包不包含它们。

开启发布签名时，在 CI secrets 配置 `TAURI_SIGNING_PRIVATE_KEY` / `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`，须与应用内公钥对应。CI 会额外输出 `.sig` 和每个架构的 `latest.fragment.json`；合并各架构清单并发布到本站 `/client-dist/updates/stable/latest.json`，包文件按清单路径放置。版本号含 `beta` 也可能进入正式下载入口，发布前请核对目标清单、签名、版本和人工验收结果。

实现与验收边界见 [安装方案](../../docs/CLIENT-INSTALLER-V2.md)。
