# 一键安装与升级

用运行 AiveMemory 的普通用户执行对应命令。正式版和主分支预发行版各有一条固定命令，重复运行同一条命令即可升级。 [GitHub Releases](https://github.com/aidreamwin/AiveMemory/releases)

| 渠道 | 下载路径 | 说明 |
| --- | --- | --- |
| 正式版（默认） | `releases/latest/download/` | 最新正式发行版 |
| 主分支预发行版 | `releases/download/latest/` | `main` 最新通过 CI 的构建 |

**Linux / macOS**

正式版：
```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.sh' | sh
```

主分支预发行版：
```sh
curl -fsSL 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.sh' | sh
```

**Windows PowerShell**

正式版：
```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/latest/download/aivemem-install.ps1').RawContentStream.ToArray())))
```

主分支预发行版：
```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/aidreamwin/AiveMemory/releases/download/latest/aivemem-install.ps1').RawContentStream.ToArray())))
```

安装器自动识别 AMD64 或 ARM64，下载该平台的安装包和 SHA-256 校验文件，验证后二进制会放到固定位置。首次安装会初始化配置和本地管理员凭据。

| 系统 | 默认命令位置 |
| --- | --- |
| Linux 和 macOS | `~/.local/bin/aivemem` |
| Windows | `%LOCALAPPDATA%\AiveMemory\bin\aivemem.exe` |

Windows 会把命令目录加入用户 PATH。Linux 和 macOS 若需更新 PATH，终端会显示对应命令。运行 `aivemem serve` 启动服务，另开终端可运行 `aivemem status`。

## 升级

正式版再次运行正式版命令，主分支预发行版再次运行预发行版命令。也可以直接运行另一条渠道的命令切换版本。以原安装用户执行。替换不同版本前会为已有数据库生成 SQLite 快照和校验清单，配置、凭据和数据库继续使用原位置。运行中的服务继续处理现有请求，由原启动方式重启后加载新版本。

Linux 和 macOS 默认将快照保存在 `~/.local/share/aivemem/backups`。Windows 的默认路径是 `%LOCALAPPDATA%\AiveMemory\bin\backups`。

手动配置的数据目录如果使用相对路径，从原服务的工作目录运行安装器，或用 `AIVEMEM_DATA_DIR` 指定实际数据目录。可用 `AIVEMEM_VERSION` 固定到已发布的正式版本，例如 `v1.3.1`。主分支预发行版始终跟随 `latest` 的最新构建。可用 `AIVEMEM_INSTALL_DIR` 指定命令安装目录。

## 手动安装与源码构建

每个发行版提供 Windows、macOS、Linux 的 AMD64 与 ARM64 安装包。Windows 使用 ZIP，macOS 和 Linux 使用 tar.gz。安装包包含可执行程序、配置示例、文档、MIT 许可证及第三方声明。

解压前核对安装包的 SHA-256。Linux 可用 `sha256sum -c`，macOS 可用 `shasum -a 256 -c`，Windows 可用 `Get-FileHash -Algorithm SHA256` 与下载的校验文件比较。解压后可将二进制加入 PATH，再运行 `aivemem init --if-needed`。

也可以使用 Go 1.25 或更新版本自行构建。

```sh
CGO_ENABLED=0 go build -trimpath -tags=nomsgpack -o aivemem ./cmd/aivemem
```

## 发布

推送到 `main` 后，六个原生环境均通过测试才会更新预发行版 `latest`。该 Release 使用滚动标签，安装包和安装脚本随每次构建覆盖；它标记为 Pre-release 且不参与 GitHub 的 Latest，正式版命令始终指向最新正式发行版。安装包保留当前和上一次构建的版本，供正在执行的安装使用。

发布正式版时，推送与 [默认构建版本](../internal/buildinfo/version.go) 一致的标签，例如 `v1.3.1`。正式版使用带版本号的固定安装包。两类 Release 均提供六个预编译安装包、校验文件、两个安装脚本和一键安装命令。 [工作流](../.github/workflows/go.yml)

本地可用 `scripts/build-release.ps1` 交叉构建，再在对应平台用 `scripts/package-release.ps1` 复现发行包。 [备份与恢复](../README.md#运维与交付)
