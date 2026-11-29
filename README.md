# 接上AI Desktop (`jieshangswitch`)

接上AI 桌面端客户端（Claude Code / Codex 一键配置、多线路切换与模型目录同步）的公开构建与测试镜像仓库。

- 桌面端源码：`client/desktop`
- 共享运行时与配置引擎：`client/runtime`、`client/core`
- 安装脚本基线：`install/sh`、`install/ps1`
- 自动化构建与跨平台冒烟测试：`.github/workflows/desktop.yml`
- 官方桌面端镜像同步与核验：`.github/workflows/sync-gui-mirrors.yml`、`scripts/sync-gui-mirrors.mjs`
