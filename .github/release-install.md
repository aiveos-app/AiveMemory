## 一键安装或升级

@CHANNEL_LABEL@ · 版本 `@RELEASE_VERSION@` · 提交 [`@RELEASE_COMMIT_SHORT@`](@RELEASE_BASE@/commit/@RELEASE_COMMIT@)

**Linux / macOS**

```sh
curl -fsSL '@INSTALL_BASE@/aivemem-install.sh' | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri '@INSTALL_BASE@/aivemem-install.ps1').RawContentStream.ToArray())))
```

首次安装后运行 `aivemem serve` 启动服务。升级时重复运行同一条命令；已启动的服务在下次重启时加载新版本。 [安装与升级指南](@RELEASE_BASE@/blob/@RELEASE_TAG@/docs/releases.md)
