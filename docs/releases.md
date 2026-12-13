# 一键安装与升级

## 安装

主分支预发行版跟随 `main` 最新通过 CI 的构建。 [正式版安装](../README.md#快速开始)

**Linux / macOS**

```sh
curl -fsSL 'https://github.com/aiveos-app/AiveMemory/releases/download/latest/aivemem-install.sh' | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aiveos-app/AiveMemory/releases/download/latest/aivemem-install.ps1').RawContentStream.ToArray())))
```

用运行服务的账户安装。若已在终端启动 `aivemem serve`，先停止该进程。安装器匹配 AMD64 或 ARM64，校验 SHA-256，初始化配置和管理员凭据，启动服务并注册开机自启。

| 系统 | 默认程序位置 | 开机自启 | 默认备份目录 |
| --- | --- | --- | --- |
| Linux | `~/.local/bin/aivemem` | systemd 用户服务 `aivemem.service`，通过 `loginctl` 启用开机启动用户管理器，必要时调用 `sudo` | `~/.local/share/aivemem/backups` |
| macOS | `~/.local/bin/aivemem` | 通过 `sudo` 注册 LaunchDaemon，以安装账户运行服务 | `~/.local/share/aivemem/backups` |
| Windows | `%LOCALAPPDATA%\AiveMemory\bin\aivemem.exe` | 用安装账户打开管理员 PowerShell，注册该账户的计划任务 | `%LOCALAPPDATA%\AiveMemory\bin\backups` |

Windows 安装器将程序目录加入用户 PATH。Linux 和 macOS 可按终端提示更新 PATH。用 `aivemem status` 检查服务。

Linux 和 macOS 的默认安装目录不可写时，从可写目录运行安装命令。程序、配置和备份默认放在当前目录的 `bin/`、`config.toml` 和 `backups/`，下次从同一目录升级。安装器会打印手动启动命令。

也可用 `AIVEMEM_INSTALL_DIR`、`AIVEMEM_CONFIG` 和 `AIVEMEM_BACKUP_DIR` 指定路径。容器或已有服务管理器的环境可用 `AIVEMEM_NO_AUTOSTART=1` 跳过自启配置。

## 配置

运行 `aivemem configure` 打开配置菜单，也可以继续直接编辑 TOML。菜单提供 LLM、Embedding、重排、服务与学习设置，高级设置可逐项编辑其余 TOML 字段。

已部署在 NAS 上时，以运行服务的账户在安装目录执行 `./bin/aivemem configure llm --config ./config.toml`。按提示填写自己的 OpenAI 兼容接口地址、模型名和 API Key。向导把密钥保存到私有文件，`config.toml` 记录 `api_key_file` 路径。可运行 `./bin/aivemem configure check --config ./config.toml` 测试模型，保存后重启现有服务。

手动配置可在模型节中设置 `api_key_file`，相对路径以 TOML 文件所在目录为基准。若同时设置 `api_key_env`，服务优先读取该环境变量。

## 局域网访问

在配置文件已有的 `[server]` 节设置 `listen = "0.0.0.0:24810"` 后重启服务，或手动运行 `aivemem serve --listen 0.0.0.0:24810`。从局域网设备访问 `http://<设备 IP>:24810/healthz` 检查连通性。 [客户端接入](external-clients.md)

## 升级

以原安装用户重跑安装命令。换用另一渠道的命令可切换渠道，设置 `AIVEMEM_VERSION=v1.3.1` 可固定到已发布的版本。更换版本前，安装器为已有数据库生成 SQLite 快照和校验清单，随后重启由它管理的服务。 [备份与恢复](../README.md#运维)

安装器将当前目录设为服务的工作目录。使用相对数据路径时，从原工作目录升级，或用 `AIVEMEM_DATA_DIR` 指定绝对路径。升级时沿用原安装的路径和 `AIVEMEM_LISTEN`。

## 手动安装与源码构建

Windows 安装包为 ZIP，Linux 和 macOS 为 tar.gz。解压前核对 SHA-256。Linux 用 `sha256sum -c`，macOS 用 `shasum -a 256 -c`，Windows 用 `Get-FileHash -Algorithm SHA256`。解压后将程序加入 PATH，运行 `aivemem init --if-needed` 和 `aivemem serve`。 [GitHub Releases](https://github.com/aiveos-app/AiveMemory/releases)

[从源码构建](../README.md#开发)

## 发布

推送 `main` 后，构建矩阵通过验证才会更新滚动预发行版 `latest`。安装脚本指向本次构建。发布页仅保留本次和上一次构建的安装包及校验文件。GitHub 的 Latest 指向最新正式发行版。

每次修改同步更新构建版本，默认递增补丁版本。推送与构建版本一致的版本标签可发布正式版，例如 `v1.3.4`。两个渠道均为构建矩阵中的平台提供安装包和校验文件，并附带安装脚本。 [构建版本](../internal/buildinfo/version.go) · [发布工作流](../.github/workflows/go.yml)

本地用 `scripts/build-release.ps1` 交叉构建，再在对应平台用 `scripts/package-release.ps1` 打包。
