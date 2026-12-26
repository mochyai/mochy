# Docker、进程与命令执行

在容器、用户电脑上跑命令时，操作系统和工具本身的行为事实。路径相对仓库根目录。

## 终端与进程

### PTY 下 stdin 不会 EOF

- 事实：在 PTY 里跑的命令，stdin 是终端，永远不会读到 EOF。没有输入就去读 stdin 的命令（`cat`、`jq .`、`git commit` 打开编辑器、分页器）会一直挂着。
- 后果：agent 跑一条普通命令，结果卡到超时。
- 我们的处理：命令环境固定带 `TERM=dumb NO_COLOR=1 PAGER=cat GIT_PAGER=cat GH_PAGER=cat`（`machine/hostexec/shell.go` 的 `processEnv`，假实现 `execenv/fake/spawn.go` 相同）。
- 适用：通用。

### 判断“前台进程在等输入”只有 Linux 能做

- 事实：按“前台进程组阻塞在 read(tty)”判断命令在等输入，只能在 Linux 上靠 /proc 做。Python REPL 阻塞在 pselect6，这个办法测不到。x86_64 上 `ptrace_scope=1` 时读不到 `/proc/PID/syscall`。
- 后果：跨平台的“命令在等输入”提示做不准。
- 我们的处理：没有依赖这个判断。
- 适用：2026-10 实验。

### macOS 上全是僵尸的进程组，kill 返回 EPERM

- 事实：macOS 上 `kill(-pgid, sig)` 对成员全是僵尸的进程组返回 EPERM；Linux 返回 0。进程组成员收到 TERM 退出、还没被回收时就是这种状态。
- 后果：随后补发 KILL 会“失败”，把正常退出误判成杀不掉；用 `kill(-pgid, 0)` 判断组是否还活着也会误判。
- 我们的处理：`machine/hostexec/group_unix.go` 的 `signalGroup` 忽略 ESRCH 和 EPERM；`groupAlive` 把只剩僵尸（EPERM）的组当作已经结束。
- 适用：macOS。

### bash 在 fork 和 exec 之间收到的 SIGINT 会丢

- 事实：bash 跑外部命令时，在子进程 fork 之后、exec 之前收到的 SIGINT 会丢。
- 后果：“发 SIGINT 后命令应该结束”的测试，用 `sleep` 当被测命令时偶发失败。
- 我们的处理：旧系统做法：中断类测试用 bash 内建的忙循环 `while :; do :; done`，不用 `sleep`。
- 适用：bash。

### 读子进程的环境变量

- 事实：macOS 26 对 Apple 平台二进制（`/bin/sh`、bash、zsh、sleep、perl 等）通过 `kern.procargs2` 或 `ps -E` 只返回路径和参数，不返回环境变量。Linux 上 `Start` 之后、`execve` 之前，`/proc/<pid>/environ` 读到的仍是父进程的环境。
- 后果：靠环境变量标记来找子进程（比如找某个会话起的进程），在 macOS 上对只由系统二进制组成的进程查不到；Linux 上刚启动就读，读到的是错的。
- 我们的处理：需要读子进程环境的测试，re-exec 测试二进制自己（`os.Args[0]`），不用系统二进制；Linux 上轮询，直到读到的是子进程自己的环境。待核实：当前代码和旧系统里都没找到对应的测试，这条做法来自当时的排查记录。
- 适用：macOS 26、Linux。

### Windows ConPTY

- 事实：`os/exec` 挂不上 pseudoconsole，要自己用 `CreateProcess` 加 `STARTUPINFOEX` 和 `PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE` 启动。ConPTY 不会在命令退出时自己挂断，要等进程退出后调 `ClosePseudoConsole`，代价是这个 tty 命令起的后台子进程随之结束。输入里的 LF、CRLF 要转成 CR。
- 后果：直接用 os/exec 拿不到终端；不关 pseudoconsole，读输出的一端永远等不到结束。
- 我们的处理：`machine/hostexec` 已提供完整的 Windows 实现（`machine/hostexec/conpty_windows.go`、`machine/hostexec/job_windows.go`、`machine/hostexec/shim_windows.go`、`machine/hostexec/sys_windows.go`）：`startOnConsole` 用 `CreateProcess` 加 pseudoconsole 与 Job Object 启动交互进程，输入经 `enterAsCR` 把 LF/CRLF 转成 CR，进程退出后由 `hangup` 调用 `ClosePseudoConsole` 结束输出流。
- 适用：Windows 10 1809 及以上。

## 调用外部命令

### 计时放进命令本身

- 事实：工具“让出”（yield）的时刻有检测开销，不精确。
- 后果：拿 yield 时刻做边界判定、外部倒计时、按 yield 算速率，都会出错。
- 我们的处理：需要精确计时的命令，把计时写进命令本身（`timeout`、`curl -m`、`expect`）。注意 macOS 默认没有 `timeout` 命令，脚本里不要依赖它。
- 适用：通用。

### git 2.55 起 commit 返回后后台还持有锁

- 事实：git ≥ 2.55 在 commit 之后会启动脱离的后台维护（detached maintenance），在 commit 命令返回之后仍持有 `objects/maintenance.lock`。这时去遍历并读取 `.git` 目录，可能遇到文件刚被删掉的 ENOENT。
- 后果：“git 命令返回后马上读 .git”的代码偶发失败。CI runner 升级到 2.55 后出现过。
- 我们的处理：旧系统做法：这类调用一律带 `-c maintenance.auto=false`。当前代码没有这种调用。
- 适用：git ≥ 2.55。

## Docker 与构建

### docker exec 的结束要看 inspect 和 exec_die，不能看输出断开

- 事实：dockerd 先回 exec start 的请求、后把 exec 标成 running，刚启动的 exec inspect 出来是 `Running=false, Pid=0, ExitCode=0`，像是“成功退出”。命令留下的后台子进程拿着输出不放时，命令本身退出了输出也不断开。events 请求先回响应头、后订阅，中间的 exec_die 会丢。
- 后果：按输出 EOF 或一次 inspect 判结束，会把还没跑的命令当成退出 0，或一直等一个早已退出的命令。
- 我们的处理：`environment/sandbox/docker/wait.go`：结束是 `!Running && (Pid!=0 || ExitCode!=0)`；先订阅 exec_die（`Since: "1"` 让 dockerd 回放缓冲里的事件，exec ID 唯一，不会撞到旧事件），再 inspect；断流后重新订阅再 inspect；输出 EOF 时也 inspect（启动失败的 exec 没有 exec_die）。旧系统同样做法。
- 适用：Docker 28。

### Docker 客户端的版本协商与并发首调

- 事实：`github.com/moby/moby/client` v0.6.4 默认在首次请求时懒协商 API 版本；`Client.getAPIPath` 调 `checkVersion` 时会丢弃 `Ping` 失败的错误，继续无锁读取 `cli.version`，而另一条并发请求随后协商成功时会在锁内写入 `cli.version`。
- 后果：首次 Ping 失败（例如 daemon 尚未就绪或短暂失败）后，并发发出的请求在 `-race` 下会与后续协商成功路径产生数据竞争，同时第一次调用也不会立即把 Ping 失败返回给上层。
- 我们的处理：`environment/sandbox/docker/api.go` 的 `negotiated.ready` 在 `c.mu` 锁下先显式调用一次 `Ping(ctx, client.PingOptions{NegotiateAPIVersion: true})`，成功后再放行后续调用，失败时立即返回给调用方、留待下次再协商；`Ensure`、`Open`、`List`、`Owned`、`Ping` 等入口均先过它。测试 `TestConcurrentFirstCallsNegotiateOnce` 覆盖并发首次调用。
- 适用：github.com/moby/moby/client v0.6.4。

### 容器重启后 PID 从头分配，/tmp 还在

- 事实：`docker restart` 后容器里的 PID 重新从 1 开始，可写层（包括 /tmp）保留。
- 后果：记在容器文件里的 PID 在重启后可能指向另一个进程。
- 我们的处理：`environment/sandbox/docker` 的进程记录里每个 PID 都带内核启动时间（`/proc/PID/stat` 第 22 列），不符就当作已经不在，不发信号；runner 不在了而没写 seal 时，读者把记录封成 lost。
- 适用：Linux 容器，2026-11 在 OrbStack（Docker 28）上观察。

### docker image prune -a 不看 tag

- 事实：`docker image prune -a` 只看镜像有没有被容器（包括已停止的）引用，不看有没有 tag。
- 后果：给回滚用的旧镜像打 tag 保不住它，prune 一样会删。
- 我们的处理：要保留的镜像按 ID 排除，或者不用 `prune -a`。
- 适用：2026-11 观察。

### 在 Apple Silicon 上用 QEMU 构建 amd64 镜像，bun 会 SIGILL

- 事实：arm64 的 Mac 上用 `--platform linux/amd64`（经 QEMU）构建镜像时，bun 的 x64 二进制在 `vite build` 时报 SIGILL。
- 后果：本地测 Docker 构建失败，CI 上（原生 x86_64）却没问题。
- 我们的处理：本地测 Docker 构建时去掉 `--platform linux/amd64`。
- 适用：arm64 Mac，2026-10 观察。

## 文件读写与版本

### 超过 256 KiB 的文件用元数据作 Version

- 事实：对每个文件都算全量 SHA-256，大文件在 `Stat`、乐观锁守卫和按段读取时会被反复整文件扫描。因此各执行环境实现（`environment/sandbox/docker/fs.go`、`machine/hostexec/fsops.go`）按 256 KiB 分档：不超过 256 KiB 算全量 SHA-256；超过 256 KiB 改为基于 stat 元数据的 `m:...` 版本（宿主机在 darwin/linux 上含 dev/ino/size/mtime/ctime，其余平台与 Docker 容器侧用 size/mtime）。
- 后果：
  - 大文件接受有限的 TOCTOU 窗口：内容被原地改写且在元数据粒度内保持大小与时间戳不变时，版本可能感知不到（Docker 容器侧没有 ctime/ino，仅靠 size/mtime；单次读取中靠读取前后 fstat 复查或比对 tar 头与 `PathStat` 大小拦住并发变更）。
  - Docker 容器侧写完超过 256 KiB 的文件后需要再做一次 `statPath` 拿版本号，写入与 stat 之间存在短暂窗口；若文件在此期间消失，不能返回 `fs.ErrNotExist`，而是返回普通错误让上层按“写入结果未确认”处理。
  - 滚动升级跨过分档版本上线边界时，旧实例对大文件发出的 SHA-256 `Version` 与新实例算出的 `m:...` 不同，首次带乐观锁写回会报 `ErrVersionConflict`，调用方按既有冲突流程重读一次即可收敛。
- 我们的处理：256 KiB 以下继续全量哈希守住小文件强一致；256 KiB 以上接受上述权衡以换取 O(1) `Stat`/守卫与有界流式读取，`m:` 前缀保证两套版本空间互不冲突。
- 适用：全部部署形态（`environment/sandbox/docker/fs.go`、`machine/hostexec/fsops.go`）。

## 部署相关的平台限制

### 按 IP 部署时证书和 WebAuthn 的限制

- 事实：WebAuthn 不允许用 IP 地址作 RP ID。Let's Encrypt 从 2026-01-15 起正式签发 IP 证书，有效期 6 天。
- 后果：只有 IP、没有域名的部署可以拿到 HTTPS，但用不了 passkey 这类依赖 WebAuthn 的登录方式。
- 我们的处理：影响按 IP 部署时的身份方案选择，目前没有专门代码。
- 适用：2026 年起。

## 沙箱底座、网络隔离与云端 MicroVM

### 中性 Debian 默认镜像与 `cmd/sandbox-helper`

- 事实：不同用户可能自带任意 Linux 基础镜像（Alpine、Debian、Ubuntu 等），不保证容器内预装 `rg`、GNU `find` 或 `socat`。
- 我们的处理：默认沙箱镜像切为中性 Debian 基础镜像，并配套极简静态编译二进制 `cmd/sandbox-helper`（内置 `execenv/fsearch` 文件搜索、有界目录列举 `ls`、以及供预览代理转发容器回环端口的 5 字节帧式 `dial`）。Docker 与 E2B 提供方按架构自动投递该辅助二进制，容器内 `rg` 不可用时无缝回退到 `mochy-helper grep`。
- 现状与待评估：`sandbox-helper.amd64` 与 `sandbox-helper.arm64` 目前作为外部文件旁路携带（官方服务端镜像打进 `/usr/local/libexec/mochy/`，源码直编 `cmd/server` 时需另跑 `make sandbox-helper` 生成到 `dist/`，未内嵌进服务端单二进制），运行时按容器镜像自身的架构经 `CopyToContainer` 写入 Linux 容器的 `/tmp/.mochy-execenv/mochy-helper`（仅支持 `amd64`/`arm64` 的 Linux 容器）。后续可重新评估更整洁的携带与注入方式。
- 适用：`cmd/sandbox-helper`、`internal/execenv/fsearch`、`internal/environment/sandbox/helper`、`internal/environment/sandbox/docker`、`internal/environment/sandbox/e2b`。

### Docker 托管网桥 `mochy-sandbox` 与宿主机防火墙

- 事实：Docker 默认 `bridge` 网络允许容器互通、直接访问宿主机回环/网关和云元数据地址（`169.254.169.254`），不适合承载不可信隔离环境。
- 我们的处理：`cmd/server` 拒绝不安全的 `network_mode`（`bridge`、`host`、`container:*`），默认接入托管网桥 `mochy-sandbox`（开启 ICC 禁止容器互通），配合 `scripts/sandbox/setup-firewall.sh` 封锁私网/链路本地/元数据段并可选启用金丝雀连通性探针（`CanaryAddr`）。只有强隔离运行时（如 Kata/gVisor）或防火墙探针通过时，`/api/capabilities` 才对外宣告 `isolation_available = true`（`MOCHY_SANDBOX_REQUIRE_FIREWALL` 可控）。
- 适用：单机与自建 Docker 沙箱部署。

### E2B 云端 MicroVM 沙箱（`--sandbox=e2b`）

- 事实：多实例云端在无特权宿主机或追求硬件虚拟化强隔离时，可以直接对接 Firecracker MicroVM 的 E2B 协议（不依赖本地 Docker daemon）。
- 我们的处理：`internal/environment/sandbox/e2b` 以纯 Go 标准库实现 E2B Control Plane（创建带 `Idempotency-Key`、分页列表、原生 `pause`/`connect` 休眠与冷恢复、`timeout` 续期、销毁）与 `envd` Connect-RPC（流式进程、文件读写、PTY 终端与通过 `mochy-helper dial` 转发的回环预览拨号）。默认强制 `allowPublicTraffic: false` 并校验私网段在 `denyOut` 中；缺失有效隔离配置时 fail-closed，拒绝宣告强隔离。桌面端（`cmd/desktop`）按架构规则禁止链接 E2B 与 Docker。
- 适用：单机与多实例云端（`cmd/server --sandbox=e2b` 或 `e2b.enabled: true`）。
