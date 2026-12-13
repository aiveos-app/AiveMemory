# 经验学习与 Skill 的上游参考

版本号记录查阅时的工作树或远程 HEAD。AiveMemory 使用自己的 Go 实现、SQLite 事务、提示词、测试数据和执行框架，运行时用 YAML v3 校验 Agent Skills 元数据。

| 项目及版本 | 采用的设计 |
| --- | --- |
| AgentMemory `041527b4c6dc5b601656f626b4670152c1dd8e72`（Apache-2.0） | 从消息中逐句识别可复用指示，分别管理 Lesson 和 Reflection。Reflection 只引用提供给提炼器的来源，提交前复核修订号。 [reflection-evidence.md](https://github.com/rohitg00/agentmemory/blob/041527b4c6dc5b601656f626b4670152c1dd8e72/docs/reflection-evidence.md) · [lessons.ts](https://github.com/rohitg00/agentmemory/blob/041527b4c6dc5b601656f626b4670152c1dd8e72/src/functions/lessons.ts) · [MCP 契约](https://github.com/rohitg00/agentmemory/blob/041527b4c6dc5b601656f626b4670152c1dd8e72/plugin/skills/agentmemory-mcp-tools/REFERENCE.md) |
| ECC `4adeee6732a12d1540f49a4d50a38ce8c97f9a53`（MIT） | 按项目积累重复行为的独立证据，逐步提高置信度。内核以三次独立支持作为工作习惯和修改后测试流程的默认生效门槛，Skill 发布仍需审核。 [continuous-learning-v2](https://github.com/affaan-m/ECC/blob/4adeee6732a12d1540f49a4d50a38ce8c97f9a53/skills/continuous-learning-v2/SKILL.md) |
| MemSearch `6ef243fef79ab4c6c750219e9d996e2a7bd9c2c5`（MIT） | 从已验证的程序性记忆延迟生成候选，支持发现重复流程和显式选择单条经验。 [Skills from Memory](https://github.com/zilliztech/memsearch/blob/6ef243fef79ab4c6c750219e9d996e2a7bd9c2c5/docs/home/skills-from-memory.md) |
| SkillHone `773d54d11aaa6c00d45720e2e501b6d8bfa8f590`（MIT） | 保存完整 Skill 快照、差异、测试结果和审查历史，按内容摘要关联评估和批准。 [README](https://github.com/Tencent/SkillHone/blob/773d54d11aaa6c00d45720e2e501b6d8bfa8f590/README.md) · [论文第四版](https://arxiv.org/abs/2606.08671v4) |
| Agent Skills `83021e2be457a9b6679148719c1f6074f0ad975e` | `SKILL.md` 使用 YAML frontmatter、Markdown 和相对资源路径，校验元数据、文件边界和资源存在性。 [格式规范](https://agentskills.io/specification) |
| Tigerless Agent Memory `2648ba02d3c0364f9787f0e8fb49f69f47d2e3f7` | 独立后台维护和渐进式读取。 [README](https://github.com/tigerless-labs/agent-memory) |
| Self-Improvement `6866b6dec2b41772adb9ccc28fa6211f91cd2246` | 区分纠正、失败和待验证经验，按这些信号及其来源安排提炼。 [仓库说明](https://github.com/pskoett/pskoett-ai-skills) |
| Claudeception `62dbb91d1183a866b5cf40079265c825b2695843` | 按可复用性、环境约束和真实证据生成 Skill 候选。 [仓库说明](https://github.com/blader/Claudeception) |
| Compound Engineering `ae7c28d916447db080e7ad173e8a5778ac4eb39a` | 将解决办法、验证环境和已知限制保存在可更新的资料中。 [仓库说明](https://github.com/EveryInc/compound-engineering-plugin) |
| OpenClaw `b383cda9100d2c6e279e076047c2d1748b75851a` | 有限范围的后台整合和来源门槛。AiveMemory 先标记逻辑冲突和寿命状态，再将模型归纳保留为候选。 [Dreaming](https://docs.openclaw.ai/concepts/memory#dreaming) |

`go test -cover ./internal/engine` 覆盖重复投递、租约恢复、来源校验、作用域、过期维护、Skill 测试与批准、发布回滚及源记录删除。模型测试用本地存根控制输出和证据，外部模型效果在实际端点和数据集上单独评估。
