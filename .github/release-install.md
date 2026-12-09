## 一键安装或升级

**Linux / macOS**

```sh
curl -fsSL @RELEASE_BASE@/releases/latest/download/aivemem-install.sh | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri '@RELEASE_BASE@/releases/latest/download/aivemem-install.ps1').RawContentStream.ToArray())))
```

首次安装后运行 `aivemem serve` 启动服务。升级时重复运行同一条安装命令。已启动的服务在下次重启时加载新版本。 [安装与升级指南](@RELEASE_BASE@/blob/@RELEASE_TAG@/docs/releases.md)
