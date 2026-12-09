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

安装器会启动服务并启用开机自启。Windows 请使用安装账户的管理员 PowerShell。升级时重复运行同一条命令，安装器会重启它管理的服务。 [安装与升级指南](@RELEASE_BASE@/blob/@RELEASE_TAG@/docs/releases.md)
