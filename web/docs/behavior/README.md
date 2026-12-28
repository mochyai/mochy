# 功能行为约定

这里记录每个功能已经定下的行为：现在怎样、为什么这样、踩过什么坑、代码在哪、哪些测试守着它。改某个功能前先读对应那篇，改完仍要让这里的每一条成立；要改其中某条，先确认它是不是产品决定（见 [AGENTS.md](../../AGENTS.md) 红线第 6 条）。

| 篇 | 管什么 |
|---|---|
| [chat-labels.md](chat-labels.md) | 时间标签、AI 署名、连续执行与重新唤醒、工具合并边界。 |
| [streaming.md](streaming.md) | 一轮回复怎样上屏：显示排队器、打字机与光标、停顿三点、断线续流、补发保持、入场不重播。 |
| [scroll.md](scroll.md) | 消息列表滚动：贴底只认真实输入、回到底部按钮、虚拟化与读者上方的尺寸变化。 |
| [composer.md](composer.md) | 输入框：发送、iOS 键盘、图片附件、模型药丸与选择记忆、发送受阻、渠道提示、窄屏工具栏。 |
| [navigation.md](navigation.md) | 路由与返回：应用内返回与系统手势、全屏覆盖层的历史记录、冷启动恢复、鉴权初始化、Service Worker 自救。 |
| [conversation-tree.md](conversation-tree.md) | 会话树：历史拆行、分支分页器、编辑/重试/Fork、会话地图、消息菜单、压缩分割线。 |
| [tools-and-thinking.md](tools-and-thinking.md) | 工具卡的状态、失败、展开收起和结果解读，子 Agent 与后台任务卡，思考标题，系统提示药丸。 |
| [runs.md](runs.md) | 一轮运行的生命周期：运行状态、停止、报错保留与继续、断线、Agent 符号、提问卡、运行中发送、体验录制、系统通知。 |
| [sessions.md](sessions.md) | 会话列表的数据、缓存与推送流，未读与"刚结束"，侧栏三态与手机底部导航，会话面板。 |
| [settings.md](settings.md) | 设置页：分区下钻、保存与离开、渠道、模型、Agent 与思考档位梯、网页搜索、设备。 |

## 相邻文档

- 视觉 token 与组件规则：[../design-system.md](../design-system.md)
- 动效原则与已定编排（时长、曲线都在那里）：[../motion.md](../motion.md)
- 测试分层与门禁：[../verification.md](../verification.md)
- 浏览器与平台的怪癖：[../knowledge/README.md](../knowledge/README.md)
- 设计说明：[../design/run-stop.md](../design/run-stop.md)、[../design/stream-display-sequencing.md](../design/stream-display-sequencing.md)、[../design/conversation-map-prototype.md](../design/conversation-map-prototype.md)（原型记录，和代码不一致时以代码为准）

## 每条的格式

- 行为：一句话，具体、可验证。
- 为什么：不这样会怎样。平台原因链接到 `docs/knowledge/`。
- 代码：仓库相对路径加符号名。
- 测试：测试文件加用例名；没有就写"无测试"。
- 暂缓：已知没做或暂缓的部分（如有）。

标了“待核实”的内容尚未在真机或独立环境复测，用它下结论之前先验证。每篇开头的“依赖的后端行为”写的是前端对后端的假设，现在统一以后端各上下文 `internal/*/httpapi` 的实现、测试与共享契约样本为准。

## 维护

- 改动了某条约定涉及的代码或测试（改名、移动、删除），同一个改动里同步更新这里。
- 只写代码里现在成立的行为。被推翻的约定直接删掉，不留"已过时"条目。
- 一条约定只写在一篇里，别处用链接引用。
