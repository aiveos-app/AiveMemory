# Claude Code 自动接入

每个工作区可以单独开启自动接入。需要本机运行 AiveMemory，并使用支持命令参数数组的 Claude Code。Windows 上已用 Claude Code 2.1.330 验证。 [Claude Code Hook 文档](https://code.claude.com/docs/en/hooks#exec-form-and-shell-form)

## 连接项目

先启动内核，然后到要连接的 Claude Code 项目目录运行以下命令。把 token 文件放在项目目录之外，并使用一个新文件名。

```sh
aivemem project create --id my-project --name "My Project"
aivemem credential issue --project my-project --name claude-code --capabilities memory:read,memory:write --output /path/to/claude-code.token
aivemem connect claude-code --project my-project --token-file /path/to/claude-code.token
```

已有项目可以直接签发新凭据。使用非默认服务地址时，在连接命令中加 `--url`。默认工作目录是当前目录，也可以用 `--workspace` 指定。

连接命令更新项目的 `.claude/settings.local.json`。凭据文件由本机用户保管，设置中记录文件路径和凭据指纹。共享工作区时，将本机设置文件留在 Git 忽略范围内。 [Claude Code 项目设置](https://code.claude.com/docs/en/settings#keep-personal-settings-out-of-a-repository)

## 验证采集和召回

1. 在工作区开启 Claude Code，发送 `更正：发布前先验证签名清单。`。英文可以用 `Correction:`。
2. 回合完成后，AiveMemory 会收到一条附有 Claude Code 会话和提示引用的待审核经验。查看待审核项后，用管理员身份审核。
3. 开启一个新会话，发送与发布或签名清单有关的任务。首条任务可收到已审核且相关的经验及其版本。

首条任务通过 `UserPromptSubmit` 进行一次短时检索，`Stop` 处理当前提示的显式更正。候选内容仅取更正后的单行文字，敏感值会被过滤。Hook 使用事件提供的标识和路径判断项目边界。服务离线或请求超时，Claude Code 继续处理任务。

## 关闭或更换凭据

```sh
aivemem connect claude-code --remove
```

该命令移除此工作区的 AiveMemory Hook。凭据仍可由管理员通过 `aivemem credential revoke` 单独撤销。轮换凭据后，用新文件重新运行连接命令。
