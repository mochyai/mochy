# 网页搜索

状态：已实现。第 0–11 节及 2026-11-21 扩展的三处（用户指定搜索模型、更多托管搜索提供商 5.1、抓取按同一逻辑选提供商 5.2）负责人均已确认。第 5 节的真上游实测已完成 Google 原生端点，Anthropic 官方直连与 OpenRouter 仍待实测，见 5.3。路径相对模块根。

## 0. 一句话

对话里永远只有同一个 `WebSearch` 函数工具，定义逐字固定；“由谁去搜”是每个用户的设置，在每次调用时解析。模型自带搜索是搜索后端的一种：执行 `WebSearch` 时另发一次内部模型调用，provider 的搜索 server tool 只出现在这次内部调用里，结果整理成和 firecrawl 一样的命中列表交回。对话请求的工具列表不因渠道、后端、形态而变。

## 1. 从事实出发

事实：

1. 工具定义在请求前缀的最前面，任何一个字节变了，后面的缓存全部失效。
2. 会话以后会在桌面和云端之间同步，可能事后批量上传；同一个 key 发到同一供应商时缓存跨设备命中。所以工具定义必须在每一端、每个渠道上逐字相同。
3. provider 的搜索 server tool（Anthropic 的 `web_search`、Gemini 的 `google_search`、OpenRouter 的 `web` 插件）只有部分渠道有；它的结果是 provider 私有的块（Anthropic 的 `encrypted_content`、Gemini 的 grounding 元数据），换一家 provider 重放不了。
4. 模型自带搜索要的凭据就是渠道的 key，用户已经填过；托管后端要另一把 key。
5. 桌面上用户就是运维；服务器上运维给默认，用户可能想自带。

两种接法：

- **内联**：在对话请求里直接挂 provider 的 server tool。违反事实 2（工具列表随渠道切换而变，失败切换一次就是一次整段缓存失效），违反事实 3（历史里留下别家读不了的块）。否决。
- **子调用**：主模型只看见 `WebSearch`；执行时由后端去搜。模型自带搜索就是“用 server tool 发一次独立的内部调用”。代价是每次搜索多一次模型往返和这次调用的 token。采用。

这也是 `WebSearch` 描述原文（对齐 Claude Code）本来的工作方式：主模型调一个函数工具，搜索在另一次 API 调用里完成。

## 2. 三种形态下的行为

一份代码，形态差异只在“部署配置有没有给默认后端”。

| | 桌面 | 单机服务器 | 多实例云端 |
|---|---|---|---|
| `WebSearch` 在不在工具集里 | 在（选了 web 组就在） | 在 | 在 |
| 什么都没设置时谁去搜 | 当前对话的模型自带搜索 | 部署配了托管提供商就用它，否则同桌面 | 同单机 |
| 用户在哪改 | 设置 → 网页搜索 | 同左 | 同左 |
| 用户的 key 存在哪 | 本机 SQLite，用根密钥派生的子密钥加密 | 同左 | PG，同样加密；任一实例都能解开 |
| `WebFetch` | 用户的抓取方式（5.2）：自动是部署的抓取提供商，没有就直接抓取 | 同左 | 同左 |

`cmd/desktop` 不需要任何搜索相关的代码：它没有部署默认后端，自动落到模型自带搜索。

## 3. 用户在哪填 key：设置界面

比较：

- **配置文件**：桌面今天没有给用户编辑的部署配置；改了要重启；用户要知道文件在哪、什么格式；它是“这台部署”的，不是“这个用户”的，多实例上的普通用户根本碰不到。只解决桌面一端，另外两端还要再做一遍。
- **设置界面，存在服务端**：三种形态同一个入口、同一份代码；按用户存；改了立即生效；key 和渠道 key 一样用根密钥派生的子密钥加密（新用途 `web-cred`，和 `channel-cred` 互不能解）。

推荐设置界面。部署配置照旧（`--search-backend`、`web.api_key`、`MOCHY_SEARCH_*`），作为这台部署上所有用户的默认值，不改名不改义；`--search-backend` 多认 `brave`、`deepseek`、`exa`、`tavily`（第 5.1 节）。

## 4. 设置项和解析规则

设置 → 网页搜索，一个用户一份：

- **搜索方式**，三选一：
  - **自动**（默认）。
  - **模型搜索**：由一个模型用它自带的搜索去搜。承担搜索的模型二选一：“当前对话的模型”（默认），或从用户自己的模型列表里指定一个。指定的模型和对话用哪个模型无关，每次搜索都用它；主模型的渠道没有接入模型自带搜索（例如走 OpenAI Chat Completions 格式的渠道）时，用户可以在这里指一个会搜的模型，或改选下方的搜索提供商。列表只列这个用户自己能用的模型，和模型设置页同一份目录。
  - **搜索提供商**：选一家托管提供商（Brave、DeepSeek、Exa、Firecrawl、Tavily，按字母排，不设推荐），填它的 API key。
- **API key**：每家提供商各存一把，切换提供商不丢 key。只写；页面只显示“已保存”，可以清除。

每次调用 `WebSearch` 时解析（一次按主键的读，必要时加一次目录查询）：

| 搜索方式 | 用什么搜 | 不可用时 |
|---|---|---|
| 自动 | 部署配了托管提供商就用它；否则当前对话模型的自带搜索 | 见第 6 节 |
| 模型搜索 | 指定的模型；选的是“当前对话的模型”就用它 | 该模型的渠道都不会搜索；指定的模型已被删除 |
| 搜索提供商 | 用户选的提供商和用户自己的 key | 这家没填 key（不回落：用户明确选了它） |

不提供用户自填的提供商 base URL：多实例上那等于让用户指挥服务端去连任意内网地址；自建服务是运维的事，部署配置里已经有 `--search-base-url`。

## 5. 模型自带搜索

model 上下文导出一个用例：在给定模型的路由上发一次带搜索 server tool 的内部调用（沿用 `RunInternal` 的候选顺序、重试、失败切换和用量），返回命中列表。tools 里新增一个提供方 `tools/web/modelsearch`，把它包成 `web.Searcher`。依赖方向 tools（L5）→ model（L4），合法。

子调用只为搜索能力，不要模型的回答。各家的内置搜索都不给可读的正文，给的都是标题和 URL，和 firecrawl 的搜索一样，正文要另用 `WebFetch` 抓。所以：

- 指令是“用搜索工具搜这个查询并简短作答一句”；子调用统一传 `ThinkingOff`，按各模型家族梯级落到最低合法思考档（避免在 Gemini/OpenRouter 跑默认高思考，也不对 Claude 5.x Opus/Sonnet 发送会被 400 拒绝的 `thinking: disabled` 或强制 `tool_choice`）。
- 命中全部从响应里的结构化结果取，不解析回答和引用。摘要能取到就填，取不到留空。

每种协议怎么搜、命中怎么取：

| 协议 | 请求 | 命中（标题、URL、摘要） |
|---|---|---|
| anthropic | `web_search` server tool，限定次数，`allowed_domains`/`blocked_domains` 原样传 | `web_search_tool_result` 里每条结果的标题和 URL；没有摘要（正文是加密的，只有 Claude 自己能读） |
| google | `google_search` 工具 | grounding chunks 的标题和 URI；没有摘要。标题常常只是域名，URI 是 Google 的跳转链接，能打开，但不是原站地址 |
| openrouter | `plugins: [{"id":"web"}]` | 回复里 `url_citation` 注解的标题和 URL，有 `content` 就作摘要。注解由 Chat 行从回复的原始 JSON 里读（`chat_stream.go`），形状不对时记日志、回复照常 |
| openairesponses | `web_search` 工具，`max_tool_calls: 1`，`filters.allowed_domains` 原样传（工具不收屏蔽名单），`include: web_search_call.action.sources` | 先取回答里 `url_citation` 注解的标题和 URL，再取 `web_search_call` 读过的来源（只有 URL），按 URL 去重；没有摘要。没有跑搜索、或每次搜索都没完成，报失败 |
| openai、newapi | 不支持：Chat Completions 没有搜索；OpenAI 最新一代模型的搜索走 `openairesponses` | — |
| deepseek | 暂未接入：官方已为 `deepseek-flash` 提供内置 `deepseek_web_search`，但 Mochy 的 DeepSeek 渠道预设沿用 `openai` 格式、尚未适配该模型协议；本次接入独立 Search & Fetch API（见 5.1、5.2），需在“搜索提供商”里选用 DeepSeek 并配置 key | — |
| ollama | 不支持：协议里没有搜索 | — |

- google 和 openrouter 的来源跟回答绑在一起，回答只有 OK 时可能不给来源。实测结果：google（Gemini 3.8 Flash，经透传 `googleSearch` 的聚合网关原生端点）在“只回复 OK”时返回 0 条命中（输入 52 / 输出 1 token），改为“简短作答一句”后触发搜索查询并返回结构化 grounding chunks（输入 53 / 输出 88 / 思考 0 token）；因此统一改为简短作答一句，各协议跨渠道切换时共用同一指令，只为了带出来源，摘要照样不从回答里取。Anthropic 直连与 OpenRouter 实测进展见 5.3。
- 出错：anthropic 的 `web_search_tool_result_error`（例如 `max_uses_exceeded`、`too_many_requests`）报上游失败（`KindUpstream`），带上原因；搜完没有结果就按“没有命中”返回，不算错误。
- 域名过滤：anthropic 交给 provider；openairesponses 只把允许名单交给 provider，屏蔽名单在拿到命中后过滤；其他协议在拿到命中后按域名过滤。
- 候选渠道里协议不支持搜索的，这次调用跳过它；一个都不剩就报“不可用”。
- 结果格式和 firecrawl 完全相同（`domain.SearchText`），所以模型看不出后端换了。
- 这次内部调用的 token 和可计费原生搜索次数记在本轮的租约下，用途 `web_search`：`protocol` 按协议统计实际执行的搜索查询数（`anthropic` 计非错误 `web_search_tool_result` 块数、`openairesponses` 计已完成的 `web_search_call` 数、`google` 计 `groundingMetadata.webSearchQueries` 数并在缺省但有 grounding 命中时按 1 次兜底、`openrouter` 每次搜索回复计 1 次），`usage` 持久化 `searches` 并按模型配置的 `search_price` 与 token 费用一并扣费，用量接口返回 `usage.searches`。

### 5.1 托管搜索提供商

托管提供商不止一家，免得看起来只认 firecrawl。每家一个子包 `tools/web/<name>`，实现 `web.Searcher`，跑同一套 `webtest.RunSearcher`；能抓取的再实现 `web.Fetcher`。选的标准：公开的按 key 计费的搜索 API，返回标题、URL、摘要，不需要自建服务。

| 提供商 | 搜索请求 | 域名过滤 | 抓取 |
|---|---|---|---|
| Brave | `GET https://api.search.brave.com/res/v1/web/search`，key 在 `X-Subscription-Token` 头 | 没有参数：在查询里加 `site:`/`-site:`，命中再按域名过滤一遍 | 不提供 |
| DeepSeek | `POST https://api.deepseek.com/v1/tools/search`，`{"query", "count"}`（`count` 上限 50、`query` 上限 128 Unicode 字符），key 在 `Authorization: Bearer` 头 | 没有参数：按官方文档在 128 字符预算内加不带括号的 `site:a OR site:b` / `-site:`，命中再按域名过滤一遍 | 提供（5.2） |
| Exa | `POST https://api.exa.ai/search`，key 在 `x-api-key` 头 | `includeDomains`/`excludeDomains` | 提供（5.2） |
| Firecrawl | 现有（`tools/web/firecrawl`） | 现有 | 提供（现有） |
| Jina | 不提供 | — | 提供（5.2） |
| Tavily | `POST https://api.tavily.com/search`，key 按当前文档放在 `Authorization: Bearer` 头 | `include_domains`/`exclude_domains` | 提供（5.2） |

- 标题、URL、摘要都从各家的结构化结果取，摘要取各家给的片段字段（Brave 的 `description`、DeepSeek 优先 `summary` 否则 `snippet`、Exa 的摘要或高亮、Tavily 的 `content`）；没有就留空。
- 各家请求和响应的细节以实现时的官方文档为准，测试里的假上游照文档写。

### 5.2 抓取：和搜索同一套逻辑

`WebFetch` 也按用户设置在每次调用时解析，和搜索互相独立，规则同一个样子：

| 抓取方式 | 用什么抓 | 不可用时 |
|---|---|---|
| 自动（默认） | 部署配了抓取提供商就用它；否则服务端直接抓取（过拨号守卫） | — |
| 直接抓取 | 服务端直接抓取，即使部署配了提供商 | — |
| 抓取提供商 | 用户选的提供商和用户自己的 key | 这家没填 key（不回落），或 key 解不开 |

- 能抓取的提供商：DeepSeek、Exa、Firecrawl、Jina、Tavily（按字母排，不设推荐）。Brave 只搜索，Jina 只抓取，另外四家两样都做。
- key 按提供商存，一家一把，搜索和抓取共用：在抓取下给 Exa 存的 key，选 Exa 搜索时同样用它。
- 不可用时返回错误结果：`Web fetch is unavailable: <原因>. The user can choose a fetch method in Settings → Web search.`
- 部署配置：`--fetch-backend`（`MOCHY_FETCH_BACKEND`、配置文件 `web.fetch_provider`）、`--fetch-base-url`（`MOCHY_FETCH_BASE_URL`、`web.fetch_base_url`），key 来自 `MOCHY_FETCH_API_KEY` 或 `web.fetch_api_key`。不设 `--fetch-backend` 时，搜索后端能抓取就由它抓（老配置的 firecrawl 照旧搜索、抓取都走它）；设为 `direct` 时显式关闭托管抓取改由服务端直抓；抓取后端和搜索后端是同一家、又没给抓取的 key 和地址时，沿用搜索的。不认识、缺 key、名字指的那家不抓取，报告并当作没配。
- `WebFetch` 的定义不变；URL 检查（`tools/domain.FetchURL`）对每种抓取方式都先做。托管提供商替我们去连目标页，只连它自己的端点。

| 提供商 | 抓取请求 | 取什么 | 失败怎么报 |
|---|---|---|---|
| DeepSeek | `POST https://api.deepseek.com/v1/tools/fetch`，`{"url":u}`，key 在 `Authorization: Bearer` 头 | `title`、`content`（Markdown）；不报重定向地址和状态码，取请求 URL 与 200 | 非 200（状态码与响应体），或 200 返回空 `content` |
| Exa | `POST https://api.exa.ai/contents`，`{"urls":[u],"text":{"maxCharacters":N+1}}`，key 在 `x-api-key` | `results[0]` 的 `url`、`title`、`text`、`favicon` | 200 里 `statuses[0].status` 不是 `success`：取 `error.tag` 和 `httpStatusCode` |
| Firecrawl | 现有的 `/scrape` | 现有 | 现有 |
| Jina | `POST https://r.jina.ai/`，表单 `url=<u>`，`Accept: application/json`，key 在 `Authorization: Bearer` | `data` 的 `title`、`finalUrl`、`content`、`httpStatus` | 非 200，取 `readableMessage`（实测过：解析不了的域名答 422） |
| Tavily | `POST https://api.tavily.com/extract`，`{"urls":[u],"format":"markdown","include_favicon":true}`，key 在 `Authorization: Bearer` | `results[0]` 的 `url`、`raw_content`、`favicon`；没有标题 | 200 里 `failed_results` 有这一条：取 `error` |

提供商不报目标页状态时 `Status` 记 200；正文超过上限截断并标记，和 firecrawl 一样。各家共用的连接池、请求与应答处理、URL 检查和整形在 `tools/web/hosted`；抓取的共同行为由 `webtest.RunHostedFetcher` 守，各家只另测自己的请求形状和失败报文。域名过滤的规则只有一处：`web.SearchQuery.Admits`，不能自己按域名过滤的后端（Brave、DeepSeek、模型自带搜索的非 anthropic 协议）都用它。

### 5.3 真上游实测进展

- **google（已实测）**：经透传 `googleSearch` 的聚合网关 Google 原生端点直接调用 `protocol` 搜索客户端实测 `gemini-3.8-flash`。“只回复 OK”时返回 0 条命中（输入 52 / 输出 1 / 思考 0 token）；改为“简短作答一句”后触发 `googleSearch`（`webSearchQueries` 2 条）并返回 2 条结构化 `groundingChunks`（标题、跳转 URI 与站点提取均正常，输入 53 / 输出 88 / 思考 0 token），已据此统一更新 `searchInstruction`（`WebSearch` → `Router.Search` → `web_search` 用量行链路另有自动化测试覆盖）。
- **anthropic（待官方直连实测）**：已用聚合网关实测 `claude-haiku-5-5` 与 `claude-sonnet-5-5`，确认本地发出的请求体带完整的 `web_search_20250305` server tool，但该聚合网关的 Anthropic 端点未透传该 server tool（模型回复无搜索工具，输入仅 41–42 token）；`web_search_tool_result` 的线上命中与搜索结果输入 token 构成需改用官方 Anthropic key 再测一次。
- **openrouter（未实测）**：聚合网关不走 OpenRouter 的 `plugins: [{"id":"web"}]` 协议，本机也无 OpenRouter key，协议 golden 与 `url_citation` 注解解析目前由假上游测试覆盖。测法：配好 OpenRouter key 后把搜索方式设成“模型搜索”并指定该模型，调一次 `WebSearch`，确认命中数和 `web_search` 用量行。

## 6. 没有可用的搜索时

工具照样在。调用时返回错误结果，正文是事实和出路，例如：

> Web search is unavailable: the channels of model "deepseek-chat" have no built-in search. The user can choose a search method in Settings → Web search. WebFetch still works for URLs you already know.

启动时部署配置写错（后端名不认识、firecrawl 没 key）照旧报告并当作没配，服务照常启动。

## 7. 对 prompt cache 的影响

- `WebSearch` 的定义不含任何和后端、形态、渠道有关的字；所有部署、所有用户逐字相同。
- server tool 只在搜索子调用里；对话请求不会因为渠道切换多出或少掉一个工具。
- 用户中途改搜索设置，对话上下文一个字节都不变，变的只是之后搜到的东西。
- 定义里也没有日期。搜索要用的当前年月（按进程的本地时区取，部署用 `TZ` 定时区，见 `docs/architecture/06-decisions.md` D-mp49-4）记在对话的 Epoch 里：开 Epoch 时选中了 `WebSearch` 就填进 `Env.WebMonth`，Epoch 中途才选中的补一条带年月的 Delta（`run/app/loop/boundary.go` 读时钟，`run/domain/loop/context_reconcile.go` 决定写进哪里）。跨月重启的进程、跨月的两台设备拿到的工具定义逐字相同；同一个 Epoch 里年月不变，跨了月也要等下一个 Epoch 才换成新的。

**和上下文构建的接口点**（`docs/context-construction.md`）：这次删掉 `Needs.Web` 和 `WorldCaps.Web`（后来上下文构建把 `WorldCaps` 整个删了），`WebSearch` 不再随部署配置出现或消失，工具集里少了一个随环境变化的来源。搜索设置的变化不进上下文；和搜索有关、进上下文的只有上面的年月。

## 8. 改变了哪些已有行为

1. 没配托管提供商的服务器和桌面现在有 `WebSearch`，默认用对话模型的自带搜索。搜索的 token 记在那个模型的渠道上；用的是部署渠道时，费用由运维承担。负责人没有另作选择，按推荐实现：桌面开箱可用，而且用户已经为这个模型付费。另一种做法（没配时调用报不可用，用户主动选了才搜）只改解析表里“自动”那一格。
2. 这些部署升级后，web 组的工具列表多了 `WebSearch`，每个会话第一次请求缓存失效一次，之后稳定。
3. `tool.Needs.Web`、`domain.WorldCaps.Web` 删除；`GET /tools` 的 `needs` 不再有 `web` 字段（前端没读它）。
4. `GET /capabilities` 的 `web_search` 含义不变：部署有没有给默认托管后端。
5. 配了 firecrawl 的部署上，用户可以改用别的提供商、自己的 key 或模型搜索；没改的用户行为不变。
6. 部署配置的 `--search-backend` 多认 `brave`、`deepseek`、`exa`、`tavily`；新增 `--fetch-backend`（`deepseek`、`exa`、`firecrawl`、`jina`、`tavily`）。不设它时，搜索后端能抓取就由它抓：老配置的 firecrawl 行为不变；`deepseek`、`exa`、`tavily` 作搜索后端时也替部署抓取。
7. 用户在设置里能选抓取方式（5.2），默认“自动”，和升级前的行为一样。

## 9. 改动落点

- **model**：内部调用加“带搜索”选项；`protocol` 按协议挂 server tool、取命中；Claude 行解析 `web_search_tool_result` 及其错误块（`claude_search.go`，不涉及引用），Chat 行在搜索时保留 `url_citation` 注解（`chat_stream.go`）。
- **tools**：`tools/web/modelsearch` 提供方；`tools/web/brave`、`tools/web/deepseek`、`tools/web/exa`、`tools/web/jina`、`tools/web/tavily` 五个托管提供商（DeepSeek、Exa、Tavily 搜索和抓取都做，Brave 只搜索，Jina 只抓取）；`tools/app` 的设置用例和每次调用的解析；新的 `tools/data`（表 `web_settings`：owner、搜索方式、模型、搜索提供商、抓取方式、抓取提供商；表 `web_keys`：owner、提供商、加密的 key；SQLite 和 PG 各一份迁移）；`tools/httpapi` 的 `GET/PUT /tools/web-settings`（`host/compat` 薄转发为 `/api/v1/tools/web-settings` 供当前前端调用）；`toolrt.Scope` 带上本轮的模型。
- **host/wire**：派生 `web-cred` 子密钥；把部署默认的搜索、抓取提供商交给解析用例。`cmd/server` 解析 `--fetch-backend` 等新配置；`cmd/desktop` 不改。
- **web**：设置页加“网页搜索”一节。不可用的选项原地遮住，不让布局跳。
- **文档**：本文；`docs/desktop-first-release-plan.md` 4.4；`docs/architecture/02-seam-07-tools.Web（tools 自持端口）.md`；`docs/decisions.md`。

## 10. 怎么证明它对

- 工具定义：不同部署配置、不同用户设置下组出来的 `WebSearch` 定义逐字相同；普通对话请求的报文在三种协议上和改动前逐字节相同（`protocol` 的协议 golden）。
- 搜索子调用：每种支持的协议各一条请求 golden（server tool 在、形状对），各一条响应解析用例（回答只有 OK 时取出命中、域名过滤、错误块）；每种支持的协议用真上游各跑一次“回 OK 还给不给来源”，结果记进第 5 节；不支持的协议被跳过；全部跳过时报不可用。
- 解析规则：第 4 节和 5.2 节的表逐格一条用例，包括“选的提供商没 key 不回落”“指定的模型被删除”“指定的模型和对话模型不同时用指定的”“直接抓取无视部署的提供商”“一家选作搜索和抓取时一把 key 两处用”。
- 托管提供商：搜索的每家跑 `webtest.RunSearcher`，另测请求形状（端点、key 所在的头、域名过滤参数）；抓取的每家测请求形状、字段映射、截断、提供商报的失败、非法请求不发、取消。
- 部署配置：`webBackends` 的表逐格一条（含老配置 firecrawl 不设 `--fetch-backend` 时仍由它抓取）。
- 设置存储：两个引擎各跑一遍存储用例；库里查不到明文 key；换一个子密钥用途解不开。
- HTTP：key 只写不回显；清除 key；非法方式报 400。
- 端到端：桌面形态的栈（不传任何搜索配置），用假的 anthropic 上游跑一次真 `WebSearch`。
- 前端：设置页的 Vitest 不在本机跑，推送后交给 CI。

## 11. 代价

- 一次模型自带搜索 = 一次额外的模型请求。输出限制在一句简短回答，体量很小（实测 Gemini 3.8 Flash 一次为输入 53、输出 88、思考 0 token）；主要成本是搜索结果的输入 token（Anthropic 一次通常几千）和 provider 的按次搜索费。Anthropic 官方直连与 OpenRouter 的真上游 token 构成仍待测（5.3）。
- 每次 `WebSearch`、`WebFetch` 调用多一条读设置的 SELECT（设置连同两家 key 一条语句取回），指定了搜索模型时再加一次目录查询；每轮的语句数、事务数不变（`difftest/load/budget.json` 不动）。
