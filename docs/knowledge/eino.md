# eino 与 eino-ext

eino 框架（`github.com/cloudwego/eino`，运行循环直接用 `schema` 与 `components/model`，`model/app` 的 `Router.RunInternal` 与 `Bound.Failover` 仍保留 `adk` 类型）和模型适配库 eino-ext 的行为事实。路径相对仓库根目录。当前版本见 `go.mod`：eino v0.9.22。各协议行都已不用 eino-ext，下文 eino-ext 的条目只作历史参照。

## adk

### 工具通过每次调用的 option 传给模型

- 事实：adk 的 ChatModelAgent 每次调模型时，用 `model.WithTools(toolInfos)` 这个 call option 把工具传进 Generate/Stream（adk `chatmodel.go`），不是事先调模型的 `WithTools` 方法绑好。adk 的注释也不建议在 WrapModel 里改工具。
- 后果：自己包一层模型时，如果只在 `WithTools` 方法里记工具，可能拿不到 adk 实际传的工具；要看工具得读 call option（`model.GetCommonOptions(...).Tools`）。
- 我们的处理：模型包装层两条路都接：`model/app/attempt.go` 的 `candidateModel` 实现了 `WithTools`，Generate/Stream 把 adk 传来的 opts 原样转给真正的客户端。
- 适用：eino v0.9.22。

### 包装层的顺序：failover → retry → 用户 handler → 模型

- 事实：adk 给模型套包装的顺序是 failover 在最外，然后 retry，然后用户注册的 handler，最里面是模型。`BeforeModelRewriteState` 在 retry 之外执行，重试时不会再执行一遍。
- 后果：在 `BeforeModelRewriteState` 里做的事（比如从收件箱取新消息）每次模型调用只做一次，重试复用同一份状态；在 handler 里做的事则每次重试都会重做。
- 我们的处理：当前代码不用 adk 的 retry，会话运行循环（`run/app/loop`）也不再经 `adk.Runner`/`adk.ChatModelAgent`，而是由 `run/app/loop/drive.go` 与 `run.go` 直接驱动 `BaseChatModel.Stream` 与 `Bound.Failover`；停靠、让出、领取新输入与压缩边界统一由 `Drive` 单循环调用 `boundary()` 处理。`model/app/call.go` 的 `Bind` 仍返回 `ModelFailoverConfig`，要不要换候选由同文件的 `shouldFailover` 判断。
- 适用：eino v0.9.21 读源码，v0.9.22 结构相同。

### retry 的 ShouldRetry 会读完整条流再判断

- 事实：adk 的 `ModelRetryConfig.ShouldRetry` 要先把整条流读完，拿到完整输出才判断要不要重试；旧的 `IsRetryAble` 只看错误。
- 后果：如果下游有“等流结束才放行”的环节（比如一边把流转发给客户端、一边等消费者确认），就会三方互相等待：ShouldRetry 等流读完，转发方等重试判决，消费者等转发。整条链死锁。
- 我们的处理：当前代码不用 adk 的 retry。旧系统做法：只用 `IsRetryAble`，不用 `ShouldRetry`。
- 适用：eino v0.9.21–v0.9.22。

### 自注册的 EventSender 拿不到 failover 配置，流中途失败会留下已发的块

- 事实：自己注册 EventSender 包装时，handler 拿到的 ModelContext 只带 retry 配置，不带 failover 配置。所以 failover 换模型时那次失败的流，不会被标成“将要重试”。另外，流中途失败时，已经发出去的块会留在事件流里，后面再补一个“将重试”错误。
- 后果：消费方会把失败那次的半截输出当成正式内容，和重试后的输出拼在一起。
- 我们的处理：错误分类在 `model/domain/failure.go`（`ClassifyHTTP`/`ClassifyHTTPFor`），重试、切换或停止由 `model/domain/decide.go` 的 `Decide` 统一判决；流中途失败时 `model/app/attempt.go` 标记 `CallError.MidStream`，由 `model/app/call.go` 在满足条件时保留已完整收到的工具前缀，其余被替换的非空旧输出保存并折叠归档，原生流 `run/sse/sse.go` 通知客户端撤回/替换该轮（详见 [被替换的输出](../interrupted-output.md)）。
- 适用：eino v0.9.21 读源码。

### RetryExhaustedError 的 Unwrap 拿不到真实错误

- 事实：`adk.RetryExhaustedError.Unwrap()` 返回的是哨兵 `ErrExceedMaxRetries`，不是最后一次的真实错误（adk `retry_chatmodel.go`）。
- 后果：用 `errors.Is`/`Unwrap` 链找上游错误，只能找到“超过最大重试次数”，用户看不到真实的上游报错。
- 我们的处理：当前代码不用 adk 的 retry。旧系统做法：`errors.As` 取出 `RetryExhaustedError`，读它的 `LastErr`。
- 适用：eino v0.9.22。

### TurnLoop 只在轮次边界抢占

- 事实：`adk.TurnLoop` 的抢占只发生在轮次边界。
- 后果：用它做“用户插话立刻进入当前轮”做不到，插话要等这一轮跑完。
- 我们的处理：不用 TurnLoop，会话运行循环直接由 `run/app/loop/drive.go` 在每次模型调用前的 `boundary()` 边界处理新输入。
- 适用：eino v0.9.21 实测。

### ChatModelAgentConfig.MaxIterations <= 0 静默退化为 20 轮

- 事实：adk 的 `ChatModelAgent` 在构建运行循环时写的是 `maxIter := 20; if config.maxIterations > 0 { maxIter = config.maxIterations }`（adk `react.go`）。只要 `ChatModelAgentConfig.MaxIterations <= 0`（包括不填零值 `0`），循环都会在跑满 20 轮模型调用后静默返回 `adk.ErrExceedMaxIterations`，而不是“不限轮数”。
- 后果：调用方若按 Go 习惯用 `0` 表示“不设最大轮数上限”，长任务会在第 20 轮被意外截断为 `budget_exhausted`。
- 我们的处理：会话运行循环已移除 `adk.ChatModelAgent`，轮次上限由 `run/domain/loop/step.go` 的 `NextStep`/`RemainingRounds` 直接判定（默认 `MaxRounds = 0` 不设上限）；仍通过 `adk.ChatModelAgent` 执行的 `model/app/internal.go` 的 `Router.RunInternal` 通过 `ADKMaxIterations(limit)` 把 `<= 0` 映射为 `math.MaxInt` 并保留 `InternalMaxIterations = 200`。
- 适用：eino v0.9.22 读源码核对。

### 取消与检查点

- 事实：eino v0.9.21 的 `CancelAfterChatModel` 和 `CancelAfterToolCalls` 都会写检查点，恢复时不重新生成、不重放；取消会吸收委派中的中断。
- 后果：靠这套机制做“优雅停机后恢复”时，恢复点之前的模型输出和工具调用不会再跑一遍。
- 我们的处理：当前代码不用 eino 的检查点做恢复，历史本身就是检查点（上文现象为 v0.9.21 实测，因该路径未启用，升级 v0.9.22 后未另行复测）。
- 适用：eino v0.9.21。

## eino-ext

已不用。Chat Completions 系、OpenRouter 和 Anthropic 改建在各自的官方 SDK 上；Gemini 行只用 genai 的类型，请求和回复都自己收发（见 [model-protocols.md](model-protocols.md) 的“genai 的客户端和流解码器”）。下面几条记的是当时的坑。

### gemini：带图回复的文字写两份，草稿图不过滤

- 见 [model-protocols.md](model-protocols.md) 的“出图模型的几个坑”。

### deepseek 客户端拒绝非文本输入

- 见 [model-protocols.md](model-protocols.md) 的“用 OpenAI 客户端，不用 eino-ext deepseek 客户端”。

### 流式用量已返回，下一帧读取失败

Chat Completions 的最后一个用量帧可以只有 token 数。若下一帧损坏，客户端必须先交付已收到的用量再返回读错误，否则失败尝试会漏扣余额。旧的 eino-ext openai 客户端把只有用量的帧缓存起来，读错误时丢掉，当时靠本地 fork 补丁兜住。现在 Chat 行自己分帧，每帧的用量先单独发出，再判错误（`model/data/protocol/chat/chat_stream.go`），fork 已删除。
