# 前端验证与门禁

这篇写给第一次改这个仓库的人或 agent：怎样证明一次前端改动是对的，哪些检查会挡住你，哪些只是工具，以及性能和差分测试的规矩。

每项检查都标了状态：

- **【已强制】**：对应 CI 检查启用时，违反规则就失败。
- **【已有·不在 CI】**：命令或脚本存在，但没人自动跑，结果靠自觉。
- **【已知缺口】**：尚未机械化落地的目标能力，当前不计作门禁保护。

前端检查和镜像构建见 [frontend.yml](../../.github/workflows/frontend.yml)，真前后端浏览器联调见 [live.yml](../../.github/workflows/live.yml)。按[仓库验证指南第 8 节](../../docs/verification.md)核对本次应跑的组合和发布条件。

## 1. 原则

**门禁关着失败。** 没跑等于没过。缺前置条件（端口被占、浏览器没起、录制版本对不上）应该报错退出，不能静默跳过；报告类工具发现问题必须退出非零。只把问题打印出来的检查，迟早会被忽略。

**棘轮只降不升。** 对纳入棘轮的问题，新增一条就失败。存量变少就调低基线，降到 0 后转为硬禁止。

**测过不等于接上。** 单测绿只说明被测的那段代码对，不说明它在产物里、在真实浏览器里也对：

- dev server 不打包，分包、入口、预缓存的问题只有生产构建才看得到；
- mock 的形态和真实后端不一致时，测试通过、线上照样坏；
- jsdom 没有布局，也不加载 SFC 样式，几何类结论必须到真实浏览器里量；
- 模拟器在 load 前就出帧，真机不会；冷启动、帧时序、iOS 视口类结论只认真机。

**形同虚设的门禁要么进 CI，要么删。** 看起来在保护、实际不跑的检查比没有更糟，因为它让人以为有保护。覆盖率阈值原来是 30/25/20/30、CI 又不跑，等于没有；现在 CI 跑 `bun run test:coverage`，按架构层对核心逻辑通配设硬地板（见 3.5）。真前后端浏览器联调（`e2e/live/`）独立接入 `.github/workflows/live.yml` 并做 fail-closed 核验；打桩 Playwright E2E（`bun run e2e`，覆盖 `e2e/*.spec.ts` 并经 `testIgnore: ['**/live/**']` 隔离 live 用例）已接入 `.github/workflows/frontend.yml` 的 `e2e` 任务作为必跑门禁。

**门禁只用确定性的计数，耗时只报告。** 耗时受机器负载影响，拿来判失败会天天误报。能当门禁的是字节数、调用次数、挂载行数、坐标差这类同输入必同输出的量。耗时数据只用于前后对比的报告。

## 2. 提交和推送前跑什么

在 `web/` 下用 `bun install --frozen-lockfile` 安装依赖。Vitest 单文件和全量测试都在隔离环境中运行。缺少运行条件时，列明缺项和原因，交给 CI 补验。

| 时机 | 检查 |
|---|---|
| 每次提交前 | 分别跑 `bun run format:check`、`bun run lint`、`bun run type-check` |
| 新增或修改测试 | 推送前单独跑改动的测试。单测用 `bunx vitest run <文件...>`，浏览器用例见 3.4 |
| 改了某个 e2e 用例覆盖的功能 | 跑相关用例（见 3.4） |
| 最终候选涉及前端检查 | 跑 `bun run guard` 和 `scripts/guard/hygiene.sh --range "$BASE..$HEAD_SHA"`（目标提交到待检提交），核对上述静态检查，跑 `bun run test:coverage` 与 `bun run e2e`。按 `frontend.yml` 的平台和构建参数构建 Docker 镜像，不推送 |
| 涉及 live 联调 | 用同一候选的带 `-race` 后端和 `bun run build` 产物，按 `live.yml` 设置路径、安装 Chromium、跑用例并核验报告（见 3.4） |

- `type-check` 在 CI 里用 Node 22.12.0 跑，因为 vue-tsc 在 Bun 运行时下会解析错 `.vue` 的 prop 类型。生产构建只跑 `vite build`，不做类型检查，所以 lint job 是唯一的类型门禁。
- `patches/md-editor-v3@6.2.1.patch` 锁在 6.2.1，而 `package.json` 写的是 `^6.2.1`：升级 md-editor 时补丁要重做，并保住它修的两处（mermaid 临时容器渲染后一定移除；没有图表时不读 `offsetWidth/offsetHeight`）。
- 判断一个失败是不是你引入的：在干净的基线检出上，同一台机器、同样负载跑同一组用例。基线用 `git worktree add <临时目录> <基线提交>`（软链 `node_modules`）或 `git archive <基线> | tar -x`，不要用 `git stash` 切基线，stash 会影响共用仓库的其他 worktree。"基线上也挂"不是豁免，要查清是写死日期的夹具、负载超时还是真 bug，能修的修掉。
- 机器负载很高时 Playwright 用 `--workers=1`。单独重跑通过仍要查明原来的超时原因。

## 3. 测试分层

### 3.1 Vitest 单测 【已强制】

- 命令：`bun run test`（`vitest run`）。CI 的 test job 跑全量。
- 配置 `vitest.config.ts`：jsdom，`pool: 'vmThreads'`（每个 worker 复用一个 jsdom），每 worker 内存上限 1.5GB（默认份额加起来会超过 8GB 的 CI 机器），`isolate: true`，mock 自动重置，超时 10s，只收 `src/**/*.test.ts`。这几项不要改，也不要加 `--no-isolate`。
- 测试文件按 `src/**/*.test.ts` 自动发现（可用 `find src -name '*.test.ts' | wc -l` 查看当前数量）。

`src/test/setup.ts` 带来的几条约束：

- 配置里开了 `mockReset`，它会清掉 mock 的实现，所以浏览器 API 的 mock 必须在 `beforeEach` 里重装。
- vm 上下文缺的浏览器全局对象（如 `ReadableStream`）在 setup 里从 `node:stream/web` 补，缺别的也照这个办法补。
- jsdom 里所有盒子尺寸都是 0。要测聊天列表的虚拟化，用 `setChatLayout()` 给 scroller 和行设尺寸。
- `vi.stubEnv` 必须在 `afterEach` 里用 `vi.unstubAllEnvs()` 还原，不要写在模块顶层。vmThreads 下同一线程的文件共用 `process.env`，`isolate` 挡不住；漏还原会让同线程的下一个文件整体加载失败，而且时好时坏（取决于文件分到哪个线程）。CI 出现"整文件加载失败、mock 少某个导出"而你没改相关代码时，先怀疑这个。今天仍有文件在顶层 stubEnv（`router/index.test.ts`、`router/chatRoutes.test.ts`），属于存量，动到时改掉。
- 模块 mock 用文件顶部的 `vi.mock`，不要在单个用例里 `vi.doMock`：后者有时不生效，会发出真实请求。

### 3.2 架构测试与生成物测试 【已强制】

它们是普通的 vitest 文件，随全量单测在 CI 里跑：

| 文件 | 查什么 |
|---|---|
| `src/test/architecture.test.ts` | 依赖方向：`shared/` 只能 import `shared/`；`features/` 只能 import `features/` 和 `shared/`；`components/chat/messageBubble/`、`components/chat/toolCall/` 和 `components/chat/ToolCall*` 不能 import 任何 `api` 目录（静态资源除外）。 |
| 同上 | feature 间依赖：登记成只减不增的名单，名单外的新边失败（见下）。 |
| 同上 | `components/` 循环依赖守卫（经 `src/test/architectureChecks.ts` 的 Tarjan SCC，含自环）：文件级零环路；顶层组件域环路仅允许已登记的历史 `{chat, settings}` 强连通分量（配合 `allowedChatImports` 边棘轮）。 |
| 同上 | 前端活文档引用守卫（`checkFrontendDocRefs`）：`web/AGENTS.md` 与现行 `web/docs/**`（排除历史归档）中的反引号文件路径与相对 Markdown 链接必须指向仓库中真实存在的文件或目录。 |
| 同上 | 每条 CSS 规则里 `-webkit-backdrop-filter` 写在 `backdrop-filter` 前面（生产压缩只保留一对里的最后一条，顺序反了 Chrome 就读不到）。 |
| `src/shared/theme/palette.test.ts` | 提交进仓库的 `palette-default.css` 逐字节等于生成器输出。改调色板 token 后跑 `bun scripts/gen-palette.ts`。 |
| `src/shared/motion/spring.test.ts` | 动效 token 样式表逐字节等于生成器输出。改动效 token 后跑 `bun scripts/gen-motion.ts`。 |
| `src/features/experience/replay.test.ts` | 回放 frame 只有一个入口；产品代码（含回放 frame）不 import 本地 dev 入口。 |
| `src/shared/lib/staleBuildRecovery.test.ts` | `index.html` 里内联的旧构建恢复脚本的行为。 |
| `src/shared/api/sse/mochyProfile.test.ts`、`*.contract.test.ts`（`features/chat/api`、`features/provider/api`） | 和服务端的接口约定：读服务端测试写出的样本，过一遍真实的解析函数，断言映射结果。运行事件流在 `src/shared/api/sse/testdata/`；活动列表与搜索、模型列表与内置目录、渠道列表在服务端包里（`internal/activity/httpapi/testdata/web-list.json`、`internal/model/httpapi/testdata/web-provider.json`），与其他共享样本一起列在 `scripts/ci/scope.py`，改动这些文件会选中后端、前端和真浏览器联调。服务端改了字段，它的测试先报文件过期（`-update-streams`、`-update-web-list`、`-update-web-provider` 重写），重写后这里失败；前端改读法同样失败。服务端逐字节比对，所以 web 下的那份不经 Prettier 格式化（`.prettierignore`）。 |

ESLint（`eslint.config.js`）另有一组 `no-restricted-imports`：feature 不得反向依赖应用壳层（`@/components`、`@/layout`、`@/router` 等）。

已知缺口：

- 【已强制】`architecture.test.ts` 的 `feature dependencies` 把今天存在的 feature 间依赖边登记成名单：出现新边就失败，名单里的边消失了也失败（逼着把名单改小）。chat 和 machines 不在名单里，所以它们互不 import 也由这条守着。目标是所有 feature 互不 import，统一走 `shared/`；chat 与 agent、chat 与 experience 之间的互相依赖是要清掉的债。
- `layout/` 层暂无方向约束；`components/` 域级历史 `{chat, settings}` 强连通分量尚未清零。
- ESLint 已启用 `--max-warnings=0` 并将 `vue/no-v-html`、`@typescript-eslint/no-explicit-any`、`@typescript-eslint/no-unused-vars`、`@typescript-eslint/no-non-null-assertion`（生产代码）、`no-debugger`、`no-console`、`prefer-const` 提升为 `error`，但仍只扫 `src`；Prettier 也只查 `src`。`e2e/`、`scripts/`、vitest 和 Playwright 配置都不做类型检查。

### 3.3 构建期断言 【已强制】

`vite.config.ts` 里有三个只在生产构建时运行的插件，条件不满足直接抛错，构建失败：

- `collect-boot-assets`：启动图的根 chunk 数必须正好等于"入口 + ChatLayout + 它懒加载的 panes + SW 注册 chunk"。PWA 只预缓存这张启动图。
- `preload-boot-route`：必须找到 ChatLayout 的 chunk，并在 `index.html` 里给它加 `modulepreload`。
- `isolate-experience-frame`：回放 frame 的依赖图不能通到 app 入口 chunk（否则 frame 里会启动整个应用，登录重置会清掉正在回放的对话）。

这类问题 dev server 永远看不到。改入口、分包、新增 HTML 入口时，要在生产构建产物上验证，不能只看 dev。

### 3.4 Playwright（live 与打桩 E2E 均已进 CI）

| 配置 | 用途 | 跑法 | 状态 |
|---|---|---|---|
| `playwright.live.config.ts` | `e2e/live/**/*.live.ts`，单 worker、`retries: 0`，拉起同提交的 `-race` `cmd/server` + 生产 `web/dist` + 本地假模型上游，覆盖多轮图文、无缓存复访、中途停止、断流续接、预设更新与 Chat 隔离。浏览器不打桩 | `bun run test:e2e:live && node scripts/verify-live-report.mjs` | 【已强制】`live.yml` 逐项核对必跑清单、通过报告和流量摘要，漏项、重复、跳过、重试和缺流量都失败 |
| `playwright.config.ts` | `e2e/*.spec.ts`（显式配置 `testIgnore: ['**/live/**']`），单个 chromium project（Desktop Chrome，1280×720），屏蔽 Service Worker，断言和操作都最多等 10s，webServer 用 `bun run dev` 起在 5173；CI 环境下重试 2 次、1 个 worker、`forbidOnly: true` | `bun run e2e` | 【已强制】接入 `frontend.yml` `e2e` 任务 |
| `playwright.agent.config.ts` | 同一批 spec 跑 desktop（1280×800）和 mobile（390×844，触屏）两个 project；2 个 worker，不重试，屏蔽 Service Worker，baseURL 5199；不起 webServer，要自己先起 preview | `bunx playwright test --config=playwright.agent.config.ts`（没有 package script） | 【已有·不在 CI】 |

`test:e2e:live` 先用 Node 合成正常和异常报告自检核验器，再跑 4 个浏览器场景。新增场景或轮次时，同步更新 `scripts/verify-live-report.mjs` 里的项目、文件、标题和逐次提示词。每次上游请求单独记录用户文本，第二轮携带的历史不能替第一轮作证。

- 首轮流式检查署名、正文和暖冷复访。第二轮用上传按钮选图，核对上传键、上游原图和前文。回环代理在首段可见时结束该条 HTTP 响应，原页带游标续接后才发尾段，再冷读四条消息和解码图片。离页后新页面接回也在上游收尾前核对完整正文，防止历史重载掩盖重复或漏字。连接保持却收不到数据和心跳的情况不在这项断流测试内。
- 停止用例核对上游中止、页面提示、刷新和无缓存复访的半截回复。冷读后点“继续运行”，检查原分支续跑、旧输出可展开、完整回复出现，两次模型请求各含一次原问题，续跑请求不带半截输出。再刷新并无缓存复访，核对同一分支上的三条消息和折叠状态。
- 预设用例保留缓存修复、实时更新和并发冲突。手动切 Chat 先查分支已保存，再查同分支下一次请求保留对话、停用技能且没有旧人设。新草稿再从该预设切 Chat，核对上游没有预设技能和旧对话。

要点：

- `e2e/fixtures/cdp.ts`：页面出现任何未捕获错误，用例就失败。设了 `E2E_CDP_URL` 时连到一个单独启动的 Chrome，绝不能连自己日常用的浏览器 profile。
- 打桩用例用 `isApiRequest` 匹配 `/api/` 下的请求。Agent 夹具和独立会话用例都由 `e2e/fixtures/entries.ts` 的 `apiFallback` 检查剩余请求。静态响应表只匹配 GET，活动流接受 GET 和 POST，写入要显式打桩。漏桩时中止请求，并把方法和路径记入失败断言，即使页面捕获了请求错误，用例也会失败。
- 默认配置的 webServer 是 `reuseExistingServer`：5173 被别的 worktree 占着时，测试会静默跑在别人的代码上。并行开发时自己起 `vite --port <别的端口> --strictPort`，并设 `PLAYWRIGHT_BASE_URL`。
- 没有 WebKit project。和移动端相关的 spec（虚拟化、滚动补偿等）在桌面和 `devices['iPhone 13']` 各跑一次；iPhone 设备下没有 `mouse.wheel`，用写 `scrollTop` 触发滚动。
- 定位聊天输入框用 `[data-keyboard-composer] textarea`，不要取页面上第一个 textarea（那是 Agent 指令框）。

### 3.5 覆盖率 【已强制】

CI 的单测步骤跑 `bun run test:coverage`。`vitest.config.ts` 不再使用单一全局硬线，而是按架构层对全部核心逻辑（含未来新增 feature）设置 8 组通配防滑坡地板：

- 流式传输与 AG-UI 状态机：`src/shared/api/sse/**`（90 / 90 / 85 / 90）、`src/features/chat/composables/agUiStreamHandler.ts`（90 / 90 / 88 / 90）；
- Feature 领域逻辑：`src/features/*/{stores,composables,mappers,utils,lib}/**`（90 / 85 / 82 / 90）、`src/features/*/api/**`（90 / 90 / 50 / 90）、`src/features/**/*.ts`（90 / 85 / 80 / 90）；
- 共享底座：`src/shared/{api,stores,composables,motion,theme,uri,services,lib,utils,models,experience}/**`（90 / 85 / 78 / 90）；
- 组件与布局纯 TypeScript 逻辑：`src/{components,layout}/**/*.ts`（95 / 93 / 84 / 95）；
- 路由：`src/router/**`（90 / 35 / 85 / 90，懒加载箭头拉低函数率）。

以上四项依次为 lines / functions / branches / statements。`*.vue` 视图文件继续留在覆盖率报告里供观测，但不设硬阈值，避免为凑覆盖率写浅挂载凑数测试。覆盖率稳步提升后跟着调高对应地板，不随意调低。

### 3.6 verify 脚本 【已有·不在 CI】

除上述 live 报告核验器及其自检，`scripts/verify-*.{cjs,mjs}` 是手动浏览器验收脚本。前置条件：已经起好 dev server（端口见各脚本头部注释），并有一个开着 CDP（9222）的单独 Chrome。跑法：`node scripts/<脚本>`。

UI 类脚本只用内置演示会话，不发消息、不保存配置，结束时恢复主题和视口。证据（截图加 `report.json`）默认写到 `test-results/validation/...`，值得留存的归档到 `docs/validation/<主题>/`。

| 脚本 | 查什么 | 现状 |
|---|---|---|
| `verify-mobile-list-sheet.cjs` | 窄屏下列表面板的边距、宽度、圆角，背后卡片 inert，返回不重播动画，reduced-motion 下时长为 0 | 手动 CDP 脚本，选择器仍在，使用前需在当前 UI 上核对断言数值 |
| `verify-settings-back.cjs` | 逐帧采样设置页离场：过程中不变成聊天页、标题不变、路径不变；reduced-motion 下立即落定 | 手动 CDP 脚本，选择器仍在，需配合真实 dev server 手动验证 |
| `verify-async-tools.cjs` | 后台任务：回执、继续对话、断网恢复、完成后自动续写、自动转后台、刷新后可取消 | 手动 CDP 脚本，需配合真实后端手动验证 |
| `verify-experience-lab.mjs` | 所有构造场景都在生产 ChatLayout 的 frame 里播完、终态断言成立、没有真实 API 请求逃逸、导入录制缺少读取时提示并继续、构造场景遇到未录制的写请求时报"回放与录制不一致"并停住 | 可用；`verify-motion-lab.mjs` 是它的别名 |
| `verify-experience-roundtrip.mjs` | fixture 事件导入成录制再回放，能还原最终回复；暂停时逻辑时钟不走；长间隔能逐帧跳过而不真实等待 | 可用 |
| `verify-experience-entries.mjs` | 入口级差分：同一份录制分别驱动 Lab 入口和生产入口，store、渲染行、路由必须 `deepEqual` | 可用 |

`local-ui-cdp.cjs`、`experience-cdp.mjs` 是 CDP 辅助库，不是测试。原先已失效的三个旧脚本（`verify-local-ui.cjs`、`verify-workspace-material.cjs`、`verify-settings-polish.cjs`）已移除；保留的手动脚本均不计作 CI 门禁。

## 4. 测试写法规矩

**需求驱动。** 先从需求列出场景：正常路径、边界值、错误处理、状态迁移，每条需求至少一个用例，全部通过才算完成。"写了一个测试"不算完成。为 bug 写的回归测试，必须先确认去掉修复后它会失败，否则它证明不了什么。

**不用快照。** 不写 `toMatchSnapshot`、`toMatchInlineSnapshot`、`toHaveScreenshot`（仓库里目前一处都没有，保持）。快照把"现在的样子"当成规格，变了就有人重录，测不出意图。生成物的逐字节比对（3.2）不算快照：它比的是两份确定的输出，不是人工认可过的旧结果。

**不用类名定位元素。** 类名是样式，会随视觉调整改名；拿它定位或判断状态，改样式时断言会空转或误报。

- e2e 用 `getByRole`、`getByLabel`、`getByTestId`；
- 单测用 `[data-testid=...]`、`[aria-label=...]` 和语义化的 `data-*` 属性（如 `data-message-id`）；
- 确实要按元素计数时限定作用域，比如只在 `[data-message-id]` 内数，避免常驻元素混进计数。

现有测试里还有不少按类名定位的（单测里尤其多，e2e 里也有几十处 `locator('.…')`），属于存量：动到哪个改哪个，不新增。现有测试按 `.overflow-y-auto` 找滚动视口，所以新的滚动容器不要用这个 utility，否则测试会找错容器。改类名前要 grep 所有用到它的地方，Tailwind 颜色前缀要搜全，包括渐变的 `from-`/`via-`/`to-`。

**不留测试后门。** 产品代码里不写只为测试存在的分支、导出或开关。要观察内部状态，就通过公开接口、DOM 或发出的请求去观察。今天唯一的 `MODE === 'test'` 判断（`src/shared/api/sse/agUiAdapter.ts`）只是在测试里关掉一条开发日志，不改变行为。确实需要测试钩子的探索性测试，放在不合并的分支上。

**mock 要是生产的真实形态和真实顺序。** 形态不对，测试通过、线上照样坏：

- 工具失败是 `status: 'done'` 加 `result: JSON.stringify({ error })`，没有单独的失败状态；
- 运行中的分支带 `active_run`；打开会话类的 session mock 带 `activity.latest_run`；
- 同一轮里推理流和正文流共用同一个 assistant 消息 id（推理流用 `<id>:reasoning`），并带上推理消息的开始和结束事件；同一轮"正文 → 工具"期间正文流保持打开；
- 回放和录制相关的验收，要用线上真实录制和跨版本代码，不能只用合成录制。

**时序用事件和计数等待，不用 sleep。**

- 单测用 `vi.useFakeTimers()` 推进时钟；推进时留余量（定时器在到期时刻之后 1ms 才触发）；rAF 批处理的逻辑，断言前先推一帧。
- e2e 等可观测的状态：`expect.poll`、`waitForFunction`、状态选择器、`getAnimations()` 全部结束；量几何之前先等动画结束。不要用 `waitForTimeout` 等一个猜出来的时长（现有 spec 里有二十来处，属于存量）。
- 动效采样要可复现：固定 `Math.random` 种子，用虚拟时钟逐帧推进；截图按状态选择器等待，不按定时。

其他已知的坑：

- 判断文字是否上屏用 `element.textContent`，不用 Vue Test Utils 的 `.text()`（它会 trim，首个打出的字可能就是空格）。
- test-utils 的 Teleport stub 每次更新都会重挂内容、丢焦点，焦点类测试用 `Teleport: false`。
- jsdom 不加载 SFC 样式，依赖几何的测试要注入样式，或者改到真实浏览器里测。
- 设置页测试的路由要带 `name: 'settings'`；jsdom 里离场动画的元素会继续留在 DOM 里。

## 5. 性能门禁

门禁只用计数，理由见第 1 节。

| 指标 | 怎么量 | 状态 |
|---|---|---|
| 启动图结构 | 构建期断言（3.3）：预缓存只含启动图，ChatLayout 有 modulepreload，frame 不通到 app 入口 | 【已强制】 |
| 虚拟列表挂载行数 | 长会话只挂视口附近的行，首屏 ≤ 10 行（`ChatCard.virtual.test.ts`）；侧栏会话列表 < 30 行（`ChatSidebar.test.ts`）；回放时间线 < 30 项（`ExperienceTimeline.test.ts`） | 【已强制】 |
| 代码高亮调用次数 | 已闭合的 fence 只高亮一次，后续流式文本不再触发；有 fence 的消息每次渲染只问一次高亮器（`fenceCachePlugin.test.ts`） | 【已强制】 |
| 录制体积 | 单轮正文超限后停止保留，事件体总字节有上限，stream chunk 数有上限（`recording.test.ts`） | 【已强制】 |
| 包体 gzip 字节 | 启动集合和全部 JS/CSS 的 gzip 字节 | 结构审查提示，见第 8 节 |
| 流式渲染次数 | 固定的流式事件脚本下，关键组件（消息行、气泡、工具卡）的渲染次数不超过预算 | 【已知缺口】今天没有渲染计数类用例 |
| 长任务个数 | Playwright Chromium 下跑固定的流式和滚动脚本，用 `PerformanceObserver` 统计 > 50ms 的 long task 个数 | 【已知缺口】 |
| 冷启动首帧、交互延迟、script time | 只报告，不判失败 | 【已有·不在 CI】，测量工具不在本仓库 |

预算文件放在仓库里，计数器也放在仓库里，换机器跑出的结论要一样。预算文件的具体位置和格式待第一条计数门禁落地时确定。

测量时要注意：

- 冷启动、帧时序、iOS 视口和安全区类的结论必须用真机数据（主屏 web clip、HTTPS、Service Worker 已生效）。模拟器在 load 前就出帧，真机不出，模拟器的结果只算旁证。
- 用 mock API 测冷启动收益时给接口加约 150ms 延迟。1ms 的 mock 会让挂载后的回调跑在首帧前，测出的收益可能根本不在真实关键路径上。
- 组件的固定开销以生产构建实测为准，dev 构建会高估。
- 远程桌面或高负载下的开发机测帧不可信，别拿它下结论。
- 2026-02 留下的 Lighthouse 基线之后没有复测，不能代表现状。

性能类改动交付前要做前后对比：vitest 全量和 e2e 的失败集与基线相同、动效逐帧对比一致、粘底场景在桌面和 iPhone 13 下最大离底距离为 0px，并附上 script time 的前后数据。性能优化不能改变行为。

## 6. 差分测试

**规则：** 每条增量、缓存或快路径实现，都要配一份参考实现（最直接的全量算法），在多个切点上逐个比较，结果必须完全相等，不是"看起来差不多"。

- 切点要覆盖每个前缀或每个事件边界，而不是挑几个代表值。
- 参考实现要一直被测试调用。只作为"兜底"留在代码里、没人调用的参照，会悄悄消失。
- 【已知缺口】在固定切点之外加随机切点：用固定种子的生成器产生输入和切点，失败时打印种子，便于复现（写法参考 `sparkField.test.ts` 里的带种子生成器）。今天的输入都是固定前缀或手写序列。

现有的差分测试（都在 vitest 里，【已强制】）：

| 快路径 | 参考实现 | 文件 |
|---|---|---|
| 流式 Markdown 的 fence 高亮缓存 | 不带缓存的同一渲染器，每个流式前缀都比；fence 被上方文本挤到别的行、高亮库中途加载完时也比 | `src/shared/lib/fenceCachePlugin.test.ts` |
| 按顶层 block 分块的流式净化 | 整篇 `sanitizeMarkdownHtml`，逐个 chunk 比 | `src/shared/lib/markdownSanitizer.test.ts` |
| 工具参数的增量 JSON 解析缓存 | 每个前缀上全新调用 `parsePartialJson` | `src/components/chat/toolCall/toolCallPayloadCache.test.ts` |
| 输入框的增量测高 | 全量测量，覆盖输入、换行、删除、替换 | `src/components/chat/ChatInput.test.ts` |
| 最近会话缓存的写入 | `writeJsonCache` 的输出 | `src/features/chat/lastConversationCache.test.ts` |
| 断线续接 | 不断线的同一次运行；在每个事件之后断线，续接结果都必须与不断线完全一致，已显示的消息不被清空或重建 | `src/features/chat/composables/useChat.reconnect.test.ts` |
| 提交进仓库的调色板和动效 CSS | 生成器输出 | `palette.test.ts`、`spring.test.ts` |

改流式、编码或重连逻辑时，必须保住断线续接这组"每个切点都比"的用例。

入口级差分 `verify-experience-entries.mjs`（同一份录制驱动 Lab 入口和生产入口）和 `verify-experience-roundtrip.mjs` 能用，但【已有·不在 CI】。

缺参照的快路径，动到时补上参考实现，或者写明为什么不需要：

- `src/features/chat/utils/turnBranches.ts`：单遍构建分支表，测试只有手写用例，没有和朴素多遍扫描对比。
- `src/features/chat/mappers/sessionMappers.ts` 的 `mapSessionMessages`：历史工具结果按 id 建 Map 查找，没有和逐条线性查找的结果对比。
- `src/components/chat/messageBubble/useSmoothStreamPresentation.ts`：测试都是手写场景，尚未针对其快路径（跳过未淡入子树等）补充与全量处理的差分对照。
- 虚拟列表：只断言挂载行数，没有和全量渲染比较可见行的内容。
- 【已知缺口】流式 reducer（`agUiStreamHandler` 和 chat store）：逐事件增量应用的结果，和从完整事件日志一次重放的结果，在随机切点上比较。
- 【已知缺口】增量 Markdown 端到端：今天 fence 缓存和分块净化各自有对照，但没有"流式逐步渲染到最后的 DOM 等于整段一次渲染"这一条。

## 7. 动效采样门禁 【已知缺口】

今天的动效回归（元素凭空出现、位置跳一下、动画停不下来）只能靠人眼或临时写的探针发现。计划把它变成可重复的门禁：

1. 用录制回放（Lab 的虚拟时钟）或固定的 Playwright 脚本驱动页面，固定随机种子。
2. 每个 rAF 采一次关键元素的 `getBoundingClientRect()` 和计算后的 `opacity`。
3. 按规则判失败：
   - **pop-in**：元素第一次可见的那一帧就是满不透明度或满尺寸，没有经过设计好的入场；
   - **jump**：相邻两帧的位移或尺寸变化超过阈值，且不在设计好的动画段内；
   - **never-settles**：脚本结束后，坐标或不透明度仍在变化；
   - 越界：块的 bottom/right 超出容器，或单帧高宽变化过大。

已有的零件：

- `e2e/long-conversation.spec.ts` 逐帧采样离底距离、行的高度和已显示比例【已有·不在 CI】。
- `verify-settings-back.cjs` 逐帧采样设置页离场【已有·不在 CI】。
- `src/layout/ChatLayout.test.ts` 断言侧栏拖动时每一步的宽度变化 < 1000/6【已强制】。

覆盖范围只有几何和不透明度。下面这些采样门禁查不到，仍靠 XCUITest 和人眼：

- 颜色、模糊、阴影这类材质效果；
- WebKit 的 backdrop：Playwright 的 WebKit 不画 backdrop-filter，玻璃材质要在真实 Safari 上看；
- 真机惯性滚动、键盘、安全区：桌面 Chromium 走不到 iOS 的分支，要用模拟器加 XCUITest 甩出真实惯性，或者真机人眼验收。

采样时要注意：

- 审动效看原速下的逐帧位移和速度。慢放 10× 时加速度降到 1/100，段与段之间速度不连续的断点看不出来。
- 虚拟时钟逐帧推进时，ResizeObserver 不会每步回调，采样器会给出假的倒退或假的单帧大跳。涉及 RO 驱动的宽高，以及只在实时播放或 WebKit 上出现的问题，用实时 rAF 采样。
- 探针本身会改变时序。涉及正确性的结论，要用不带探针的运行复核。
- 动效的编排意图（时长、顺序、谁先谁后）以 `docs/motion.md` 为准；采样门禁只防回归，不替代对编排的评审。

## 8. 防腐脚本和规模提示

`bun run guard` 检查文件规模和存量计数，`bun run guard:hygiene` 查暂存区的提交卫生。CI 的 `lint` 任务按提交范围查卫生。提交前钩子用 `git config core.hooksPath .githooks` 开启。

**规模提示。** [shape.sh](../scripts/guard/shape.sh) 按 [shape.conf](../scripts/guard/shape.conf) 统计文件行数和目录直属的非测试源文件数。构建时 [vite.config.ts](../vite.config.ts) 的 `bundleBudget` 对照 `BUNDLE_BUDGET_KIB` 检查启动集合及全部 JS/CSS 的 gzip 体积。超限按[仓库开发指南第 6 节](../../AGENTS.md)审查相关结构，数值本身不判失败。

**`scripts/guard/ratchet.sh`：只降不升的存量计数。** 规则写在 `scripts/guard/ratchet.conf`，每条规则按文件统计命中数，记录在 `scripts/guard/ratchet/<规则>.txt`。没登记的文件必须为 0；登记的文件不许变多；降到 0 必须删掉这一行。清单为空的规则就是硬禁止。今天五条：

- `tokens`：散落的颜色字面量（仅放过真正数值型半透明黑白 `alpha < 1` 用于阴影/遮罩，以及按 `;`/`{`/`}` 声明边界跟踪的 CSS `mask`/`-webkit-mask`/`mask-image`/`-webkit-mask-image`/`--ramp-x`/`--ramp-y` 声明中的纯黑白遮罩色标，含 `rgba(0, 0, 0, var(...))`；非 mask 声明中的不透明黑白如 `#ffff`/`rgba(..., 1)`、动态变量透明度与普通色标均计数）、`px` 写死的字号、非 hugeicons 的图标 import。token 和主题的源文件不计，注释行不计。基线防止净增长，清零后转硬禁止。
- `test_class_selectors`：测试里按 CSS 类名定位元素（`querySelector('.x')`、`find('.x')`、`locator('.x')` 等）。
- `test_utility_class_asserts`：测试里对 Tailwind 工具类做断言（`.classes()`、`.attributes('class')`、`toHaveClass()`、`classList.contains()` 参数内的 `bg-*`、`text-*`、`hidden`、`inline-flex` 等工具类字面量），按平衡括号收窄到当前断言调用，不误计语义类名或同行后续语句。
- `live_e2e_no_stub`：`e2e/live/` 下禁止 `.route(` / `.routeFromHAR(` / `.routeWebSocket(` / `.fulfill(` 路由打桩和非零 `retries`，且 `playwright.live.config.ts` 必须保持 `retries: 0`。基线为空，硬禁止。
- `process_refs`：注释里写工单、PR 编号（`UI#123`、`#211`）。今天为 0，所以是硬禁止。

`scripts/guard/ratchet.sh --baseline <规则>` 打印当前计数。

**`scripts/guard/hygiene.sh`：提交卫生。** 只查这次改动新增的内容：本机路径、会话路径、tailnet 主机名、密钥形状的字符串、私钥、凭据文件名、编译出来的可执行文件、超过 1 MiB 的文件；未跟踪的 `hygiene-private.txt` 放在脚本同目录时，另加官方部署的域名、主机和内网地址（这份清单本身就暴露部署，不提交）。CI 里装固定版本的 gitleaks 一起跑。豁免写在 `hygiene-allow.txt`，格式 `规则 路径正则 [行内容正则]`，每条要能说出理由；单行豁免可以在行尾写 `hygiene:allow`。`.env` 和 `.env.production` 已经在仓库里，只有两个非机密的构建开关；新增凭据文件会被拦。

## 9. 状态一览

| 检查 | 命令或位置 | 状态 |
|---|---|---|
| Prettier | `bun run format:check` | 【已强制】只查 `src` |
| ESLint（含两组 import 限制与 `--max-warnings=0`） | `bun run lint` | 【已强制】只扫 `src`，0 警告 0 错误 |
| vue-tsc | `bun run type-check` | 【已强制】不含 e2e、scripts、测试配置 |
| 锁文件 | `bun install --frozen-lockfile` | 【已强制】统一使用 `registry.npmjs.org` |
| Vitest 全量与覆盖率阈值 | `bun run test:coverage` | 【已强制】8 组核心逻辑通配地板，`*.vue` 不设硬线 |
| 架构测试、生成物比对、dev 隔离与活文档引用 | 随 vitest | 【已强制】feature 依赖名单、`components/` Tarjan SCC 环路检测、`checkFrontendDocRefs` |
| 构建期断言 | `bun run build`（CI 在 Docker 里） | 【已强制】 |
| 计数类性能断言（挂载行数、高亮次数、录制体积） | 随 vitest | 【已强制】 |
| 单元级差分测试 | 随 vitest | 【已强制】只有固定切点 |
| Trivy 镜像扫描 | CI security scan job | main 前端镜像发布前须成功执行，扫描发现写入日志 |
| Playwright live 联调 | `bun run test:e2e:live && node scripts/verify-live-report.mjs`（`live.yml`） | 【已强制】在 CI 运行，漏跑必需场景即失败 |
| Playwright 打桩 E2E | `bun run e2e`（`frontend.yml` `e2e` 任务） | 【已强制】排除 `e2e/live/`，CI 必跑 |
| 改过的测试推送前先跑 | `bunx vitest run <文件>` | 约定，不在 CI |
| Playwright agent 矩阵 | `bunx playwright test --config=playwright.agent.config.ts` | 【已有·不在 CI】 |
| 手动 verify 脚本（不含 live） | `node scripts/verify-*` | 【已有·不在 CI】，已删除 3 个失效旧脚本 |
| 入口级差分、录制往返 | `verify-experience-entries.mjs`、`verify-experience-roundtrip.mjs` | 【已有·不在 CI】 |
| 冷启动等耗时测量 | 仓库外工具 | 只报告 |
| 文件和目录规模、包体 gzip 体积 | `bun run guard`、`bun run build` | 结构审查提示 |
| 渲染次数、长任务个数 | — | 【已知缺口】 |
| 随机切点差分、流式 reducer 对重放 | — | 【已知缺口】 |
| 动效采样门禁 | — | 【已知缺口】 |
| 存量计数（token、测试类名、工具类断言、live 禁桩、注释编号）、提交卫生 | `bun run guard`、`bun run guard:hygiene`、`frontend.yml` `lint` job | 【已强制】 |
| WebKit / 真机 | XCUITest、人眼 | 不进门禁 |





