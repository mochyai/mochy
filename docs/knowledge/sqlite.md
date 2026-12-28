# SQLite（modernc.org/sqlite）

纯 Go 的 SQLite 驱动 modernc.org/sqlite 的行为事实，以及单进程部署相关的坑。路径相对仓库根目录。

## v1.40.1 之前：ctx 在取行之后取消，连接会卡在旧快照上

- 事实：modernc sqlite v1.40.1 之前，ctx 恰好在某次取行（step）之后结束时，驱动会漏掉一次语句 reset。这条没 reset 的语句让池里那条连接一直停在旧的读快照上，之后这条连接上的读都看不到新提交的行。v1.34.5 上实测 1500 次里 349 次漏读。
- 后果：表现为偶发的 “store not found”、刚写进去的行读不到。长轮询这类经常取消 ctx 的调用方最先遇到，但所有用 SQLite 的地方都会遇到。
- 我们的处理：依赖已升到 v1.61.1（`go.mod`），Begin/BeginRead 直接把调用方的 ctx 交给驱动（`store/sqlite/engine.go`）。契约测试里专门有一条用例：ctx 在取行之后取消，后续读仍能看到新提交（`store/storetest/cancel_cases.go` 的 `cancelledReadsKeepCommitsVisible`，子测试名 `CancelledReadsKeepCommitsVisible`）。去掉修复时 v1.34.5 必挂，v1.40.1 及以上都通过。
- 适用：modernc sqlite < v1.40.1。

## 绕开上面那个缺陷的两种做法都有问题

- 事实：曾试过两种绕法。一是在调用方用 `context.WithoutCancel` 包住存储调用；二是在存储层“每个事务独占一条连接，ctx 结束就丢掉这条连接”。第二种会让驱动的中断 goroutine 和连接的 Close 同时操作同一个 sqlite 句柄，引出新的竞态，接着还出现了测试死锁（当时误以为是升级驱动导致的，后来查明死锁来自这套做法本身）。
- 后果：绕法放在调用方，等于让每个使用方都要知道驱动的毛病；放在存储层又改出新问题。
- 我们的处理：驱动缺陷修在存储层，并在契约测试里放一条专门的用例；能升级驱动就升级驱动。升级依赖单独评估、实测之后再定，不为了让某个测试过而顺手改 `go.mod`。
- 适用：经验，与版本无关。

## SQLITE_INTERRUPT 可以重试

- 事实：ctx 到期时驱动会中断正在执行的语句，返回 `SQLITE_INTERRUPT`。BUSY、LOCKED（写锁持有超过 busy_timeout）也是同类“稍后再试就可能成功”的错误。
- 后果：如果把这些当成普通错误直接上抛，调用方会把可以重试的情况当成失败。
- 我们的处理：`store/sqlite/engine.go` 的 `classify` 把 BUSY、LOCKED、INTERRUPT 归为 `store.ErrRetryable`；COMMIT 时出 IOERR 归为 `ErrCommitUnknown`（本地文件，COMMIT 失败通常已回滚，除非磁盘本身出错）。
- 适用：modernc sqlite v1.61.1。

## v1.60 起要求 Go 1.26

- 事实：modernc sqlite v1.60 及以上要求 go 1.26。
- 后果：升级 sqlite 会连带把 `go.mod` 的 go 指令抬到 1.26，所有构建环境都要跟上。
- 我们的处理：`go.mod` 当前是 go 1.26.0、sqlite v1.61.1。
- 适用：2026-11 观察。

## -race 加多包并行时很慢

- 事实：纯 Go 的 modernc sqlite 在 `-race` 下解析和执行语句很慢。默认并行度（同时跑 10 个包）加 `-race` 时，曾观察到单次文件系统调用要 2–4.5 秒。
- 后果：带 SQLite 的用例超出测试自己的时间预算，看起来像死锁或正确性问题，其实是性能问题。
- 我们的处理：全量 race 测试用 `-p 4`。不加大超时，也不减测试负载，因为那会削弱契约测试。升级到 v1.61.1 后，执行环境的契约测试从 17–29 秒降到约 8 秒，问题缓解了，但 `-p 4` 仍保留。
- 适用：2026-11 观察。

## 单进程部署也会有“两个自己”

- 事实：桌面版只有一个进程，但笔记本合盖超过租约时长再打开，本进程的派活循环会用新一代租约接管自己的任务，而旧的 goroutine 还在继续写。
- 后果：“单进程所以租约和代号可以在内存里核对”是错的。在内存里核对，合盖恢复后会出现两份写入。
- 我们的处理：租约和代号核对留在数据库里，两种引擎一样。SQLite 额外利用文件锁：拿到状态目录的独占锁后，把上一次启动留下的存活行全部标记失效，崩溃进程持有的东西可以马上接管（`store/sqlite/open.go` 的 `Open` 注释，接管逻辑在 `store/app/process.go`）。
- 适用：当前架构。

## 写只用一条连接，读用 WAL 连接池

- 事实：SQLite 同一时刻只允许一个写事务。多个连接抢写锁时，后来的会等 busy_timeout 然后报 BUSY。普通 `BEGIN` 开的事务在第一次写时才拿写锁，读了一半再升级成写可能直接失败。
- 后果：多连接并发写会频繁 BUSY；读后写的事务会在中途失败。
- 我们的处理：写事务只在一条连接上跑，用 `BEGIN IMMEDIATE` 一开始就拿写锁；读走 WAL 模式下的连接池（`store/app/ports.go` 的 `Engine` 注释，实现在 `store/sqlite/`）。
- 适用：SQLite 所有版本。
