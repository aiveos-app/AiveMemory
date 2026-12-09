## 一键安装或升级

@CHANNEL_LABEL@ · 版本 `@RELEASE_VERSION@` · 提交 [`@RELEASE_COMMIT_SHORT@`](@RELEASE_BASE@/commit/@RELEASE_COMMIT@)

**Linux / macOS**

```sh
curl -fsSL '@INSTALL_BASE@/aivemem-install.sh' | sh
```

**Windows 管理员 PowerShell**

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri '@INSTALL_BASE@/aivemem-install.ps1').RawContentStream.ToArray())))
```

安装器会启动服务并注册开机自启。升级时重跑同一条命令。 [安装与升级指南](@RELEASE_BASE@/blob/@RELEASE_TAG@/docs/releases.md)
