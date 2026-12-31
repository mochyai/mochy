## 接缝 tools.Web（tools 自持端口）

这一节讲模型工具怎么上网：一个是网页搜索，一个是网页抓取。

这里的“端口”是一个接口：tools 自己写下“我需要什么能力”，由别人来实现。“接缝”指可以换实现的边界。这个端口由 tools 自己声明，代码放在 `tools/web`。tools 是它唯一的使用方，端口也由 tools 持有（D-web-1）。

实现方（下文叫“提供方”）是 `tools/web` 下面的兄弟子包。用哪个由 host 在 `main` 里选好，再注入进来，不跨上下文（业务模块）import。host 是负责把各模块组装起来的那一层。

直接抓取出网时还要经过一道“拨号守卫”，在建立网络连接前检查目标地址能不能连。守卫是 `host/netguard`，同样由 host 注入。

端口拆成两个小接口：搜索用 `Searcher`，抓取用 `Fetcher`（D-web-2）。一个托管提供商可以两个都实现，也可以只实现一个。谁来搜、谁来抓是每个用户的设置，在每次调用时解析，规则见 `docs/web-search.md`；部署配置给的是“自动”时的默认。模型自带的搜索也是一个 `Searcher`（`tools/web/modelsearch`，调 model 的搜索用例）。

抓取前，工具层先检查 URL，不管用哪个 `Fetcher`：长度不超过 2000，能解析且有主机名，不带凭据，不是字面量的回环、私网、链路本地 IP；http 升级成 https（`tools/domain.FetchURL`，照旧系统的 validateWebFetchURL）。托管后端替我们去连目标页面，所以这一步是它唯一的地址检查；直接抓取另外还有拨号守卫。

### 契约

下面四段代码是端口本身、拨号守卫、共享测试套件和工具组装函数的签名。

```go
package web

// Searcher 执行一次网页搜索。一次调用对应一次上游请求，不做内部重试。
// ctx 取消或到期后必须尽快返回。返回的结果数 ≤ q.Limit，顺序与后端给出的相关性顺序一致。
type Searcher interface {
    Search(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

// AllowedDomains、BlockedDomains 交给后端过滤，调用方不会两个都给。
type SearchQuery struct { Text string; Limit int; AllowedDomains, BlockedDomains []string }
type SearchHit struct {
    Title, URL, Snippet string
    Site                string // URL 本身不标明目标站点时（例如提供商重定向链接）记录页面主机名；为空表示用 URL 自身主机名
}

// Fetcher 抓取一个页面。URL 已由调用方检查过。
// 直接抓取：执行一次 HTTP(S) GET，最多跟随有限次重定向。所有连接（包括每一跳重定向）
// 都必须经过构造时注入的 DialFunc。Transport.Proxy 必须为 nil，不读 HTTP(S)_PROXY。
// 托管后端：由后端去连页面，自己只连运维配置的端点，返回提取后的正文和页面元数据。
// 拿到任何页面结果（包括 4xx/5xx）都返回 FetchResponse。
type Fetcher interface {
    Fetch(ctx context.Context, r FetchRequest) (FetchResponse, error)
}

type FetchRequest struct { URL string; MaxBytes int64 }
type FetchResponse struct {
    FinalURL    string
    Status      int
    ContentType string
    Body        []byte // 直接抓取是原始字节；托管后端是它提取的正文（如 markdown）
    Truncated   bool
    Title       string // 托管后端报告的页面标题和 favicon；直接抓取为空，由工具从 HTML 里读
    Favicon     string
}

// DialFunc 由 host 注入。被阻断时返回的错误实现 interface{ Blocked() bool }，
// 提供方据此把它映射为 KindBlocked。
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type ErrorKind int // KindInvalid | KindBlocked | KindUnreachable | KindUpstream

// 取消或超时的错误不包装，直接满足 errors.Is(err, ctx.Err())。
type Error struct { Kind ErrorKind; Err error }
```

```go
package netguard // host/netguard

// Policy 是拨号守卫的策略参数。web 和 egress 共用 Dialer 的实现，但各自使用一份 Policy。
type Policy struct { AllowLoopback, AllowPrivate, AllowLinkLocal bool }

// Dialer 先解析地址，再按策略校验每个 IP（包括 IPv4-mapped IPv6），然后拨向这个已校验的 IP。
// 配了 proxy 时，先校验目标 IP，再经代理 CONNECT/SOCKS 连到这个 IP。
func Dialer(p Policy, proxy *url.URL) web.DialFunc
```

```go
package webtest // tools/web/webtest

// Fixture 由各搜索提供方实现，只负责把结果编码成自己后端的线格式。
// 假服务器、驱动和断言都由套件负责。
type Fixture interface {
    EncodeHits(hits []web.SearchHit) (status int, contentType string, body []byte)
    Malformed() (status int, contentType string, body []byte)
    ServerError() (status int, contentType string, body []byte)
}

func RunSearcher(t *testing.T, newSearcher func(t *testing.T, baseURL string) web.Searcher, fx Fixture)
func RunFetcher(t *testing.T, newFetcher func(t *testing.T, dial web.DialFunc) web.Fetcher)
```

```go
package tools

// NewWebTools 组装 web 工具：web_search 和 web_fetch 在所有形态都提供，定义不随配置变。
// s 每次调用时解析由谁来搜、由谁来抓。now 填进 web_search 描述里的年月。
// 两个工具的结果都带外部来源 web:<exec>。
func NewWebTools(s *Search, now time.Time) []toolrt.Tool
```

### 词汇

| 术语 | 含义 |
|---|---|
| `Searcher` | 做一次网页搜索。托管提供商或模型自带的搜索 |
| `Fetcher` | 抓一个页面。直接抓取只管传输、不提取内容；托管后端返回它提取的正文 |
| `SearchQuery` | 查询文本、结果数上限 `Limit`，以及只留或排除的域名（`AllowedDomains`、`BlockedDomains`，二选一） |
| `SearchHit` | 一条结果（Title、URL、Snippet、可选的 Site 主机名），按后端给的相关性排序 |
| `FetchRequest` | 目标 URL，加 `MaxBytes` 上限 |
| `FetchResponse` | FinalURL、Status、ContentType、Body、Truncated 标记，托管后端另报 Title、Favicon。非 2xx 也算正常响应 |
| `DialFunc` | host 交进来的拨号函数，出网只能走它。代理也由它负责，提供方不读环境代理 |
| `netguard.Policy` | 拨号守卫的策略参数。web 和 egress 同一实现，各用一份策略 |
| `Fixture` | 搜索提供方交给共享测试套件的钩子，负责编码成自家后端的报文格式 |
| `Error{Kind}` | 端口层的错误分类（Invalid、Blocked、Unreachable、Upstream），和传输细节分开 |

表里的 egress 指发出模型 HTTP 请求的那一层。

### 每个提供方都必须遵守的保证

1. **可以并发调用**：同一个实例可以被任意多个 goroutine 同时调用。调用之间不共享可变状态，`-race` 下没有竞态。
2. **调一次只请求上游一次**：Fetch 跟着重定向走完整条链，算同一次尝试。提供方自己不重试，要不要重试由模型决定。egress 和 llm 也是这样（D-web-7）。
3. **听 ctx 的**：ctx 取消或到期后尽快返回，关掉连接，不留下 goroutine。返回的错误满足 `errors.Is(err, context.Canceled/DeadlineExceeded)`。
4. **直接抓取每次拨号都过守卫**：Fetch 的每个连接，包括每一跳重定向，都走交进来的 `DialFunc`。守卫在拨号那一刻，按解析出来的 IP 检查。所以下面两种情况都会报 `KindBlocked`（D-web-4）：
   - DNS rebinding，即域名先解析到正常地址、真连接时又解析到被禁地址；
   - 重定向跳到被禁地址。
5. **直接抓取走代理也绕不开守卫**：提供方不设 `Transport.Proxy`，也不读环境里的代理变量。需要代理时，由 host 把代理装进 `DialFunc`，在发 CONNECT 前先检查目标 IP（D-web-12）。
6. **web 的地址策略**：
   - 所有形态都禁止连这些地址：本机回环（loopback）、链路本地地址（link-local）和云主机元数据地址、未指定地址、组播地址。
   - 私网地址（RFC1918、ULA）默认也禁止。只有运维明确配了 `WEB_FETCH_ALLOW_PRIVATE` 才放行。
   - egress 的策略不变，仍按 D-net-1。
   - 守卫只按地址类别拦，不去列举本机正在监听哪些地址（D-web-14）。
7. **不改任何东西**：Fetch 只发 GET，不带凭据、Cookie 或自定义请求头。两个工具都声明 `Idempotent=true`（重跑一遍结果不变）。另一个进程接手未完成的工作时，直接重跑这两个工具（D-core-6、D-web-10）。
8. **Fetch 的边界**：
   - Body 最多读到 `MaxBytes`。超出部分截掉，置 `Truncated=true`，不报错。
   - URL 只允许 http 和 https。其他 scheme 报 `KindInvalid`，一个网络请求都不发。
   - 非 2xx 响应当结果返回，不当错误（D-web-6）。
9. **Search 的边界**：
   - `Text` 为空或 `Limit≤0` 时报 `KindInvalid`，不发请求。
   - 上游返回失败或格式不对时报 `KindUpstream`。
   - 结果数不超过 `Limit`，顺序和后端一致。
10. **不存状态**：不读写任何持久状态，也不依赖“自己是哪个进程”。N 个相同进程里任何一个都能回答同一个请求（P5）。

### 各部署形态的提供方

| 提供方 | 包 | desktop | single | cloud |
|---|---|---|---|---|
| HTTP 抓取 | `tools/web/httpfetch` | 链接 | 链接 | 链接 |
| 托管提供商（每家一个子包：`brave` 只搜索，`jina` 只抓取，`deepseek`、`exa`、`firecrawl`、`tavily` 两样都做） | `tools/web/<name>` | 链接 | 链接 | 链接 |
| 模型自带搜索 | `tools/web/modelsearch` | 链接 | 链接 | 链接 |

每种形态链接的提供方相同；一次调用用哪个，由用户设置和部署默认决定（`docs/web-search.md` 第 4 节和 5.2 节）。

desktop、single、cloud 是同一份代码的三种部署方式：桌面客户端、单台服务器、多实例云端。

**HTTP 抓取**

- 构造参数是 `Dial`、`MaxRedirects`、`UserAgent`。`Proxy` 固定为 nil。
- host 用 `netguard.Dialer(webPolicy, proxy)` 造出 `Dial`。它和 `egress/direct` 用的是同一份实现，只是策略不同。

**托管后端**

- 部署默认：`cmd/server` 按旧配置的 `web` 块选搜索提供商：`provider`（`--search-backend`）、`api_key`、`base_url`，也可用 `MOCHY_SEARCH_*` 或旧的 `WEB_*` 环境变量（D-web-11）；抓取提供商用新的 `fetch_provider`（`--fetch-backend`）、`fetch_api_key`、`fetch_base_url` 或 `MOCHY_FETCH_*`，不设时搜索提供商能抓取就由它抓，设为 `direct` 时显式关闭托管抓取改由本机直抓。没有 key、名字不认识或那家不做这件事时报告并关掉，服务照常启动。
- 用户自己的 key 存在服务端（`tools/data`，`web-cred` 子密钥加密），每次调用用它在默认端点上现开一个提供方。用户不能指定端点。
- 搜索的每个子包都要实现 `webtest.Fixture`，并跑 `RunSearcher`。抓取的每个子包实现 `webtest.FetchFixture`，并跑 `RunHostedFetcher`（字段映射、截断、非法请求不发、失败与畸形应答、取消；拨号守卫那套用例不适用于托管提供商），另在 httptest 假端点上测自己的请求形状和失败报文。
- 各子包共用 `tools/web/hosted`：一个连接池、发请求读 JSON 应答并映射成端口的错误类别、抓取的 URL 检查和整形。子包只写自己的请求和应答结构、key 放在哪个头。
- 只连自己的端点（运维配置的，或用户 key 对应的默认端点），和其他配置的上游一样走代理环境变量，不走 web 的拨号守卫：守卫管的是模型选的地址，后端端点是运维定的。

三种形态只差两点：host 有没有配代理，运维有没有打开 `AllowPrivate`。端口和提供方的代码完全一样。

```mermaid
flowchart LR
  Main["host main"] -->|"选择并注入"| HF["tools/web/httpfetch"]
  Main -->|"最多选一个<br/>未配置为 nil"| SB["tools/web/backend"]
  Main -->|"netguard.Dialer(webPolicy, proxy)"| Dial["DialFunc"]
  Dial --> HF
  Dial --> SB
  HF -->|"Fetcher"| Tools["tools: web_fetch"]
  SB -->|"Searcher"| Tools2["tools: web_search"]
```

### 消费方

这个端口只有 tools 在用，具体是 `web_search` 和 `web_fetch` 两个模型工具。下面这些都在 tools 里做，只写一份（D-web-5）：HTML 转文本、内容超过 30 KB 时的 Spill（把超长内容另存成文件）、以及预览。

### 契约测试

契约测试是同一接缝的所有提供方都必须通过的同一套测试，保证换实现不改行为。

- 搜索：共享套件 `webtest.RunSearcher(t, newSearcher, Fixture)`。提供方的 Fixture 只负责编码假上游的响应，驱动和断言都由套件做。所有搜索提供方跑同一套用例（D-web-13）。
- 抓取：`RunFetcher` 用一个会记下每次拨号的“记录型 Dial”来驱动 Fetcher。

| 用例 | 断言 |
|---|---|
| `Search_LimitAndOrder` | EncodeHits 编 10 条、Limit=3：只返回前 3 条，顺序不变 |
| `Search_InvalidQuery` | 空 Text 或 Limit≤0：报 KindInvalid，假上游收到 0 次请求 |
| `Search_UpstreamFailure` | 上游返回 `ServerError()` 或 `Malformed()`：报 KindUpstream，只请求 1 次 |
| `Fetch_OK` | 200 响应：Body、ContentType、FinalURL 都对 |
| `Fetch_Non2xxIsResponse` | 404 和 500 以 FetchResponse 返回，error 为 nil |
| `Fetch_Truncate` | Body 超过 MaxBytes：截到 MaxBytes，置 Truncated=true |
| `Fetch_BadScheme` | file:// 和 gopher://：报 KindInvalid，记录型 Dial 收到 0 次调用 |
| `Fetch_AllDialsInjected` | 三跳重定向：每一跳都走记录型 Dial，FinalURL 是最后一跳 |
| `Fetch_IgnoresEnvProxy` | HTTP_PROXY/HTTPS_PROXY 设成哨兵地址：记下的拨号地址都是目标主机，没有一次连到哨兵代理 |
| `Fetch_BlockedFirstHopAndRedirect` | Dial 对目标或重定向目标返回 `Blocked()` 错误：都报 KindBlocked |
| `Fetch_RedirectCap` | 超过 MaxRedirects：报 KindUpstream |
| `Cancel_Prompt` | 上游挂起时取消 ctx：100ms 内返回 context.Canceled，goroutine 数回到基线 |
| `Concurrent_Race` | 50 个并发调用在 -race 下通过，结果不串 |
| `netguard_WebPolicy`（host 测试） | 127.0.0.1、::1、::ffff:127.0.0.1、0.0.0.0、169.254.169.254、fe80:: 在所有形态都被拦。10.x 默认拦，开 AllowPrivate 后放行 |
| `netguard_EgressPolicy`（host 测试） | cloud 拦私网和元数据地址；desktop 和 selfhost 放行局域网和 loopback（D-net-1） |
| `netguard_ProxyChecksTarget`（host 测试） | 配了代理时，被禁目标在连代理之前就被拒。允许的目标经 CONNECT 连到已检查过的 IP |

### 不在契约内的内容

- **内容提取**：HTML 或 PDF 转文本、Spill 和预览，属于 tools 的工具逻辑。提供方只返回原始字节。
- **重试与退避**：由模型决定，提供方不做。
- **限流和配额**：按 D-quota-1，留在进程本地，由 tools 处理，不进端口。
- **从用户电脑或执行环境发起抓取**：目前所有抓取都从服务端发出（D-web-8）。这一点记为候选 seam（候选接缝），等出现第二种需求再展开。
- **录制与回放**：服务端不再回放（M47），Web 端口不需要回放用的提供方（D-web-9）。
- **非 GET 请求**：非 GET 方法、自定义请求头、Cookie、需要登录态的抓取，都不在契约内。
- **搜索 key 每次调用时解析、轮换**：key 启动时从运维配置读，换 key 靠滚动发布，不复用 `model.CredentialSource`（D-web-11）。
- **借允许访问的地址把已读内容带出去**：这是提示注入在内容层面的问题，拨号层分辨不出来，所以不进端口。
