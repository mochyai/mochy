# 模型协议与上游差异

各家模型 API 的线格式、思考参数、流式细节，以及经网关和中转转发时的通用规律。路径相对仓库根目录。

先说清楚两点：

- 模型行为变得很快。下面带日期的条目都是当时的观察，用之前要重新确认。
- “网关”指一切夹在我们和模型厂商之间的服务：聚合网关、中转站、云厂商托管的第三方模型。它们的行为各不相同，同一家网关也会换上游。下面只写成“部分上游会……”，括号里注明观察到的协议家族。我们不按渠道写特判。

当前代码（`model/data/protocol/`）每种格式一行：Chat Completions 系（openai、deepseek、ollama、newapi）和 OpenRouter 建在官方 openai-go 的 chat completions 服务上，OpenAI Responses 建在它的 responses 服务上，Anthropic 建在官方 anthropic-sdk-go 的 message 服务上，Gemini 只用 genai 的类型、请求和回复自己收发。各行的流都由我们自己的分帧器读。

## 通用规律

### SDK 没有“完整端点”配置，只能在 transport 里改 URL

- 事实：各家 Go SDK（OpenAI、Anthropic、genai）都只能配 base URL，不能配完整端点；但都接受注入的 `HTTPClient`（OpenAI 和 Anthropic 另有 middleware）。Gemini 的模型名在 URL 路径里，流式请求是 `…/models/{model}:streamGenerateContent?alt=sse`。
- 后果：要接路径不标准的网关，只靠 base URL 拼不出来。
- 我们的处理：`model/data/protocol/codec/endpoint.go` 的 `WithEndpoint` 在这次请求的 transport 上把 SDK 拼出的 URL 换成配置的完整端点，`{model}` 和 `{method}`（冒号后面那段，比如 `streamGenerateContent`）按请求填入，SDK 加的查询参数（如 `alt=sse`）保留。只包这一次请求的 transport，不碰全局（见 [go-runtime.md](go-runtime.md) 的 DefaultTransport 一条）。
- 适用：2026-11 各 SDK 版本。

### 中途断流和空响应要先重测再定性

- 事实：部分上游会偶发中途断开（`response broke off: unexpected EOF`）或者返回空响应，重测多次又全部通过。
- 后果：单次失败就下结论，会把网关抖动当成协议或代码问题去修。
- 我们的处理：失败先按类别分类（`model/domain/failure.go`），由 `model/domain/decide.go` 的 `Decide` 统一决定重试、换下一个候选或停止。流中途断流时按 `model/app/call.go` 的流中断保留/重来规则处理：已完整收到的工具调用前缀保留，被替换的非空旧输出折叠归档而不与新尝试拼接（见 [被替换的输出](../interrupted-output.md)）。排查时单次失败一律重测。
- 适用：2026-10 观察，多家网关都有。

### 大的工具参数输出会被部分上游断开

- 事实：部分上游在模型输出很大的工具参数时会断开连接：强制 tool_choice 输出大 JSON，或者大的 Write/Edit 调用，客户端一直收不到 `input_json_delta`，113–168 秒后断开。同一个上游上，纯文本流和长思考流（462 秒、3.1 万 token）都能完整跑完（Anthropic 协议，用 curl 对照实验确认）。
- 后果：长时间没有任何增量，最后断开，看起来像模型卡住了。
- 我们的处理：没有代码层面的处理。让模型分多次写大文件，不要一次输出超大的工具参数。
- 适用：2026-10 观察。

### 同一参数，不同网关的校验不一样

- 事实：同一个上游参数，有的网关直接透传给上游并报错，有的网关自己过滤掉或者放进白名单不报错（Gemini 协议的 `responseModalities` 含 AUDIO 时观察到）。会切换上游的聚合网关，同一个测试前后结果也不同（同一测试 48/48 和 5/6）。
- 后果：换一家网关复现不出来，就误以为问题不存在；A/B 对比结果互相矛盾。
- 我们的处理：复现上游报错时，用出问题的那一家；做对比时记下响应里的 `model` 字段，区分实际落到了哪个上游。
- 适用：2026-10 观察。

### 带工具的请求偶发 400 说工具名非法

- 事实：部分上游对带 tools 的请求会随机返回 400，说 `tools[0].….name is invalid`。同一个请求发 8 次，大约一半失败。
- 后果：容易误以为是我们生成的工具 schema 有问题。
- 我们的处理：没有专门处理，重试可以过。判断是不是我们的 schema 问题，先把同一请求重发几次。
- 适用：2026-10 观察（GLM 模型，Chat Completions）。

### 流式“成段到达”多半来自上游

- 事实：线上抓包核实过：后端写出每个 SSE 事件，比收到上游对应的包只晚 p50 1ms、p90 22ms。用户看到的一段一段到达，来自上游本身。部分上游的 https 入口还会按字节攒批，事件少的流（比如 Gemini）会憋到最后一次全出，同一网关的 http 入口则逐事件到达。
- 后果：看到流式卡顿就去查后端，方向错了。
- 我们的处理：归因时看 SSE 事件自带的后端时间戳，区分上游段和网络段。判断一个渠道是不是真流式，http 和 https 分别测。
- 适用：2026-10 观察。

### 浏览器直连执行要求上游开 CORS

- 事实：有的上游不返回 CORS 头。
- 后果：在浏览器里直接请求上游的执行方式用不了这类上游。
- 我们的处理：这类渠道走服务端或用户电脑执行。
- 适用：通用。

### 上下文超长只能靠错误文本识别

- 事实：各家对“输入超出上下文窗口”的报错没有统一错误码，只能认错误文本，比如 `context_length_exceeded`、`exceeds the context window`、`maximum context length is`、`prompt is too long`、`input_too_large`、`input token count exceeds the maximum`。网关还会改写成自己的文案（`context window is full`、`input token limit is`、`range of input length should be`）。
- 后果：认不出的超长错误会当成普通失败，不会触发上下文压缩，还可能被换渠道重试。
- 我们的处理：`model/domain/failure.go` 里的小写短语表归到 `FailContextOverflow`，这一类不切换渠道。遇到认不出的，往表里加新短语。
- 适用：2026-11 的短语表。

### 一条“看不到图”的回复会污染后续轮次

- 事实：历史里只要有一条助手回复说“看不到图片”，后续的模型会顺着说看不到，换模型、重试都去不掉。
- 后果：排查看图问题时，会被历史误导成“这个模型也不支持图片”。
- 我们的处理：没有代码处理。排查看图问题先看历史里有没有这种回复；用户侧从带图的消息分叉、编辑，或者新开会话。
- 适用：通用。

### 模型如何读取历史附件

- 默认沿用存储的短期签名链接或内联数据。只在发送时转换附件，不改会话历史和浏览器的取图方式。
- 要启用稳定链接，把 `server.base_url` 设为上游能访问的公网 HTTPS 地址，并显式设置环境变量 `MOCHY_MODEL_ATTACHMENT_KEY`，使用至少 32 字节的专用随机文本。多实例须共用同一地址和密钥。
- 只有已提交且有对象 ID 的附件才生成稳定链接。没有 ID 的旧文件仍用公网可达的存储签名链接或内联。关闭功能或更换密钥后，原稳定链接失效，续聊时按新配置重新生成请求。
- 稳定链接不自动过期，拿到链接的人可以读取并转发。请求录制和代理日志可能留下完整链接，分享前要脱敏。上游每次取文件都经过后端，重复下载会增加出口流量。
- 2026-10 观察到部分上游收到 `source.type=url` 的图片会直接丢掉，不报错也就无法触发重试。这类渠道可开 `inline_images` 优先内联图片。工具结果里的存储图片始终内联。
- 非图片用户文件单独处理。存储的文件在 Responses 中可以发链接或内联原件，在 Gemini 中只内联。当前渠道不支持文件，或只支持内联而原件超过 10 MiB 时，按既有切换策略尝试可用渠道。当前用户的新文件无法交付时明确报错。历史文件尽量原样发送，实在无法发送就在原位置写明省略，历史本身不变。内部通知不算新一轮用户输入。
- 只有请求使用了模型附件链接，且错误文本或上游错误响应体包含大小写完全相同的 `Cannot fetch content from the provided URL` 时，才触发拒链处理。其他报错沿用普通失败策略。上游没有说明哪个链接失败时，图片和文件混发的请求先改为内联图片。如果当前图超出拟合限制，发送前只再试一次保留图片链接、内联文件的组合。只剩一种链接仍被拒，就停用该类链接。重试受原渠道预算约束。
- `TestWirePrefixMediaProjection` 在五种支持图片链接的格式上实测 SDK 发出的消息数组。同一段历史用纯文本、固定链接或相同内联数据重复发送，各自逐字节一致。只改查询参数或切换链接和内联，首个差异都在图片块内。回环测试无法判断上游是否命中提示缓存。

### 流式用量帧是累计快照，输入、输出和思考都可能向下修订

- 事实：五条协议行的流式用量都不是增量（delta），而是累计快照或终帧全量。网关常在首帧报估算输入、尾帧给真实输入和缓存拆分；部分官方流式也会在终帧向下修订计数（2026-11-29 一次流式出图实测中，`STOP` 终帧将 `thoughtsTokenCount` 从 1626 修订为 447、`totalTokenCount` 从 1955 修订为 776，而 `candidatesTokenCount` 保持 321）。
- 后果：按字段跨帧取 `max` 会把首帧估算和尾帧缓存拆分拼错位，或在终帧回落时锁死中间峰值、多计输出；无输入帧发生回落时若保留旧的 `TotalTokens`，还可能触发 `model/app.billable` 的 `Total >= prompt + output + reasoning` 条件而重复计一次思考。
- 我们的处理：`model/app.MergeUsage` 对输入侧与输出侧对称按最新报告整组替换——`PromptTokens > 0` 时整组替换输入、缓存明细和 `TotalTokens`，`CompletionTokens > 0` 或 `ReasoningTokens > 0` 时整组替换输出与思考明细；空帧或单侧帧保留另一侧。仅带输出且不带输入的帧在发生输出或思考向下修订时丢弃陈旧 `TotalTokens`（否则保留高于 `prompt + output` 的总计），最后统一保证 `TotalTokens >= prompt + output`。
- 适用：2026-11 观察，全部五条协议行（`model/app/usage.go`）。

### 流式用量已返回，下一帧读取失败

- 事实：Chat Completions 的最后一个用量帧可以只有 token 数。若下一帧损坏，客户端必须先交付已收到的用量再返回读错误，否则失败尝试会漏扣余额。
- 后果：把只有用量的帧缓存起来、遇到读错误时丢弃，会导致失败尝试漏计费。
- 我们的处理：Chat 行自己分帧，每帧的用量先单独发出，再判错误（`model/data/protocol/chat/chat_stream.go`）。
- 适用：Chat Completions 协议行。

### Chat Completions 的工具消息只能带文字

- 事实：Chat Completions 协议里 role=tool 的消息只收文本，不能带图片。
- 后果：工具结果里的截图、读取的图片发不过去。
- 我们的处理：`model/data/protocol/codec/toolimages.go` 的 `hoistModel`：工具结果保留文字，图片移到紧跟在这组工具结果后面的一条 user 消息里，这样工具结果仍然紧挨着它的调用。
- 适用：Chat Completions 协议。

### 厂商私有字段不能跨端点带

- 事实：思考签名、`thought_signature` 这类字段由产生它的端点签发，换一个端点或模型就可能验不过。
- 后果：带着别的端点的私有字段去请求，可能直接 400，且之后这个会话每次都挂。
- 我们的处理：`model/data/protocol/codec/origin.go` 的 `originModel` 给每条输出记下产生它的端点；发请求时，来自别的端点的消息去掉私有字段。
- 适用：通用。

### 回复里正文总在工具调用之前

- 事实：在 448 次录制里，同一次回复从没出现过“先工具调用、后正文”。DeepSeek 的工具调用开头有时会插在一句话最后几个字之前到达，语义上仍是先说后调。
- 后果：按到达位置把提示挂在工具卡上方，会挂错位置。
- 我们的处理：按“先正文、后工具”的语义排列，不按到达位置。
- 适用：2026-10 观察。

## 思考参数

### 各家的思考档位（2026-11 官方文档）

- 事实：
  - Claude 5.x：adaptive 思考加 `output_config.effort` low..max。只有 Haiku 能关，关要显式发 `thinking: {type: "disabled"}`；Opus、Sonnet 拒绝 disabled。Haiku 5.5 只收 adaptive，拒绝 budget；Haiku 4.5 反过来只收 budget。
  - OpenAI：多数推理模型 none..max。GPT-6 Astra、GPT-6.1 Sol 是 low..max，不能关（Sol 收 none 但照样推理）。GPT-6 Luna 在 Responses 上 none..max，在 Chat Completions 上只到 xhigh，拒绝 max。
  - Gemini 3.8 Flash 和 4 Argon：`thinking_level` low/medium/high，不能关，发 MINIMAL 返回 400。
  - DeepSeek V4：`thinking.type` enabled/disabled，加 `reasoning_effort` low/high/max。
  - GLM 5.3：一直思考，effort low/high/max，不发时默认 max。
  - Kimi K3：一直思考，effort low/high/max，默认 max。
  - Grok 4.6+：不能关，effort low..xhigh。
  - MiniMax-M3：`thinking.type` adaptive/disabled，没有 effort。
  - Qwen 3.8 Max/Flash：`enable_thinking` 开关，加 `thinking_budget` 上限，没有 effort（effort 只给 Omni）。
  - 豆包 Seed 2.x：`thinking.type` enabled/disabled，effort minimal..high，xhigh 和 max 按 high 处理。
  - MiMo V2.6：`thinking.type` enabled/disabled，没有 effort。
- 后果：按模型名猜参数会发错，轻则静默无效，重则 400。
- 我们的处理：家族和官方档位表在 `model/domain/family.go`，`Family.Levels(format)` 给出协议可发送的档位，接口和请求编码共用；自定义阶梯优先。Chat Completions 的字段编码在 `model/data/protocol/codec/chatthinking.go`（`chatFamilies`）。显式 `auto` 保留到编码层，有自动模式的家族发送对应参数；未设置仍按模型配置的默认值处理。只按最新一代写，不为旧代际按名字留分支。
- 适用：2026-11-01 查的官方文档。新模型发布后要重查。

### 档位用词不统一

- 事实：除了 none..max 这一串，只有 DeepSeek 官方多一个 `ultra`，它是 max 的别名；部分网关收到 `ultra` 直接 400。方舟豆包的 `minimal` 等于关思考，`none` 被当成 minimal，同一个词意思不同。`thinking.type`、`enable_thinking`、`thinking_budget`、`reasoning.mode` 是模式开关，不是档位。
- 后果：把 ultra 当成独立档位发出去会 400；把豆包的 minimal 当成“最低档思考”会把思考关掉。
- 我们的处理：内部只用 none..max 这一串档位，界面上的 “Ultra” 只是 max 的显示名，发出去的是 max。
- 适用：2026-11 官方文档。

### 走非原生协议时思考参数会有损转换

- 事实：同一个模型经网关走非原生协议时，思考参数会被有损转换（2026-11 探针实测一家聚合网关）：Gemini 走 Chat Completions 分档保留；Claude 走 Chat Completions 被压成开/关两档；GPT 走 Anthropic Messages 时所有思考参数都无效。部分网关收任何 none..max 的值，超出模型官方档位的多数静默就近处理，直接透传给上游的会被上游拒；Claude 走 Chat Completions 时连乱写的值都返回 200。
- 后果：界面上给了五档，实际只有两档起作用，用户看不出来。
- 我们的处理：档位表按“家族 × 协议”给出，没有官方依据的协议上不给档位。旧系统做法：claude 家族只在 anthropic 格式上有档位，gemini 家族只在 google 格式上有档位。按家族不看渠道、跨协议补齐档位，目前是代码缺口。
- 适用：2026-11 观察。

### 有的模型标“可关”其实关不了

- 事实：Kimi K3 一直思考，部分聚合平台把它标成可关是错的。部分托管 Kimi 的平台上，关思考会报 temperature 相关的错误。
- 后果：发了关思考，要么无效，要么报一个看起来和思考无关的错。
- 我们的处理：以厂商官方文档为准，Kimi 家族在档位表里没有 off。
- 适用：2026-11 观察。

### OpenRouter 用一个统一的 reasoning 字段

- 事实：OpenRouter 对所有模型统一用 `reasoning: {effort | max_tokens | enabled | exclude}`，`GET /api/v1/models` 公开每个模型的 `reasoning.supported_efforts`、`mandatory`、`default_effort`；模型不支持的档位它自己就近映射。Claude 的 effort 它按 max_tokens 的比例换算成 budget（max/xhigh 0.95、high 0.8、medium 0.5、low 0.2、minimal 0.1）。它公开的档位和我们的家族表基本一致。
- 后果：给 OpenRouter 再按别的协议发一套思考字段是多余的。
- 我们的处理：`model/data/protocol/chat/chat_openrouter.go` 的 `openRouterReasoning`：档位先落到家族官方档位，off 发 `enabled: false`，没有 effort 词的家族只发 `enabled`。
- 适用：2026-11 文档。

## Anthropic（Claude）

### 不发 thinking 字段不等于关思考

- 事实：当前 Claude 模型不发 thinking 字段时仍会思考。Opus、Sonnet 收到 `thinking: {type: "disabled"}` 返回 400，只有 Haiku 收。另外，不发 thinking 时，部分上游会把模型的思考当成 `text_delta` 混进正文流（Anthropic 协议流式，官方链路没有这个问题）。
- 后果：以为“不发就是关”，结果模型照样思考；遇到会漏思考的上游，思考内容直接出现在回复正文里。
- 我们的处理：`model/data/protocol/anthropic/claude.go` 的 `claudeThinking` 统一处理：解析为 `off` 时显式发 `thinking: {type: "disabled"}`，其他情况（含未设置和 `auto`）一律发 `adaptive`（Opus/Sonnet 档位表里没有 `off`，选“关”会落到 `low`），有 effort 的家族写入 `output_config.effort`。即使这样，部分上游在关档时仍会漏，只能等上游修。
- 适用：Claude 5.x，2026-11。早先的观察记录写过“关思考就是不发 thinking 字段”，和官方文档、旧系统代码都对不上，以代码为准。

### adaptive 的 display 默认不给思考文本

- 事实：Claude 5 系列 adaptive 模式的 `display` 默认是 omitted：回复里有签名，但思考文本是空的。
- 后果：思考过程存不下来。曾经线上一天 79 条回复都有签名，没有一条有思考文本。
- 我们的处理：`model/data/protocol/anthropic/claude.go` 的 `claudeThinking` 发 `adaptive` 时显式设 `Display: "summarized"`。
- 适用：Claude 5.x，2026-10。

### 思考签名：只验签名，伪造会毒死会话

- 事实：上游只验思考签名，不验思考文本；签名跨模型、跨网关都能通过。伪造的签名在官方链路上返回 400，而且这个会话之后每次请求都会挂。部分上游根本不验签名，部分上游在流式时不返回签名（观察到的是 Haiku）。
- 后果：不能自己编签名或者改写带签名的思考块；在不验签的上游上测通，不代表官方链路能过。
- 我们的处理：私有字段按端点隔离（见上文“厂商私有字段不能跨端点带”），不构造签名。
- 适用：2026-10 观察。

### max_tokens 必填，加上输入不能超过窗口

- 事实：Messages API 要求必须发 `max_tokens`，并且输入长度加 `max_tokens` 不能超过上下文窗口，否则返回 400：``input length and `max_tokens` exceed context limit: A + B > C``。
- 后果：长对话后期，固定的 max_tokens 会让请求直接失败。
- 我们的处理：Claude 行从这条错误里解析出数字（`claudeFit` → `app.OutputTooLong`），把 max_tokens 缩到窗口剩下的空间再重试一次，剩余太少就放弃（与旧系统相同）。
- 适用：Anthropic Messages API。

### 流式用量按输入、输出各取最后一次有效报告

- 事实：Anthropic 流式在 `message_start` 里给输入用量，在 `message_delta` 里给最终的累计输出用量。部分网关在 `message_start` 里的输入数是估算值，`message_delta` 或晚到的 `message_start` 才给真实数和缓存读写的拆分。部分 SDK 版本的 TotalTokens 停在 `message_start` 时的旧值。
- 后果：按 `message_start` 记用量和缓存命中率，数字是错的。
- 我们的处理：协议行逐帧如实发出 `message_start` 和 `message_delta` 的用量快照，并由输入与输出之和算出本帧的 `TotalTokens`（`claude_stream.go`）；跨帧合并统一交由 `model/app.MergeUsage` 按输入、输出两侧各取最新有效报告（见「通用规律」），`claudeModel.Generate` 的 `collectStream` 复用同一函数。
- 适用：2026-10 观察，2026-11 统一至 `MergeUsage`。

### 一个回复可以有多个思考块，回放要原样

- 事实：当前 Claude 5.5 型号在 adaptive 模式下，推理块和“进度更新”块各自独立、各带签名，进度更新紧贴在它引出的工具调用前面，只挂客户端工具也一样；推理被安全编辑时返回 `redacted_thinking`，和 display 无关。回放时编辑、重排、部分丢弃思考块（含 redacted）返回 400；整轮不发思考可以接受，模型失去那段推理；历史里只能省掉最老的、最新的或全部，保留的一段要连续。（官方 thinking 文档的 progress updates、redacted thinking、preserving thinking blocks 各节，Opus 5.5 迁移指南，change-tools-or-instructions 的 leave out thinking 一节）
- 后果：把多个块的思考文本和签名各自拼起来、丢掉 redacted、只发其中一部分，下一轮都会 400。
- 我们的处理：常见的单块回复仍只存签名（`_eino_claude_thinking_signature`）。其余回复按块的顺序存进 runtime-only 的 `claude_blocks`，原样发回；回放不了的回复（缺签名、有被跳过的块、带引用、内容被替换过）记 Lost，请求时它和更早的回复都不发思考，不留中间的洞（`claude_blocks.go`）。这条保证只对新写入的记录成立：旧版本把多个块的签名拼在一起存进签名键，读出来和单块记录分不出，照旧发送。
- 适用：Claude 5.x，2026-11 文档。

### 参数为空的调用会重复发 `{}`

- 事实：参数为空的工具调用，流里可能重复发恰好是 `{}` 的参数片段，拼起来是 `{}{}`。
- 后果：参数解析失败，调用失败。
- 我们的处理：一个调用还没发出任何参数时，丢弃恰好是 `{}` 的片段；参数中间的 `{}` 片段照常保留（旧客户端会把它也丢掉，拼出非法 JSON）。
- 适用：沿用旧客户端（eino-ext claude）注明的行为。

### SDK 的流解码器

- 事实：anthropic-sdk-go 的 `ssestream` 只在空行处派发事件，EOF 前缺尾部空行的最后一个事件会被丢掉；它按 `event:` 名分派，只发 `data:` 的上游拿到 0 个事件；它不校验 Content-Type。解码器和 openai-go 同源，非法 UTF-8 原样保留，超出 int64 的计数回绕后仍报有效。（v1.56.0 实测）
- 后果：截断和完整在流尾分不开；只发 data 的网关拿到空回复。
- 我们的处理：Claude 行和 Responses 行一样，自己分帧（`sse.go`），解码前替换非法 UTF-8，按原始 JSON 校验计数；收到第一个带 stop_reason 的帧回复才算完整，之前流断判中断。
- 适用：anthropic-sdk-go v1.56.0。

### 升级 anthropic-sdk-go 时

- 事实：v1.84 起，直接构造的 MessageService 每次请求也会走 OpenTelemetry：读 `ANTHROPIC_OPEN_TELEMETRY*` 环境变量，没有 provider 时也先序列化请求参数；有 provider 时，绕过 SDK 的流解码器读 body，会把每次成功的调用标成 Error。
- 我们的处理：现在锁在 v1.56.0。升级时构造服务要加 `option.WithoutOpenTelemetry()`，并用请求 golden 的 JSON 语义对照确认请求不变。
- 适用：anthropic-sdk-go v1.84.0 及以后。

## OpenAI

### GPT-6.3 Astra、GPT-6.2 Astra 和 Sol

上下文窗口均为 1,050,000 tokens，支持 low、medium、high、xhigh、max 五档思考。使用工具调用时走 Responses API。[OpenAI 模型目录](https://developers.openai.com/api/docs/models) · [迁移指南](https://developers.openai.com/api/docs/guides/latest-model)

### GPT-6 Luna 的 Chat Completions 有两个限制

- 事实：GPT-6 Luna 走 Chat Completions 时不收 `reasoning_effort=max`（Responses 收）；而且在 Chat Completions 上只有 `reasoning_effort=none` 时才能调用函数。
- 后果：统一给 max，Chat Completions 请求会被拒；思考开着时工具调用不可用。
- 我们的处理：`model/domain/family.go` 的 `Family.Levels` 在 Chat Completions 上给出到 xhigh 为止的档位，在 Responses 上给出整套官方阶梯，档位接口按第一候选渠道的协议返回，请求编码使用同一规则。Chat Completions 上思考开着就不能调工具这一点，当前没有处理；GPT 渠道应当走 Responses。
- 适用：2026-11 官方文档。

### 缓存命中数有两种字段名

- 事实：OpenAI 协议的缓存命中在 `usage.prompt_tokens_details.cached_tokens`；DeepSeek 官方用的是 `prompt_cache_hit_tokens`。部分网关只返回前者。旧版 eino-ext deepseek 客户端（v0.1.2）只读后者。
- 后果：用只读一种字段的客户端统计，缓存命中率会显示为 0。
- 我们的处理：DeepSeek 走 Chat Completions 行（见下文）。标准字段 `cached_tokens` 大于 0 时用它，否则读 `prompt_cache_hit_tokens`：重写用量的网关会在 DeepSeek 的真实命中数旁边写出 `"cached_tokens":0`（new-api 就会），合法的上游不会一边报 0、一边报命中（负责人 2026-11-29 定）。2026-11 之前的历史数据没有读后者，不能用来评估缓存命中率。
- 适用：2026-10 观察。

### Responses 无状态调用要自己带回推理

- 事实：`store:false` 时服务端不留回复，下一轮引用不到上一轮的推理条目；要续上推理，得在请求里带 `include: ["reasoning.encrypted_content"]`，再把每个推理条目连同它的 id、摘要和密文原样发回。流式时，完整的密文只在 `response.output_item.done` 里，`output_item.added` 里的可能不全。一次回复可以有多条推理和多条正文（正文带 `phase`：commentary、final_answer），回放要按原顺序。只给档位不给 `reasoning.effort` 时，上游按模型默认档思考；要关思考得显式发 `"none"`。
- 后果：只回放可见正文，模型每轮都从零思考；把多条推理并成一条或丢掉 phase，回放就和原回复对不上（旧系统事故 #177）。
- 我们的处理：Responses 行每轮发完整历史、`store:false`，从不发 `previous_response_id`。回复的条目按顺序存进 runtime-only 的消息级 Extra（`openai_responses_items`），同 origin、同端点时原样回放；跨 origin 或换端点切换时，剥离加密推理和上游私有 `id`/`status`，但保留每条正文原有的 `phase`（`commentary`/`final_answer`）与工具调用的穿插顺序；同样地，Claude 的块骨架（`claude_blocks`）在跨渠道切换时剥离思考签名与加密思考块后，也保留正文与工具调用的穿插顺序，经由共用的非思考穿插序列提取在 Claude、Responses 与 Gemini 之间互切时按同一顺序投影（Gemini 无该 reply 自身签名时同步保持交替 `text` 与 `functionCall`，仅首个调用补占位签名）；跨到 Chat 系与 Gemini 时，多部件输出里的明文思考也会提取保留（Gemini 仅在有非思考体且无逐块签名绑定时带入前导思考）。没有对应 Extra 的旧回复只回放可见正文和工具调用。思考门控按“非推理模型不发、解析为 none 发 none、未设或 auto 不发档位但要摘要和密文、具体档位全发”。
- 适用：2026-11 官方文档与 SDK v3.91。

### Responses 的系统指令与注入消息走 `developer` 角色

- 事实：GPT-6.2 及之后型号走 Responses API 时，顶层 `instructions` 是与有状态续接配套的单轮临时指令槽，服务端拼在 `input` 之后，因此会错过前缀缓存，每轮按未缓存全价计费。同时 Responses 的 `input` 原生支持在任意位置发送 `role: "developer"`（含多模态内容），而 Chat Completions 渠道背后常挂着不认 `developer` 或拒收中途系统消息的第三方模型与网关。
- 后果：把系统提示词放在顶层 `instructions`，每轮都会重复按未缓存输入计费；把所有注入统一切成 `developer`，会弄坏 Chat Completions 兼容通道。
- 我们的处理：Mochy 的内部消息模型保持厂商中立，在内存里原生以 `msg.RoleDeveloper` 表达由系统/harness 自身发出的注入节点与指令（对应存储层的 `wire.RoleInjection`，包括上下文快照、变更增量、文件变更提醒、待办提醒以及压缩总结请求指令 `CompactionPrompt` 等），由各协议出口各自投影：Responses 行从不设置顶层 `instructions`（并在 `responsesManaged` 保留该字段拒绝渠道参数覆写），把系统提示词（`schema.System`）与 `msg.RoleDeveloper` 在 `input[]` 中原位投影为 `role: "developer"`；Chat Completions、Claude、Gemini 等无全位置/多模态 `developer` 语义的协议在协议出口投影为 `user`。带 `content="data" trust="untrusted"` 的后台任务/监控通知和压缩摘要交接（`Handoff`）在源头上就是用户/交接类消息，全协议保持 `role: "user"`，避免外部不可信数据获得 `developer` 指令权重。
- 适用：2026-12 实测、OpenAI Responses API 官方文档与前缀缓存机制核对。

### Responses 的函数工具默认严格

- 事实：Responses 的 function 工具 `strict` 缺省为 true，严格模式要求每个属性都必填。
- 后果：带可选参数的工具会被拒，或者模型被迫给每个参数造值。
- 我们的处理：显式发 `strict:false`；没有参数的工具发空对象 schema。
- 适用：2026-11 官方文档。

### SDK 的 SSE 解码会误判网关的流

- 事实：openai-go v3.91 的 `ssestream.Stream` 只要事件 JSON 顶层有 `error` 键（`null` 也算）就提前结束；它的 `Decoder` 在 EOF 时丢掉没有尾随空行的最后一个事件（符合 SSE 规范，但有网关不发尾随空行）。官方流的错误都在 `type:error` 事件或 `response.error` 里。
- 事实（续）：SDK 的 JSON 解码（基于 gjson）把字符串里的非法 UTF-8 原样保留（`encoding/json` 会换成 U+FFFD），把超出 int64 的整数静默回绕成别的值、仍报告有效（实测 99999999999999999999999 → 200376420520689663）。
- 后果：发 `"error":null` 的网关一个事件都读不到；缺尾随空行时 `response.completed` 丢失，回复被判成中断。非法 UTF-8 进历史会让 PG 写入失败；回绕的 token 数会被当成真实用量计费。
- 我们的处理：四行（Responses、Claude、Chat 系、Gemini）共用自己的分帧器 `sseReader`（EOF 时交出待发事件，不对 error 键做判断），错误语义由各行的事件状态机决定。事件和非流式回复在解码前先把非法 UTF-8 换成 U+FFFD；token 数按原始 JSON 读，四行一套规则（`usageCounts`），越界或不是整数判回复失败。
- 适用：2026-11 SDK 源码与内存 HTTP 复现。

### 网关不一定实现了 Responses 协议

- 事实：部分网关只对一部分模型实现了 `/responses`，其他模型走它返回 500 `convert_request_failed`。
- 后果：同一个网关，换个模型 Responses 协议就不通。
- 我们的处理：测 Responses 协议时用确认支持的模型。
- 适用：2026-10 观察。

## Gemini

### Nano Banana 3 的上下文与思考档位

`gemini-nano-banana-3` 输入上下文窗口为 131,072 tokens，支持 minimal、medium、high 三档思考（默认 medium），支持 14 种宽高比及 1K/2K/4K 分辨率。

### Neon 的上下文与思考档位

Neon 的输入与输出共用 1,048,576 tokens，支持 low、medium、high、xhigh。省略思考档位时，上游默认使用 high。[Google 模型说明](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-4-neon)

### Helium 与 Hydrogen 的思考档位

- `gemini-helium` 的上下文窗口为 1,048,576 tokens，档位沿用 `gemini-4-hydrogen`（low、medium、high、xhigh）；默认目录已将 `gemini-4-hydrogen` 替换为 `gemini-helium`，`thinking_families` 同时保留 `gemini-4-hydrogen` 与 `gemini-helium` 的档位匹配以兼容已有个人目录。Google 原生请求通过 `thinkingConfig.thinkingLevel` 传递，模型名不变。其他 Gemini 的已有档位保持不变。
- 依据：[官方模型说明](https://aistudio.google.com/docs/models/gemini-4-hydrogen)（2026-11-17 核对）与 `generativelanguage.googleapis.com/v1beta/models`（2026-12-29 核对：`gemini-helium` 输入 1,048,576、输出 65,536、`thinking=true`，API 元数据不枚举具体档位名）。默认目录的 `qwen3.8-max` 同时更新为 `qwen4-max`；桌面、单机和多实例使用同一份目录，已有个人目录按原规则独立保存。

### 必须走原生协议

- 事实：Gemini 的工具调用往返要把 `thought_signature` 原样传回。通用的 OpenAI 兼容客户端会丢掉这个字段，下一轮返回 400。部分上游返回的 `thoughtSignature` 不是合法的 base64，解码时报错。
- 后果：走网关的 OpenAI 兼容路径时，带工具的多轮对话第二轮就失败。
- 我们的处理：Gemini 只走原生格式，签名搬到消息级 Extra（`gemini_*` 键）里存下、传回（`gemini_stream.go`、`gemini_request.go`）。写入沿用旧客户端的规则，只是草稿图连同签名丢掉，流式也一样（旧客户端流式时留下）。放回在生产路径上与旧客户端相同：历史里只有这三个消息级键，值依次是 `[]byte`、`[][]byte`、`map[string][]byte`，请求也只读它们；直接输入里调用和 part 自己 Extra 上的签名、base64 字符串形式的消息级签名不再发出。每条回复的第一个调用缺签名时另发占位值，见下一节。要发回的签名照旧校验 base64，非法就让回复失败。
- 适用：2026-10 观察。

### 当前 turn 里每一步的第一个调用都要带签名

- 事实：Gemini 3 和 4 对函数调用强制校验签名。当前 turn 从最近一条带普通内容的 user 消息算起，functionResponse 不开启新 turn；其中每一步的第一个 functionCall 都要带回它自己的签名，缺了返回 400；并行调用只有第一个带签名；更早的 turn 不查有没有签名，但请求里出现的每个签名都会被解码，乱填的值让整条请求 400（Corrupted thought signature）。不是模型自己产出的调用可以带占位值 `skip_thought_signature_validator` 跳过校验，文档称这是最后手段，会降低效果，Gemini 4 文档还说明回复可能以 `MALFORMED_FUNCTION_CALL` 结束。（Gemini API 和 Vertex AI 的 thought signatures 页，2026-11-28 查阅）
- 后果：同一个 turn 里混进别的来源产出的调用（故障切换、首 token 慢时自动切换、粘在非主渠道、聚合渠道换子渠道、换模型后继续），或者签名丢了（上游漏签、旧系统导入的历史没有 origin），这些调用都不带签名发出，会引发这类 400。2026-11-22 生产上出现过这个报错，那次的具体机制没有定论。
- 我们的处理：每条回复的第一个调用拿不到自己能发出去的签名时，发占位值的字节，和真签名一样写成 base64（`gemini_request.go` 的 `geminiAssistant`）。只看第一个调用，后面的调用保持原来的签名状态；不判 turn，向同一 origin、同一端点回放时同一条消息在后续请求里字节不变。对 Gemini 行的所有模型统一生效（principles 4.13，负责人 2026-11-29 确认）。
- 核实（2026-11-29，直连 Google 与一处生产中转；生成每种情形各一次，countTokens 的基本写法跑了两到三次，结果一致）：
  - gemini-4-neon 的 countTokens（不计费）：删掉签名报 400；字面文本和 base64 都放行，乱填的合法 base64（如 `AAAA`）报 400，所以 Google 认得这两种写法，不只是校验格式；占位退到更早的 turn 仍放行；并行调用只给第一个补就放行。
  - gemini-4-neon 的生成：删掉签名、乱填的 `AAAA`、字面文本、base64 这四个请求体同时送了 countTokens，两边状态相同（缺签报错里的函数名前缀不同）；占位在更早的 turn 的请求，生成也放行；并行调用只补第一个的情形没在生成上测。补上占位后回答用上了工具结果，模型还能接着调下一个工具；别的来源的回复不发它的签名、首个调用补占位，照常生成；模型自己的真签名在顺序两步和并行调用里原样发回（并行时只有第一个调用带），全程没有占位。
  - Gemini 3.x 的生成（3.8-flash、3.1-pro-preview、3-flash-preview、3.5-flash，最后一个回复的 modelVersion 是 gemini-3.6-flash）：缺签名都报 400，报错和 neon 相同；带 base64 占位都放行，回答用上了工具结果。它们的 countTokens 不查签名，只能用生成测。
  - 一处生产中转（gemini-4-hydrogen、gemini-4-carbon，SSE 流式与非流式，各一次）：base64 与字面占位均返回 200，回答用上了工具结果（该中转对缺签名和 `AAAA` 也返回 200）。
- 推断：Go 的 genai 类型和 Python 的标准 base64 解码器只认标准字母表，都拒字面文本。Google 也按字节解码，但收 URL-safe 写法，字面文本恰好是合法的 URL-safe base64（按 URL-safe 解码再用标准字母表重编码，也放行）。中转若用标准字母表解码这个字段就会拒字面文本，因此固定发 base64。
- 没核实：其余未测生产中转的放行情况；占位对回答效果的影响（每种情形只跑了一次）；3.x 上的字面文本、真签名往返和占位之后接着调工具；2.x 直连 key 调不到；经 google 格式走的非 Gemini 模型。
- 适用：Gemini 3、4，2026-11。

### 不要下发 responseModalities

- 事实：Google 从 2026-06-16 起收紧入参校验：纯文本模型的请求里 `responseModalities` 含 IMAGE 或 AUDIO 直接 400；出图模型不填也默认出图。
- 后果：图省事“全开”所有模态，纯文本模型全部报错。
- 我们的处理：`model/data/protocol/gemini/gemini.go` 的 Gemini 请求一律不设 `responseModalities`，跟随模型默认。
- 适用：2026-06 之后。

### 关思考要发 low

- 事实：Gemini 3 及以上的文本模型不能关思考，只有 low/medium/high，发 MINIMAL 返回 400。
- 后果：用户选“关”时如果发 MINIMAL，请求失败。
- 我们的处理：gemini 家族的档位表是 low..high（`model/domain/family.go`），选“关”落到 low。
- 适用：2026-11。

### 出图模型的几个坑

- 事实：
  - 出图模型（如 Nano Banana 2.1）先返回一张 `thought: true` 的草稿图，再返回成品图。旧的 eino-ext gemini（至 v0.1.37）不看 Thought 标记，一条回复里出现两张图。
  - 带图的回复，文字会写两份：一份在 Content，一份在 AssistantGenMultiContent 的 text part（旧客户端如此，Gemini 行照旧）。
  - 出图模型不支持流式，要走非流式再模拟流式。
  - 测出图时别用“画一个红色的圆”这类常见提示词，会被 `IMAGE_RECITATION` 拒绝，返回空回复，看起来像协议坏了。
- 后果：重复的图、重复的文字、空回复。
- 我们的处理：Gemini 行读回复时，带 `thought: true` 的图片 part 连同它的签名一起丢掉，只看 thought 和 inlineData，数据、签名、文字、调用都不读，流式和非流式都一样（`gemini_stream.go`）；合并时文字只取一份（run 层的 oneBody）；能力表登记哪些模型必须非流式，模拟流在第一帧就带上用量，提前停下也能结算。
- 适用：2026-11。

### 并行调用：id 自己起，序号贯穿整条流

- 事实：Gemini 的 `functionCall.id` 是可选的，官方 Gemini 3、4 的示例都不带 id，按顺序配对结果。并行调用可以分在几个流块里到达。旧的 eino-ext gemini v0.1.25 曾把工具名当作 id，同名的并行调用被合成一个，存进历史后每一轮都解析失败（毒丸）。
- 后果：同名的并行调用如果没有各自的 id，或者跨块时序号从 0 重来，界面上的参数会串到别的调用下，提交时 id 也会被改。
- 我们的处理：每个调用用 crypto/rand 起一个 UUIDv4，序号（Index）在整条流里递增，Generate 也一样；请求里照旧不发 id。测试 `TestGeminiCallArgs`、`TestGeminiParallelCallsAcrossChunks`（run 层，查三张卡片、存下的调用和签名、下一次请求）。
- 适用：2026-11。

### genai 的客户端和流解码器

- 事实（genai v1.70.0）：
  - 流里的 `data: {"error":…}` 被转成一个没有候选的响应，原始错误丢了；SSE 注释行和 `event:` 行让整个流失败；没有终因就断开的流当成功；拿不到原始 body。
  - 每建一次客户端都读 9 个环境变量；base 为空时 `GOOGLE_GEMINI_BASE_URL` 能把请求改道。
  - 请求体是类型化结构转成 map 再编码：键有序、末尾带换行；数字经过 float64，`1.0` 变成 `1`，大整数丢精度。
- 后果：错误事件和截断到不了我们的判断，分类也拿不到错误码。
- 我们的处理：Gemini 行只用 genai 的类型（请求的 Content、Part、配置，回复的 grounding 网页和枚举，错误值 `APIError`），HTTP 和流自己做：
  - 请求照旧经 map 编码。生产路径上消息映射和思考参数与旧客户端相同，其余差异逐项见 PR 描述，其中包括缺签名的首个调用另带的占位签名（见上文）；请求体里的数字（包括工具声明和输出的 schema）保留原写法和精度；经 WithTools 绑定时不再隐含 toolConfig AUTO（生产没有调用方）。行自己只设 Content-Type 和 key 两个头，不再发 genai 的 UA 和 `x-goog-api-client`；`User-Agent: Mochy` 和其他各行一样由 model 的渠道公共头（`channelHeader`）统一设上；base 为空时显式用官方地址，不读环境变量。
  - 流用共用的分帧器（`model/data/protocol/codec/sse.go` 的 `maxSSEEvent` 单个事件上限 64 MiB，计整个事件、不套整条流 24 MiB 上限；2026-11-29 唯一一次流式出图里图的 base64 和它的签名在同一个事件里，事件是原图的约 4.2 倍，比例不变的话装得下约 15 MiB 的单张图，没测过这么大的图；流首的一个 UTF-8 BOM 去掉，否则第一帧会被当成未知字段跳过），读到流尾；只走 `generateContent` 的非流式出图回复按 `MaxImageResponseBytes`（24 MiB，`model/data/protocol/codec/image_limits.go`）封顶，普通非流式 JSON 回复按 `MaxJSONReplyBytes`（64 MiB，`model/data/protocol/codec/upstream.go`）封顶（见 `model/data/protocol/gemini/gemini.go`）；见过有效的终因才算完整，之前流断判中断，不发 finishReason 的中转因此每次都失败。200 但不是 `text/event-stream` 的回复报错，缺 MIME 也报错：一个不规范却能用的中转会因此失败。这两条都是新的拒绝。
  - 每块先单独交出用量，再判错误（带原始 data），再判被拦截的 prompt（明确的 blockReason 归为内容过滤），最后读第一个候选。HTTP 错误按 genai 的规则构造 `APIError`，各入口都不加前缀；分类读的是 egress 观测到的正文前 64 KiB，不是错误文本，200 里的错误才按错误文本分类。
- 适用：genai v1.70.0。

### 用量：工具输入算进输入，思考只算一次

- 事实：Gemini 的 `thoughtsTokenCount` 不在 `candidatesTokenCount` 里；搜索等内置工具的输入单列在 `toolUsePromptTokenCount`，也不在 `promptTokenCount` 里，`totalTokenCount` 含两者。流式块可携带到当前为止的累计 `usageMetadata`；2026-11-29 一次流式出图实测中，`STOP` 终帧将 `thoughtsTokenCount` 从 1626 向下修订为 447、`totalTokenCount` 从 1955 修订为 776（`candidatesTokenCount` 保持 321）。
- 后果：只取 prompt 时输入少算；toolUse ≥ thoughts > 0 时，`model/app.billable` 会把思考再加进输出一次；流式合并若对输出取最大值，会按中间帧峰值多计输出。
- 我们的处理：PromptTokens = prompt + toolUse，CompletionTokens = candidates + thoughts，ReasoningTokens = thoughts（负责人 2026-11-29 确认）；流式终帧修订由 `model/app.MergeUsage` 统一按最新快照结算（见上文「通用规律」）。计数按原始 JSON 读，与其他行一套规则。
- 适用：2026-11。

### 部分上游上的 Gemini 4 Argon 没有思考摘要

- 事实：经部分上游调用 gemini-4-argon 时，即使 `includeThoughts: true` 也没有任何 thought part，首个 token 要等 23–54 秒（关思考也要 39 秒），流式本身逐块正常。gemini-3.8-flash 首 token 约 7 秒，有 thought part。
- 后果：用户看到长时间没有任何输出，也没有思考过程。
- 我们的处理：没有处理。上述观察缺少官方直连密钥对照，尚无法区分属于网关剥离还是上游模型默认省略。
- 适用：2026-10 观察。

## DeepSeek

### 思考模式下不能强制 tool_choice

- 事实：DeepSeek 官方 API 在思考模式下收到强制 `tool_choice` 返回 400。
- 后果：需要“必须调某个工具”的场景（比如结构化输出），思考开着就失败。
- 我们的处理：当前代码没有发强制 tool_choice 的路径。需要时先关思考。
- 适用：2026-10 观察。

### 部分部署会裁掉工具参数字符串首尾的空白

- 事实：部分第三方 DeepSeek 部署会把工具参数里字符串的首尾空白裁掉；官方 `api.deepseek.com` 不裁。同一个聚合网关上，响应 `model` 字段不同的两个部署，一个裁一个不裁。原始 SSE 和我们存下来的内容逐字节一致，不是我们的代码裁的。
- 后果：Edit/Write 工具丢缩进和末尾换行，代码文件被改坏。
- 我们的处理：不写渠道特判。遇到这类问题，先看响应里的 `model` 是哪个部署，换用官方或验证过的渠道。
- 适用：2026-10 观察。

### 不是每个 DeepSeek 模型都能看图

- 事实：deepseek-v4.1-flash（OpenAI 格式）能看图；deepseek-v4-pro 收到图片不报错，但静默丢掉。
- 后果：用户发了图，模型回答“看不到图”，接着污染后续轮次（见上文）。
- 我们的处理：模型目录登记能收哪些输入（`model/app/control/catalog.go` 的 `Capabilities` 报出的输入模态，由 `model/domain/catalog.go` 的 `AcceptsImage` 判定），不收图片的模型在准入时就拒绝带图请求（`run/app/images.go`）。
- 适用：2026-10 观察。

### 用 OpenAI 客户端，不用 eino-ext deepseek 客户端

- 事实：eino-ext deepseek 客户端（v0.1.7）遇到 UserInputMultiContent 里的非文本部分（比如图片）直接返回错误。
- 后果：图片一旦落进历史，这个会话之后每一轮都失败。
- 我们的处理：deepseek 格式和 openai 格式共用同一个 Chat Completions 客户端（`model/data/protocol/chat/chat.go` 的 `ChatCompletions`）。
- 适用：eino-ext deepseek v0.1.7。

聚合渠道中，每个来源各自解析协议、endpoint 和上游模型名。公开模型的消息仍按实际来源隔离 provider Extras，避免把一个来源签发的思考签名回传到另一个来源。详见[聚合渠道配置示例](../aggregate-channel-plan.md#9-部署配置示例)。
