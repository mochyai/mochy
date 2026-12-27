# PostgreSQL

PG 本身和 Go 驱动（pgx）的行为事实。路径相对仓库根目录。

## NUL 字符写不进去

- 事实：PG 的 text 和 jsonb 都不收 U+0000。`select '{"m":"a\u0000b"}'::jsonb` 报 `unsupported Unicode escape sequence`。Go 的 `json.Marshal` 会把字符串里的 NUL 输出成 `\u0000`。
- 后果：模型输出、工具输出里混进一个 NUL，这次写入就一定失败，重试多少次都一样。如果批量写入遇错就停，这一条会卡住后面整条队列（毒丸）。
- 我们的处理：所有写入参数在进驱动前把 NUL 换成 U+FFFD，JSON 文本里的 `\u0000` 转义也换，两种引擎一样处理：`store/data/values.go` 的 `sanitizeText` 调用共享的 `kernel/sanitize.go` 的 `SanitizeText`；消息载荷在 `msg/wire/sanitize.go` 也做同样的替换。
- 适用：postgres 17 实测（2026-10）。这是 PG 的长期行为。

## 事务内的 now() 不走

- 事实：`now()` 和 `CURRENT_TIMESTAMP` 返回的是事务开始的时间，同一事务里一直不变；`clock_timestamp()` 才是语句执行时的真实时间。
- 后果：拿 `now()` 判断租约是否过期，长事务里会一直看到旧时间，过期判断偏晚。
- 我们的处理：库时钟统一用 `clock_timestamp()`（SQLite 用 `unixepoch('subsec')`），见 `store/data/fragments.go` 的 `nowSQL`。
- 适用：PG 所有版本。

## 租约按库时钟判断，库时钟一跳就会误判

- 事实：租约过期时间写的是数据库时钟。数据库所在机器的时钟如果先落后再跳回，所有按库时钟算的短租约会在跳回那一刻同时“过期”。在 macOS 的 Docker Desktop 虚拟机里观察到过时钟锯齿漂移：落后最多约 12.7 秒，然后跳回。
- 后果：短租约的测试（比如 3 秒租约）会偶发被当成过期回收，看起来像产品竞态。原生 Linux 上的 Docker 没有观察到这种漂移。
- 我们的处理：租约本来就该以库时钟为准（多实例下只有它是同一个时钟），不改。排查租约类偶发失败时，先每 0.1 秒同时读一次 PG 时钟和宿主机时钟，看差值有没有跳变。
- 适用：Docker Desktop 4.96（2026-10 观察）。其他版本未知。

## READ COMMITTED 下两条语句看到的不是同一个快照

- 事实：READ COMMITTED 每条语句各取一次快照。同一事务里先后两条 SELECT，第二条可能看到第一条之后别人提交的新数据。
- 后果：旧实现里先读执行头、再读控制块，第二条读到了更新的控制块，两者对不上，流没有收尾：客户端收到结束，后面的消息却被排进了队列。
- 我们的处理：PG 上读事务用 `REPEATABLE READ READ ONLY`，整个事务一个快照；写事务用 READ COMMITTED。约定写在 `store/app/ports.go` 的 `Engine` 注释里，实现在 `store/pg/engine.go`。
- 适用：PG 所有版本。

## xmin 是整个集群共用的

- 事实：`pg_snapshot_xmin` 和事务号是整个 PG 集群（一个 postgres 实例）共用的，不分库。同一集群里任何一个库的长事务都会压住它。`DROP DATABASE ... WITH (FORCE)` 在负载下也会占住事务号十几秒。
- 后果：凡是“按 xmin 判断哪些写入已经可见”的设计，都会被同集群里别人的长事务拖住。旧实现里事实可见要等 10–17 秒，测试表现为“某条记录一直不可见”的偶发失败。还有一个连带问题：空读后把游标写到水位，这次写本身又消耗一个事务号，水位又往前走一步，空闲时就一直在写。
- 我们的处理：当前代码不再用 xmin 做水位（基于事实尾随的那套已经删掉）。以后如果又想用 xmin，记住这两点。测试用的 PG 不要和别的项目共用实例。
- 适用：PG 所有版本。

## NOTIFY 的几个限制

- 事实：事务里发的 NOTIFY 要等事务提交才送出，回滚就不送；payload 上限 8000 字节；LISTEN 的连接一断，断开期间的通知就丢了，不会补发。
- 后果：通知不能当作可靠消息用。只靠通知唤醒的读者，断线后会漏掉唤醒；payload 太长的那条 NOTIFY 会让整条语句失败。
- 我们的处理：`store/pg/bus.go` 在业务事务之外、按刷新间隔把去重后的提示合并成一条 `pg_notify` 发出，payload 控制在 7900 字节以内；LISTEN 用一条单独的连接，重连后给每个订阅者发一次 Resync，让它自己重新读一遍。
- 适用：PG 所有版本。

## 性能主要看语句数和往返数

- 事实：用 `pg_stat_statements` 测过，PG 的 CPU 和事务数、语句数成正比，和每条语句处理多少行关系不大。走 simple protocol 时每次都重新做执行计划，计划时间约占语句时间的一半。
- 后果：拆成很多条小语句、很多个小事务，比一条处理多行的语句贵得多。估算“数据库慢 N 毫秒时一次操作慢多少”，要按“语句数 × 往返时间”算，不能按行数算。
- 我们的处理：性能门禁按“每轮往返数”和“每轮语句数”统计，在仓库根目录跑 `make -C difftest load`。
- 适用：postgres 17（2026-10 观察）。

## pgx：simple protocol 下 timestamptz 按会话时区解码

- 事实：pgx 走 simple protocol 时，timestamptz 是从文本按会话时区解析出来的；走 extended（二进制）协议时解码出来的时区不一样。同一行数据，两种模式读出来的 `time.Time` 的 Location 不同。
- 后果：只切换查询模式，比较时间或者把时间序列化给前端的地方就可能变。这种改动影响所有直接用 `database/sql` 传参的路径。
- 我们的处理：当前代码不用 simple protocol；时间写入前转成 UTC 并截到微秒（`store/data/values.go` 的 `timeArg`），读回统一是 UTC 微秒（`store/app/ports.go` 的约定）。旧系统做法：切到 simple protocol 时注册 `pgtype.TimestamptzCodec{ScanLocation: time.Local}`，并用一个测试对比两种模式读出的值一致。
- 适用：pgx v5。

## pgx：extended protocol 的往返数

- 事实：pgx 默认的 extended protocol 遇到没缓存过的 SQL 文本，要先 Parse/Describe 再执行，一条新语句要 2–3 次往返；SQL 文本固定、参数走占位符时，第二次起命中语句缓存，1 次往返。如果 ORM 在客户端把参数值拼进 SQL 文本，每条 SQL 文本都不同，缓存几乎不命中。
- 后果：用了“客户端拼参数”的 ORM 时，数据库每慢 1 毫秒，操作就慢 2–3 毫秒乘语句数。
- 我们的处理：当前代码用 `database/sql` + pgx，SQL 文本固定、参数走占位符。旧系统做法：旧系统用的 ORM 会在客户端拼参数，于是改成 `QueryExecModeSimpleProtocol`，每条 1 次往返（代价见上一条）。
- 适用：pgx v5。

## 重启后，监听恢复时空闲连接仍可能失效

- pgx v5.12 的 `stdlib` 默认只在距上一次 `ResetSession` 超过 1 秒时探活。重启后，独立的 LISTEN 连接已经恢复，连接池里的旧连接仍可能在下一次 BEGIN 时才读到关库错误。
- `store/pg/engine.go` 让同一实例的监听器和连接池共享关库信号。pgx 判定 `57P01` 或 `57P02` 导致连接关闭后，每条连接下次复用时先探活。单条连接被终止也会报 `57P01`，所以保留探活通过的连接。
- 探活失败由 pgx 在事务开始前返回 `driver.ErrBadConn`，让 `database/sql` 换连接。正常流量保持原探活频率。读回调和已执行的业务请求不重放。

## 测试：没设连接串时 PG 测试静默跳过

- 事实：PG 测试读 `TEST_DATABASE_DSN`，没设就 Skip，`go test` 照样输出 ok。
- 后果：本机看到“全绿”，其实 PG 那一半一条都没跑。
- 我们的处理：变量名定义在 `store/storetest/matrix/matrix.go`。CI 会设它，PG 一侧被跳过在 CI 上算失败；本机没有这条保护，跑全量时自己设上，并 grep 输出确认没有 PG 用例被跳过。
- 适用：当前仓库。

## 测试：只在 PG 上暴露的异步问题

- 事实：SQLite 是单进程，通知在进程内同步送达，几乎没有延迟；PG 的通知要经过网络和另一条连接，有可见的延迟。
- 后果：只在 SQLite 上跑，异步更新的问题会被盖住。旧实现里会话列表是异步更新的：PG 上删除接口已经返回 204，马上刷新还能看到被删的会话。
- 我们的处理：存储相关的测试按引擎矩阵在两种引擎上都跑（`store/storetest/matrix`）；列表这类“写完马上要看到”的数据，在写入的同一个事务里算好。
- 适用：当前架构。
