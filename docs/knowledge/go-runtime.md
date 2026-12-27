# Go 运行时、标准库与第三方库

net/http、transport、panic、测试环境相关的事实。路径相对仓库根目录。

## HTTP 客户端

### 不要替换全局 http.DefaultTransport

- 事实：有些 SDK 会不加检查地断言 `http.DefaultTransport.(*http.Transport)`。确认过的有 `cloud.google.com/go/auth`（`credentials/internal/gdch/gdch.go` 里直接 `.(*http.Transport).Clone()`）和 volcengine-go-sdk v1.1.49（`session.go:711`，建 client 时必经）。
- 后果：进程里只要把 `http.DefaultTransport` 换成任何包装类型（比如为了录制或拦截请求），这些 SDK 一建 client 就 panic。如果是在没有 recover 的 goroutine 里，整个进程崩掉。
- 我们的处理：想拦截 HTTP 时只给每个 client 注入自己的 `HTTPClient`/`Transport`，不碰全局。模型请求的 transport 由 egress 给出，每次尝试单独建 client（`model/data/protocol/protocol.go` 的 `Models.New`）。
- 适用：2026-10 的 SDK 版本。

### ProxyFromEnvironment 只认环境变量

- 事实：`http.ProxyFromEnvironment` 只读 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY`（及小写形式），不读 macOS 或 Windows 的系统代理设置。gorilla/websocket 的 `DefaultDialer` 用的也是它。
- 后果：用户在系统设置里配了代理，Go 程序不会走；反过来，开发机环境里设了代理变量，所有走 `ProxyFromEnvironment` 的测试都会经过代理，结果被代理影响。
- 我们的处理：出网的 transport 用 `http.ProxyFromEnvironment`（`egress/data/transport.go`）。出网相关的测试在 `main_test.go` 里清掉所有代理变量（`egress/data/main_test.go`、`egress/direct/main_test.go`）。
- 适用：Go 所有版本。

### 拦截内网地址时不能经过代理

- 事实：请求经过代理时，本地拨号器只看得到代理的地址，看不到最终目标的地址。
- 后果：在拨号阶段检查“目标是不是内网地址”，经过代理时这个检查形同虚设。
- 我们的处理：`egress/data/transport.go` 准备两套 transport：不拦截内网的用环境代理；拦截内网的直接拨号，不走代理。
- 适用：通用。

## HTTP 服务端

### http.ErrAbortHandler 只有真正的 http.Server 会接住

- 事实：handler 里 `panic(http.ErrAbortHandler)` 是中止响应的标准做法，`net/http` 的 Server 会静默接住它。但测试里直接调 `router.ServeHTTP` 时，外面没有 Server，这个 panic 会一路冒到测试进程。
- 后果：测试偶发整个进程 panic：`net/http: abort Handler`。
- 我们的处理：SSE 流用它中止连接（`run/sse/sse.go`）；直接调 handler 的测试自己 recover 并检查是不是 `http.ErrAbortHandler`（如 `run/sse/sse_test.go`）。
- 适用：Go 所有版本。

### 部分客户端网络会扣住 SSE 的最后一帧

- 事实：部分客户端的网络路径（观察到的是部分 iPhone 网络）会把 SSE 响应的上一帧扣住，直到下一次写入才放行，最坏扣 30 秒。Mac 上的 Chrome 没有这个现象。
- 后果：流的最后几个字、结束事件迟迟不到，看起来像后端卡住。
- 我们的处理：从第一帧起，不管有没有内容，每 2 秒写一个注释帧 `: keepalive`（`httpkit/sse.go` 的 `Keepalive`，由 `run/sse/sse.go` 与 `activity/sse/sse.go` 共用）。
- 适用：2026-10 线上录制统计。

## 第三方库

### sonic 的内存占用看起来像泄漏

- 事实：sonic 的解析器放在 `sync.Pool` 里，每个约 2MB，靠 GC 的 victim 缓存多活一轮，看起来像一次性涨了 20MB。sonic 只在 `!go1.27` 的构建条件下编译。另外，进程 RSS 里约 40MB 是二进制本身的文件页。
- 后果：拿 RSS 或者一次 heap profile 判断内存增长，会把这两项误判成泄漏。
- 我们的处理：没有代码处理。sonic 曾是 eino 带进来的间接依赖，改用纯标准库 `internal/llm` 后已从 `go.mod` 移除；若排查历史 profile 或重新引入时，判断内存增长须排除这两项。
- 适用：sonic v1.15，2026-10 heap profile 实测。

### 小文件密集的存储先耗尽 inode

- 事实：每个对象一个小文件的存储，最先撑不住的往往是 inode，不是磁盘空间。gocloud 的 fileblob 每个对象还额外带一个 `.attrs` 旁车文件，inode 用量翻倍。
- 后果：磁盘还有空间，却写不进新文件。旧系统的体验录制曾预计 11 天耗尽 inode。
- 我们的处理：当前代码用自己的本地 blob 存储，每个对象一个文件，没有旁车文件（`blob/localfs/localfs.go`）。设计存储时把 inode 用量算进去。
- 适用：通用。

### gocloud fileblob 的两个缺口

- 事实：gocloud.dev 的 fileblob，List 永远不返回 MD5（memblob 会返回，像 S3 单段上传的 ETag）；没配 base_url 和签名密钥时 `SignedURL` 返回 Unimplemented。
- 后果：用 fileblob 测 MD5 相关的逻辑永远测不到；依赖签名 URL 的下载接口直接 500。
- 我们的处理：当前代码不用 gocloud。旧系统做法：测 MD5 用 memblob；单机部署要补签名能力。当前的本地 blob 自己用 HMAC 密钥签 URL（`blob/localfs/sign.go`）。
- 适用：gocloud.dev v0.45。

## 测试环境

### macOS 上 200 个并发拨号可能被 reset

- 事实：macOS 默认 `kern.ipc.somaxconn=128`。测试里同时向本地 server 发起 200 个连接，可能遇到 `connection reset by peer`（HTTP status 0），server 侧没有任何错误日志。
- 后果：并发测试偶发失败，看起来像服务端回归。
- 我们的处理：没有代码处理。这是测试环境的限制，错开拨号或重跑；不当作回归。
- 适用：macOS 默认配置。

### -race 全量测试用 -p 4

- 见 [sqlite.md](sqlite.md) 的“-race 加多包并行时很慢”。

### macOS 睡眠时 Go 的单调钟停住，墙钟照走

- 事实：darwin 上 Go 的单调钟在系统睡眠期间不走，墙钟照走。插着电源的 Mac 空闲时也会进 Maintenance Sleep（`pmset -g log` 里的 Sleep / DarkWake），ssh 会话和满负载的测试都挡不住；跑测试的主机实测大约每 45 秒睡 3–16 秒。
- 后果：睡过一次之后，按墙钟算的东西和按单调钟算的东西对不上。PG 的 `idle_in_transaction_session_timeout` 按墙钟走，客户端的事务截止按单调钟走，于是服务端先杀掉事务（`FATAL ... idle-in-transaction timeout`，SQLSTATE 25P03），而且是同一毫秒杀一批；库里按墙钟比较的存活行提前过期，进程自停；测试里用 `time.Since` 量出来的时限和库里的过期时间对不上（Resync“早到”、租约“没在一次续期内放掉”）。看上去像负载下的竞态。
- 我们的处理：代码不防这种情况，它就是合盖，产品按合盖处理（过期自停、重新注册）。门禁不能在会睡的主机上跑：命令包在 `caffeinate -is` 里，睡眠和时钟漂移都会消失。排查这类失败时，先拿失败时刻对 `pmset -g log` 的 DarkWake，再对 PG 日志里成批的 25P03。
- 适用：macOS 27，Go 1.26；2026-11 观察。
