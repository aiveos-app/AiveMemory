# Claude Code 自动接入

在运行 AiveMemory 的机器上按工作区启用 Hook。Claude Code 需支持命令参数数组，Windows 已验证 2.1.330。 [Claude Code Hook 文档](https://code.claude.com/docs/en/hooks#exec-form-and-shell-form)

## 连接项目

在 Claude Code 项目目录运行命令，令牌文件使用项目外的新路径。已有项目可直接签发凭据。

```sh
aivemem project create --id my-project --name "My Project"
aivemem credential issue --project my-project --name claude-code --capabilities memory:read,memory:write --output /path/to/claude-code.token
aivemem connect claude-code --project my-project --token-file /path/to/claude-code.token
```

用 `--url` 指定服务地址，`--workspace` 可覆盖默认的当前目录。

连接命令将令牌路径和指纹写入项目的 `.claude/settings.local.json`。共享仓库时，将此本机设置文件留在 Git 忽略范围内。 [Claude Code 项目设置](https://code.claude.com/docs/en/settings#keep-personal-settings-out-of-a-repository)

## 验证采集和召回

1. 在工作区打开 Claude Code，发送 `更正：发布前先验证签名清单。`，英文前缀可用 `Correction:`。
2. 回合完成后，用管理员身份审核带有会话和提示引用的候选经验。
3. 新开会话并发送与发布或签名清单有关的任务，检查首条任务是否收到已审核的经验及版本。

`UserPromptSubmit` 为首条任务进行一次短时检索。`Stop` 提取当前提示中的单行显式更正，过滤敏感值。Hook 根据事件标识和路径判断项目边界。服务离线或超时，Claude Code 继续处理任务。

## 关闭或更换凭据

```sh
aivemem connect claude-code --remove
```

此命令移除当前工作区的 Hook。管理员用 `aivemem credential revoke` 单独撤销凭据。更换凭据时用新文件重新连接。
