# Mochy 前端：给接手开发的人和 agent

先读[仓库开发指南](../AGENTS.md)，再读这一页，再按第 5 节的路由表读对应文档。规则以本仓库的文档和代码为准；个人记忆、会话历史、外部笔记都不是依据。

## 1. 这是什么

Mochy 是一个自己部署的 AI 聊天加 agent 应用。本目录（`web/`）是它的前端：Vue 3 + Vite + Tailwind v4 + Pinia，Bun 是唯一的包管理器，Vitest 和 Playwright 测试。它同时是 PWA，iPhone 主屏 standalone 是一等公民。后端在同一个仓库的根目录。

后端是仓库根目录的 Go 模块 `github.com/mochyai/mochy`，2026-11-14 起线上跑的就是它；旧后端已停用，代码在已归档的旧仓库里。前端只调用各上下文导出的原生 `/api/*` 接口（兼容层 `internal/host/compat` 已退役）。

## 2. 红线

违反任何一条的改动不能合并。后面括号是检查手段；写着“评审”的没有机械检查。

1. **对话区按真人 IM 呈现。** 像微信、iMessage，不改造成 IDE 或时间线面板。工具卡、思考过程、气泡、消息里的模型与用量的现有结构默认不动。（评审）
2. **视觉只改被点名的项。** 顺手配套的改动先提议再做。图标不比同行文字小。（评审）
3. **动效优化只改实现。** 已定的编排意图（谁先动、怎么衔接、何时出现）要改，先问。（评审，见 `docs/motion.md`）
4. **视觉值只来自 token。** 颜色、字号、圆角、间距（4 的倍数）走 token；图标只用 hugeicons。（`scripts/guard/ratchet.sh` 的 tokens 规则，存量只降不升）
5. **依赖单向。** `shared` 不依赖 `features`，`features` 不依赖 `components`/`layout`/`pages`；feature 之间新增依赖要先说明，现有的只许减少；`components/` 禁止文件级循环依赖（Tarjan SCC，含自环），顶层组件域环路仅限已登记的历史 `{chat, settings}` 强连通分量。（`src/test/architecture.test.ts`）
6. **不擅自改变已有行为。** 新的限制、默认值、拒绝分支，先查现在怎么做、需求里有没有。删掉的线上效果逐条列出。（评审）
7. **只适配最新一代模型，不写渠道特判。** 前端按后端给的能力描述渲染，不按模型名或渠道名分支。（评审）
8. **用户看过的原型就是交互基线。** 正式实现与原型的任何差异都要逐条告知。（评审）
9. **提交卫生。** 不提交密钥、本机路径、内网地址、主机名、会话标识、构建产物、超过 1 MiB 的文件。（`scripts/guard/hygiene.sh`）
10. **测试不断言 Tailwind 工具类。** 用语义状态（`aria-*`、`data-state`、`data-testid`）和可见行为断言，不拿样式工具类当行为规格。（`scripts/guard/ratchet.sh` 的 `test_utility_class_asserts` 规则，存量只降不升）
11. **动效单测只测状态机契约。** 测起点/终点、打断、reduced-motion 与 owner 让渡，不测中间采样像素。（评审）
12. **`web/e2e/live` 禁打桩且零重试。** 真前后端联调目录禁 `page.route`/`fulfill` 且 `retries: 0`。（`scripts/guard/ratchet.sh` 的 `live_e2e_no_stub` 规则与 `live.yml`）

## 3. 怎么干活

1. **开工。** 不在主检出上读写；从 `origin/main` 开 worktree，然后 `bun install --frozen-lockfile`，再执行一次 `git config core.hooksPath .githooks` 打开提交前检查。
2. **读。** 按第 5 节读相关文档和代码。
3. **定方案。** 视觉或交互改动先给对比：单项局部静态图加闪切，不用整页截图。偶发问题本地起服务加探针复现，不靠猜。
4. **实现。** 守红线。最简：方向错了就回到需求重做那一段，不叠补丁。必要：不为想象中的场景加防御和抽象。忠实：需求里每个明确要点都落实，偏离要说明理由。
5. **验证。** 按[仓库开发指南](../AGENTS.md)第 3 节执行。遇到文件长度、目录文件数或包体提示，交付前必须按根目录第 6 节检查项目卫生。新增或修改的测试推送前在隔离环境中单独跑，前端全量检查见[前端验证指南](docs/verification.md)第 2 节。
6. **审查。** 准备合并前，起两个独立只读审查者（需求、设计），只给它们需求原文和 diff 的查看方式，不给实现理由。质量（正确性、性能、兼容、时序、异常）由自己审。
7. **合并。** 遵守仓库根目录的 PR 流程。与 main 冲突时先同步 main、解决冲突，再验证合并结果。

## 4. 命令

```sh
bun install --frozen-lockfile
bun run format:check
bun run lint
bun run type-check
bun run build                                                # 生产构建，关注包体提示
bun run guard                                                # 文件行数、目录形状、只降不升的存量计数
bun run guard:hygiene                                        # 提交前，检查暂存区（要装 gitleaks）
bunx vitest run <改过的测试文件>                               # 单独验证新增或修改的测试
bun run test:coverage                                        # 全量测试及覆盖率
bun run e2e                                                  # Playwright 打桩 E2E（排除 e2e/live/；CI frontend.yml 必跑）
```

各层测试查什么、怎样算过、性能与差分规则，见 `docs/verification.md`。

## 5. 改什么，先读什么

| 要做的事 | 先读 |
|---|---|
| 改某个功能的行为（流式、滚动、输入框、导航、会话树、工具卡、运行与停止、会话列表、设置） | `docs/behavior/README.md` 里对应的一篇：已定的行为、为什么、代码在哪、哪些测试守着 |
| 任何视觉改动、新组件 | `docs/design-system.md`（与 iOS/Android 跨端一致规则见 `../docs/mobile-design-system.md`） |
| 动效、过渡、流式呈现 | `docs/motion.md` |
| 放在哪个目录、能依赖什么 | `docs/conventions/COMPONENT_CONVENTIONS.md`、`src/test/architecture.test.ts`（共享原语在 `src/shared/ui/`，演示与实验页在 `src/dev/`） |
| 测试、门禁、性能、差分 | `docs/verification.md` |
| iOS、WebKit、Chrome、跨引擎 CSS/DOM、测试工具与第三方库的怪癖 | `docs/knowledge/README.md` |
| 后端接口与流式协议 | 根目录的 `AGENTS.md`、`docs/` 和各上下文的 `internal/*/httpapi`、`internal/*/sse`；不要从前端代码反推 |
| CI | 根目录的 `.github/workflows/` 和 [验证指南第 8 节](../docs/verification.md)；私有环境和部署资料不入库 |

`docs/` 下其他文件（`refactor/`、`validation/`、`testing/PHASE*`、根目录的 `*_DESIGN.md`、`*_TRACKER.md` 等）是过程记录，不代表现状；和代码冲突时以代码为准。

## 6. 组件方案

token、视觉与交互原语均由本仓直接自维护，不依赖外部无样式组件库。

- 跨功能复用的基础交互与展示原语（如 `BaseDialog`、`Collapse`、`MotionList`、`PillToggle`、`PathBreadcrumbs`、`AgentAvatar`、`AgentSymbol`、`BrandMark`）放在 `src/shared/ui/`，统一使用设计 token 与 `cn()`（`src/shared/lib/utils.ts`）。
- 视觉验收、流式调试与动效演示页放在 `src/dev/`；产品代码禁止 import `src/dev/`（由 `src/features/experience/replay.test.ts` 守住）。
- 已有手写组件（对话框、各种 Sheet、消息菜单、开关、roving 焦点）保持自维护，不为迁移而重写；为 iOS 专门调过的交互（长按菜单）保持现状。
- 进出场动效统一由我们的 spring 动效系统驱动（见 `docs/motion.md`）。

## 7. 例外和债务

以下存量问题按清单管理，登记现状，只许变少，新增即失败，删到 0 后转为硬禁止。

- `scripts/guard/ratchet/*.txt`：按文件记录的存量计数，规则在 `scripts/guard/ratchet.conf`：散落的颜色（仅放过真正半透明黑白 `alpha < 1` 及 CSS mask 声明）、px 字号和非 hugeicons 图标（tokens），测试里按 CSS 类名定位元素（test_class_selectors），测试里的 Tailwind 工具类断言（test_utility_class_asserts），`e2e/live/` 禁打桩与零重试（live_e2e_no_stub），注释里的工单或 PR 编号（process_refs，今天为 0，即硬禁止）。
- `src/test/architecture.test.ts` 的 feature 依赖表、`components/` 顶层域环路名单（`{chat, settings}`）与前端活文档引用守卫（`checkFrontendDocRefs`）。
- `scripts/guard/hygiene-allow.txt`：卫生规则豁免，每条要能说出理由。

改到一个文件时让它的计数变小是好事；让名单变长需要在 PR 里单独说明为什么不能不加。

**碰到耦合太紧的代码**（改一处牵动好几处、边界说不清、抽不出去），不要绕开，它本身就说明那里的实现已经不好了。查清楚是哪里缠在一起，作为单独一项顺手清理掉（单独的提交），让代码保持整洁；要改变用户可见行为的，先确认再做。

## 8. 写作

- 文档用中文，说人话。提交信息用英文，格式 `type(scope): summary`。
- 注释写非显然的理由和平台约束（比如为什么这里要等两帧），不写内部过程编号。
- 测试不用快照、不用类名定位元素（`ratchet.sh`，存量只降不升）、不留测试后门；时序用事件或计数等待，不用固定 sleep。
