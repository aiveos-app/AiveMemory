# 一键安装与升级

## 安装

主分支预发行版跟随 `main` 最新通过 CI 的构建。 [正式版安装](../README.md#快速开始)

**Linux / macOS**

```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.sh' | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.ps1').RawContentStream.ToArray())))
```

用运行服务的账户安装。若已在终端启动 `aivemem serve`，先停止该进程。安装器匹配 AMD64 或 ARM64，校验 SHA-256，初始化配置和管理员凭据，启动服务并注册开机自启。

| 系统 | 默认程序位置 | 开机自启 | 默认备份目录 |
| --- | --- | --- | --- |
| Linux | `~/.local/bin/aivemem` | systemd 用户服务 `aivemem.service`，通过 `loginctl` 启用开机启动用户管理器，必要时调用 `sudo` | `~/.local/share/aivemem/backups` |
| macOS | `~/.local/bin/aivemem` | 通过 `sudo` 注册 LaunchDaemon，以安装账户运行服务 | `~/.local/share/aivemem/backups` |
| Windows | `%LOCALAPPDATA%\AiveMemory\bin\aivemem.exe` | 用安装账户打开管理员 PowerShell，注册该账户的计划任务 | `%LOCALAPPDATA%\AiveMemory\bin\backups` |

Windows 安装器将程序目录加入用户 PATH。Linux 和 macOS 可按终端提示更新 PATH。用 `aivemem status` 检查服务。

容器、无 systemd 的 NAS 或已有服务管理器可设置 `AIVEMEM_NO_AUTOSTART=1` 跳过自启配置。若 `$HOME` 不可写，在管道右侧的 `sh` 前设置 `AIVEMEM_INSTALL_DIR`、`AIVEMEM_CONFIG` 和 `AIVEMEM_BACKUP_DIR`，使用可写卷中的绝对路径。手动启动用 `aivemem serve`，自定义配置路径用 `--config`。

## 局域网访问

在配置文件已有的 `[server]` 节设置 `listen = "0.0.0.0:24810"` 后重启服务，或手动运行 `aivemem serve --listen 0.0.0.0:24810`。从局域网设备访问 `http://<设备 IP>:24810/healthz` 检查连通性。 [客户端接入](external-clients.md)

## 升级

以原安装用户重跑安装命令。换用另一渠道的命令可切换渠道，设置 `AIVEMEM_VERSION=v1.3.1` 可固定到已发布的版本。更换版本前，安装器为已有数据库生成 SQLite 快照和校验清单，随后重启由它管理的服务。 [备份与恢复](../README.md#运维)

安装器将当前目录设为服务的工作目录。使用相对数据路径时，从原工作目录升级，或用 `AIVEMEM_DATA_DIR` 指定绝对路径。升级时沿用原安装的路径和 `AIVEMEM_LISTEN`。模型 API 密钥放在系统服务的运行环境中。

## 手动安装与源码构建

Windows 安装包为 ZIP，Linux 和 macOS 为 tar.gz。解压前核对 SHA-256。Linux 用 `sha256sum -c`，macOS 用 `shasum -a 256 -c`，Windows 用 `Get-FileHash -Algorithm SHA256`。解压后将程序加入 PATH，运行 `aivemem init --if-needed` 和 `aivemem serve`。 [GitHub Releases](https://github.com/aidreamwin/AiveMemory/releases)

[从源码构建](../README.md#开发)

## 发布

推送 `main` 后，六个原生环境通过测试才会更新滚动预发行版 `latest`。安装脚本随构建更新，安装包保留当前和上一次构建，供正在安装的客户端使用。GitHub 的 Latest 指向最新正式发行版。

推送与默认构建版本一致的版本标签发布正式版，例如 `v1.3.1`。两个渠道均提供六个平台的安装包、校验文件和两个安装脚本。 [构建版本](../internal/buildinfo/version.go) · [发布工作流](../.github/workflows/go.yml)

本地用 `scripts/build-release.ps1` 交叉构建，再在对应平台用 `scripts/package-release.ps1` 打包。
