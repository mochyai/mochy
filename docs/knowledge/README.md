# 后端领域知识

这里记的是平台、库、协议本身的事实和踩过的坑：换一个人来写这个项目也一样会遇到的那些。架构和设计决定不在这里，见 `../architecture/`。

每条按同一个格式写：

- 事实：一句话，尽量带上版本、错误码、参数名。
- 后果：不知道这件事会出什么问题。
- 我们的处理：代码里怎么应对，给出路径（相对仓库根目录）。当前代码没有对应处理时，写“旧系统做法：……”，或者写“没有代码处理”。
- 适用：版本或条件。会过时的写明观察时间。

尚未在真上游或独立环境复测的条目需写明观测条件与局限。

## 索引

- [postgres.md](postgres.md)：PG 的 NUL、时钟、隔离级别、xmin、NOTIFY，pgx 的协议和时区，以及 PG 测试的坑。
- [sqlite.md](sqlite.md)：modernc sqlite 的快照漏读缺陷和修法、可重试错误、单进程部署的租约问题。
- [model-protocols.md](model-protocols.md)：各家模型协议的线格式、思考参数、流式与用量细节，以及经网关转发时的通用规律。
- [eino.md](eino.md)：eino adk 的包装顺序、重试和取消的行为，eino-ext 适配器的已知缺陷（已都不用，只作历史参照）。
- [go-runtime.md](go-runtime.md)：HTTP transport 和代理、ErrAbortHandler、SSE 保活、第三方库的内存和存储坑、测试环境限制。
- [docker-and-exec.md](docker-and-exec.md)：PTY、进程组和信号、Windows ConPTY、git 后台维护、Docker 镜像清理和跨架构构建、按 IP 部署的限制。
- [agent-tools-reference.md](agent-tools-reference.md)：对齐工具行为时查到的 Claude Code 和 Codex 原版参数。

## 收录标准

- 只收对其他开发者也成立的事实。只属于某台开发机、某个代理、某个公司网络、官方部署服务器的问题，放在私有的运维文档里。
- 网关和中转的行为写成“部分上游会……”这类通用规律，不写服务商名称，不写渠道特判式的结论。
- 和代码不一致时以代码为准，并在条目里写明。
