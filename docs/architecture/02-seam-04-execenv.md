## 接缝 execenv：执行环境

execenv 规定了“执行世界”该怎么用。执行世界是一个隔离的地方，能读写文件、能启动进程。例子有三种：一个 docker 容器；用户电脑上一个已经审批过的挂载目录；整合某个 attempt 时用的临时目录。（接缝：有多种实现可以替换的边界，每种实现都要通过同一套测试。提供方：接缝的某一个具体实现。attempt：一次运行的一次执行。）

相关的包有四个：

- `execenv`：契约本身的定义，在可 import 白名单内。
- `execenv/execenvtest`：契约测试套件。
- `execenv/shim`：shim 协议的共享实现。它是提供方内部代码，不属于契约。shim 是每个进程外面那层小启动器，下文“词汇”里有解释。
- `execenv/scratch`：只有文件系统的临时工作区 World，是 `execenv` 的兄弟包。它不是 Provisioner 提供方。

契约分两层：

- Provisioner 管世界的生老病死（创建、查看、销毁），而且只有它管。
- World 是打开以后的世界，任何进程都可以借来用（D-execenv-1）。

下图是谁用谁、谁实现谁：

```mermaid
flowchart LR
  host["host<br/>按形态构造提供方<br/>Provider id 注册表"]
  env["environment<br/>Worlds map"]
  tools["tools<br/>Worlds 端口只有 Open"]
  loop["run 的 loop<br/>InternalRun"]
  prov["execenv.Provisioner"]
  world["execenv.World<br/>FS + Process"]
  scratch["execenv/scratch.New"]
  docker["execenv/docker"]
  machine["machine"]
  fake["execenvtest fake"]
  host --> env
  host --> tools
  env --> prov
  tools -->|"Open(ref)"| prov
  prov --> world
  loop --> scratch
  scratch --> world
  docker -.实现.-> prov
  machine -.实现.-> prov
  fake -.实现.-> prov
```

### 契约

下面是契约的完整 Go 定义。每个方法要遵守的承诺，在后面“每个提供方都必须遵守的保证”一节里逐条说。
```go
package execenv

// Provisioner 管理一个提供方的执行世界。所有方法都并发安全，可以在任意进程上调用。
// 签名只在这里定义一次：消费方端口只能逐字复制其中的方法（D-seam-5、D-execenv-20）。
type Provisioner interface {
	// Ensure 按 key 幂等地创建或返回世界，并发调用和跨进程调用都收敛到同一个 Ref。
	// spec.Owner 不拥有 key 指向的资源（例如别人的电脑）时返回 ErrNotFound。
	Ensure(ctx context.Context, key WorldKey, spec Spec) (Ref, error)
	// Inspect 报告原始状态。世界不存在或化身不符时返回 ErrNotFound。
	Inspect(ctx context.Context, ref Ref) (Status, error)
	List(ctx context.Context, label Label) ([]Ref, error)
	// Destroy 是幂等的释放：终止本世界经 shim 启动的全部进程，回收提供方创建的资源。
	// RootOwned=false 时绝不删除根目录内容。Destroy 之后 Open(ref) 返回 ErrNotFound。
	Destroy(ctx context.Context, ref Ref) error
	// Open 只打开已存在的世界，不创建。跨进程调用和重启后调用都可以。
	Open(ctx context.Context, ref Ref) (World, error)
	AttachTerminal(ctx context.Context, ref Ref, t TermSpec) (Terminal, error)
}

// Driver 把提供方必填的 Provisioner 与可选的提供方级小接口显式打包在一起；
// 不支持的可选能力留零值 nil，严禁靠运行期类型断言探测。
type Driver struct {
	Provisioner   Provisioner
	Inventory     Inventory
	Suspender     Suspender
	VolumeCleaner VolumeCleaner
	Dialer        Dialer
	DaemonInfo    DaemonInfo
	Deferrer      Deferrer
}

// Registry 按 Ref.Provider 持有各提供方的 Driver，统一提供 Open 与 DeferRelease。
type Registry map[string]Driver

type WorldKey string
type Label string

// Spec 是 owner 唯一的入口。Ref 和 Label 的作用域分别由提供方和调用方编码。
type Spec struct {
	Owner kernel.OwnerID
	Label Label
	Image string // docker
	Root  string // machine 的工作目录
}
type Ref struct{ Provider, Handle string }
type Status struct{ Alive, RootOwned bool }

type World interface {
	Capabilities() Capabilities
	FS() FS
	Process() Process
	// Browser 返回本世界的只读文件浏览扩展；不支持时返回 (nil, nil)。
	// 带 ctx 使惰性 World 能在首次访问时完成打开与边界校验。
	Browser(ctx context.Context) (Browser, error)
	// Ref 返回能重新打开本世界的引用（D-int-24）。惰性 World 在首次 Ensure 成功前返回零值。
	// 任一次 Process.Start 成功后，Ref 必须非零，且 Provisioner.Open(Ref()) 打开的是同一个世界。
	// 不可寻址的 World（scratch）始终返回零值。
	Ref() Ref
}

// FS 原地写在文件本身上（M60，同旧客户端 cmd/mochy/ops.go）：跟随符号链接，硬链接继续共享内容，
// 文件保留权限和所有者。相对路径从根目录起算，绝对路径按原样使用。
type FS interface {
	// Resolve 只做路径规整；根目录内的 DisplayPath 是相对路径，根目录外是绝对路径。
	// 只有 scratch 把路径限制在根目录内，越出时返回 ErrOutsideRoot（D-int-31）。
	Resolve(ctx context.Context, path string) (Target, error)
	Stat(ctx context.Context, t Target) (Info, error)
	// Read 从 off 起最多返回 max 字节，可能更少（一个传输块），并带上整个文件的 Version。
	// 要整个文件就用 execenv.ReadFile：它循环调 Read，各块 Version 不一致时返回 ErrVersionConflict。
	Read(ctx context.Context, t Target, off, max int64) ([]byte, Version, error)
	// Write 按 Guard（Any、CreateIfAbsent、IfVersion(v)）做条件写，缺的上级目录一并建出，新文件 0644。
	// 检查时刻之前发生的修改返回 ErrVersionConflict。
	Write(ctx context.Context, t Target, data []byte, g Guard) (Version, error)
	Remove(ctx context.Context, t Target, g Guard) error
	ReadDir(ctx context.Context, t Target) ([]Info, error)
	Walk(ctx context.Context, t Target, spec WalkSpec) (WalkResult, error)
	// Extensions 返回本 FS 支持的可选小接口集合（不支持的字段为 nil）。
	// 惰性 FS 在此完成按需打开并按已打开世界的真实能力包装返回。
	Extensions(ctx context.Context) (FSExtensions, error)
}

type FSExtensions struct {
	Searcher    Searcher
	Renamer     Renamer
	Archiver    TreeArchiver
	Extractor   TreeExtractor
	BatchReader BatchReader
}

// Process 按 StartKey 寻址。进程的生命周期与调用方的 ctx 无关。
type Process interface {
	// Start 经 shim 原子地占用 key，然后启动 argv。key 已存在（已启动，或已被 Kill 占位）时返回 nil，不再启动。
	Start(ctx context.Context, key StartKey, c Cmd) error
	// Read 是长轮询：有新字节、已封口或 ctx 取消时返回。封口后读到末尾时 Chunk.Exit 非空。
	// key 从未出现过时返回 ErrNotFound，所以 Read 也可以当 Lookup 用。
	Read(ctx context.Context, key StartKey, off int64, max int) (Chunk, error)
	// Wait 阻塞到封口或 ctx 取消。ctx 取消不影响进程。
	Wait(ctx context.Context, key StartKey) (Exit, error)
	// Kill 终止 shim 进程组或 job object 内的全部进程，顺序为 TERM、等待 grace、KILL。进程已退出时返回 nil。
	// key 尚未启动时原子占位：之后的 Start 不再启动，Exit.Aborted=true。
	Kill(ctx context.Context, key StartKey, grace time.Duration) error
	// Release 幂等地杀掉该 key 下仍在运行的进程（整个进程组），再删除它的输出和去重记录，之后 Read 返回 ErrNotFound。
	Release(ctx context.Context, key StartKey) error
}

type StartKey string
// Cmd 的 Argv 和 Script 恰好给一个（M60）。
type Cmd struct {
	Argv []string // 不经 shell 解释
	// Script 交给世界自己的 shell：用户电脑上是用户的默认 shell，按登录 shell 跑，所以看得到用户的 PATH。
	Script string
	Dir    string
	// Env 加在世界的基础环境之后，后出现的胜出。用户电脑上，基础环境是用户自己的环境，
	// 加 TERM=dumb、NO_COLOR=1，各 pager 都是 cat。
	Env   []string
	Stdin []byte // 有界
}
type Chunk struct {
	Data []byte
	Next int64
	Exit *Exit
}
type Exit struct {
	Code         int
	Signal       string
	Lost, Aborted bool
}

const SealGrace = 2 * time.Second

// Terminal 在对端断开时 Read 返回 io.EOF，Close 结束这个 PTY 会话。
// Waiter 返回可选的退出码等待接口；不支持时返回 nil。
type Terminal interface {
	io.ReadWriteCloser
	Resize(ctx context.Context, rows, cols uint16) error
	Waiter() TerminalWaiter
}

var (
	ErrNotFound        error // 世界、化身或 key 永久不存在：已销毁、已释放、电脑已吊销、owner 不符
	ErrUnavailable     error // 暂时无法完成，可以重试：离线超过 grace、daemon 宕机、文件被占用
	ErrVersionConflict error
	ErrOutsideRoot     error
	ErrUnsupported     error
)
```
临时工作区 scratch 不走 Provisioner，由 host 直接构造：

```go
package scratch // execenv/scratch，D-int-31

// New 返回只有 FS 的进程内 World，它不是 Provisioner。
// dir 由 host 为每次整合 attempt 新建，attempt 结束后由 host 删除。
// FS 基于 os.Root（在 Linux 上等价于 openat2 RESOLVE_BENEATH）。Capabilities 只声明 FS。
// Process() 的所有方法返回 ErrUnsupported，Ref() 返回零值。
func New(dir string) execenv.World
```

### 词汇

**世界本身**

- **Provisioner**：一个提供方的执行世界由它管生命周期，方法有 Ensure、Inspect、List、Destroy、Open、AttachTerminal。所有提供方都只有这一套生命周期方法。消费方的端口只能原样挑其中几个，不能改签名。（端口：上下文 A 需要别人帮忙时自己写的接口，由 host 接上实现。）
- **World**：打开后的执行世界，分 FS（文件）和 Process（进程）两半，外加 `Ref()`。World 借用 Provisioner 的身份，自己不创建世界。`Ref()` 给出一个引用，拿它调 Open 能重新打开这个世界。
- **Ref{Provider, Handle}**：environment 唯一会存下来的环境引用。Handle 里必须带“化身”标识，例如容器 ID。化身指世界的这一次具体实例。化身对不上时返回 ErrNotFound。
- **WorldKey**：调用方给的幂等键：同一个键反复 Ensure，拿到的都是同一个 Ref。取值是分支环境 id，或 machine id 加挂载 id。不能只用工作目录。
- **Spec**：Ensure 的创建参数，有 Owner、Label，以及提供方自己的字段：docker 用镜像，machine 用工作目录。owner 只能从 Spec 传进来，契约里没有单独的 owner 参数。
- **RootOwned**：世界的根目录是不是提供方自己建的。为 false 时（例如用户电脑上的工作目录），提供方绝不删根目录里的内容。
- **Label**：创建时打上的标签，提供方不解读它的内容。调用方把作用域（含 owner）编进去，再用 `List(label)` 找出没人认领的孤儿世界来对账。
- **Capabilities**：World 声明自己支持 FS、Process 里的哪几半。没有的那一半返回 ErrUnsupported。
- **scratch**：host 直接构造的进程内 World，只有 FS（`execenv/scratch.New`）。它用 os.Root 真正把读写限制在根目录里。`Ref()` 是零值，不能凭 Ref 找到它。

**文件**

- **Target**：Resolve 之后得到的世界内文件坐标，带 DisplayPath。它只是把路径规整了一下，不是安全边界。
- **Version**：提供方生成的文件版本标记，用来做条件写：CreateIfAbsent（不存在才建）或 IfVersion（版本没变才写）。

**进程**

- **Cmd**：要跑的命令：显式的 argv（不经 shell 解释）、工作目录、完整的 Env、有大小上限的 Stdin。
- **StartKey**：世界里一个进程的唯一地址，取值是稳定的 Exec ID 加一个后缀。后缀在工具内是确定的，每次算出来都一样。Process 的所有方法都按它找进程，没有别的句柄。
- **Shim**：每个进程都由 shim 启动。shim 先原子地占下 StartKey 目录，再把输出、退出码、自己的 pid 和 boot id（本次开机的标识）写到磁盘上。
- **Output**：合并成一条的输出流，按字节偏移读。主进程退出、再过 SealGrace 之后封口，不再追加。
- **Exit**：进程结束时的原始事实：Code、Signal、Lost（进程没了，但没有退出记录）、Aborted（还没启动就被 Kill 占了位）。
- **Terminal**：活的 PTY 字节流，可以 Resize。不落盘，也不能续读。

### 每个提供方都必须遵守的保证

1. **只有一套方法。** 每个提供方都直接实现 Provisioner，方法签名和契约一字不差，不加 owner 或别的参数。消费方端口只挑一部分方法时，签名也必须一字不差。这样任何提供方都能同时满足接缝和消费方端口。
2. **作用域。** owner 只从 `Spec.Owner` 传进来，在 Ensure 时校验。提供方自己把作用域编进 `Ref.Handle`。之后的调用凭 Ref 就能还原作用域，不再要调用方给 owner。owner 对不上和世界不存在一样，都返回 ErrNotFound。
3. **World 能找回来。** `Open(ref)` 返回的 World，它的 `Ref()` 等于 ref。惰性 World 在第一次 Ensure 成功前，`Ref()` 返回零值。只要有一次 `Process.Start` 成功，`Ref()` 就必须非零。而且 `Provisioner.Open(Ref())` 打开的是同一个世界，按同一个 StartKey 能读到同一个进程。
4. **幂等。** Ensure 按 WorldKey 幂等，Start 按 StartKey 幂等，Destroy、Kill、Release 也都幂等。Release 先杀掉该 key 下仍在运行的进程组，再删输出和去重记录（D-r4b-6）。几个进程同时调用，也只会建出一个世界、启动一次进程。Start 的去重和启动由世界里的 shim 一步原子完成：先 mkdir StartKey 目录，建成了才 exec。所以不会有“标记了但从没启动”的中间状态。
5. **能找到进程。** 只要有 (Ref, StartKey)，任何进程都能 Read、Wait、Kill，包括重启后的进程。Read 返回 ErrNotFound，就能确定这个进程从没启动过。这时再调 Kill 会占住这个位置，迟到的 Start 就不会再把它启动起来。
6. **一定有结局。** 进程没了但没有退出记录时，必须报告 `Exit.Lost`，不能让 Read 或 Wait 永远卡住。这种情况包括容器或电脑重启、shim 已死、boot id 变了。
7. **输出的顺序和封口。** 偏移只增不减，同一个偏移读多少次都是同样的字节。主进程退出后，最多再收 SealGrace 这么久就封口。Exit 只在封口后出现。后代进程还攥着输出的 fd，也不会推迟 Exit。
8. **长轮询。** 没有新数据时 Read 就等着，来了任何新字节就返回。消费方不用自己一遍遍空转去问。
9. **进程不跟着调用方死。** ctx 取消了、调用方进程死了，都不会杀掉进程。只有 Kill 和 Destroy 会。
10. **Kill 杀多大范围。** Kill 终止 shim 进程组里的全部进程（Linux、macOS）。Windows 上终止 job object 里的全部进程：先发 CTRL_BREAK，过了 grace 再 TerminateJobObject。进程组里全是僵尸、返回 EPERM 时，算作成功。有的后代会主动脱离进程组：docker 在 Destroy 时由 cgroup 回收它们，machine 不保证回收。
11. **Destroy 只回收提供方自己建的东西。** RootOwned=false 时，根目录里的内容必须留着。Destroy 之后，旧 Ref 和它下面的全部 key 都返回 ErrNotFound。之后用同一个 key 再 Ensure，得到的是新化身，旧 Ref 不会指向它。
12. **文件的条件写。** 发现检查时刻之前文件已被改过，就返回 ErrVersionConflict。写入是原地写（M60，同旧客户端）：写在符号链接指向的文件上，硬链接继续共享内容，权限和所有者不变；同时在读的人可能看到写了一半的内容，不保证原子。
13. **只有 scratch 限制路径。** Provisioner 提供方不限制路径：相对路径从根目录起算，绝对路径和 `..` 按原样使用，根目录外的路径 DisplayPath 是绝对路径（M60，同旧客户端）。那边的安全边界是 machine 的挂载审批和 docker 的容器隔离。对 scratch，ErrOutsideRoot 是真的边界（D-int-31）：FS 基于 os.Root，每次打开文件都拒绝越出根目录的符号链接和 `..`，返回 ErrOutsideRoot。根目录外的文件不会被读写。
14. **只报原始事实。** 契约不判断超时，不转后台，不给取消分类，内部也不重试。ErrUnavailable（暂时不行，可以重试）和 ErrNotFound（永久不存在）必须分得清清楚楚。
15. **环境。** 进程看到的是世界的基础环境加 `Cmd.Env`。用户电脑上，基础环境是用户自己的环境（M60，同旧客户端）。服务端自己的环境绝不会传进去，比如根密钥、DSN 和渠道 key：desktop 在本进程里跑 machine 的执行器，所以把去掉 `MOCHY_*` 的环境作为基础环境传给它（hostexec.Config.Env）。
16. **不做围栏。** execenv 不校验 store.Lease（租约）。防止副作用重复只靠 StartKey。结果算不算数，由持有 fence 的 attempt 在追加结果时决定（D-execenv-3、D-fence-1）。fence 是写入时附带的租约代号，旧持有者的写入会被拒。

### 各部署形态的提供方

部署形态指同一份代码的三种跑法：desktop（桌面客户端里）、single（单台服务器）、cloud（多实例云端）。

| 提供方 | 包 | 形态 |
|---|---|---|
| docker | `execenv/docker` | single、cloud |
| machine | `machine`（发布的 execenv 提供方） | desktop、single、cloud |
| fake | `execenv/execenvtest` | 测试 |
| vm（S14 示例） | `execenv/vm` | cloud |

**docker**

- 直接实现 `execenv.Provisioner`，只有 cmd 的 catalog 引用它（D-int-38）。
- `Ref.Handle` 是容器名加容器 ID。容器的 StartedAt 一变，就当作化身已失效。
- `Spec.Owner` 和 Label 写进容器的 label。
- 用 detached exec 跑 shim。进程目录是 `/.execenv/proc/<StartKey>/`，里面存输出、退出码、shim pid 和 boot id。
- 不拿 pid 当身份。
- 输出跟容器一起销毁。

**machine**（配对上来的用户电脑）

- 只以标准 `execenv.Provisioner` 的形式提供执行世界，不再另开带 OwnerID 参数的方法。machine 的其他端口（Online/Capabilities、HttpRelay）和执行无关。
- WorldKey 是 machine id 加挂载 id。
- Ensure 校验 `Spec.Owner` 是不是这台电脑配对的 owner，不是就返回 ErrNotFound。
- `Ref.Handle` 带 machine id，之后的调用凭配对行还原作用域。
- RootOwned=false。
- daemon 用同一套 shim 协议。进程目录放在 daemon 自己的状态目录里，不放在工作目录里。
- 跨进程调用走 holder 行、epoch 和 Hint，终端帧走即时中继（D-execenv-17）。
- Windows 上用 job object。

**fake**：内存实现，支持 NewPeer 和全部故障钩子。它自己也要跑完整的契约套件。

**vm**（S14 示例）：用来说明加一个提供方要花多少成本。只需要这一个包，在 main 里加一行按 Provider id 注册，再跑两个契约套件。可以复用 `execenv/shim`。

desktop 在本机执行也走 machine，没有 `execenv/local` 这种直通。这样任何部署形态都绕不开挂载审批（D-execenv-7、D-seam-2）。

临时工作区用 scratch，不登记到 environment。

同一个形态里，docker 世界和 machine 世界可能同时存在。所以按 `Ref.Provider` 明确分派，遇到不认识的 id 就报错（D-execenv-8）。

### 消费方

**environment**

- 持有 `Worlds`（`execenv.Registry`，即 `map[string]execenv.Driver`），按 `Ref.Provider` 挑提供方并直接读 `Driver` 字段判空（不靠类型断言）。
- 沙箱和电脑都走这张表。不另设 Sandbox 端口，不另设 Label 版的 Ensure，也没有单独的 Handle 类型。machine 的 Machines 端口只留 Info 和 Paired（D-int-18）。
- Ensure 时填上 `Spec.Owner` 和编进了 owner 的 Label。只存 (provider id, Ref)。
- 只对自己 Ensure 出来的世界调 Destroy。
- `World(branch)` 内部调的是 Open。

**tools**

- 声明的 Worlds 端口只有一个方法 `Open(ctx context.Context, ref Ref) (World, error)`，一字不差取自 Provisioner。host 按 `Ref.Provider` 查注册表来满足它。
- tools 不依赖 environment，没有 BranchFocus 和 FocusRef（D-int-18）。
- shell、文件工具、spill 和后台命令的语义，只在 World 之上写一次。
- Await 从 `Deferred.Handle` 里取 Ref 和 StartKey。
- 接管时（另一个进程接手没跑完的工作）先调 `Read(key)`。读到了就接着读。返回 ErrNotFound 时：Idempotent 的工具重新 Start；非幂等的工具先 Kill 占位，再记为 interrupted。

**execution（消费方的义务）**

- Start 必须按 (run id, tool_call_id) 幂等。接管前后的两个 attempt 拿到的是同一个 Exec ID。
- tool_call_id 在回合屏障时就已经提交了。
- 清理 kind 在执行持久结束后调 `Process.Release`。

**run 的 loop**（原 agentloop）：InternalRun(toolloop) 用的 World，是 host 通过 `execenv/scratch` 构造的。

**host**（组合根，唯一负责把各部分接起来的地方）

- 按部署形态构造提供方。
- 维护一张 Provider id 到 `execenv.Driver` 的明确注册表（`execenv.Registry`），遇到不认识的 id 就报错。这张表就是 environment 的 Worlds map，host 也拿它满足 tools 的 Open 和 Deferrer 端口。
- 为每个提供方写一句 `var _ execenv.Provisioner` 断言，再写 `var _ tools.Worlds = (execenv.Registry)(nil)` 与 `var _ execenv.Deferrer = (execenv.Registry)(nil)`。签名一旦对不上，编译就失败。

```go
// host 中的编译期断言
var _ execenv.Provisioner = (*docker.Provisioner)(nil)
var _ execenv.Provisioner = (*machine.Provisioner)(nil)
var _ tools.Worlds = (execenv.Registry)(nil)
var _ execenv.Deferrer = (execenv.Registry)(nil)
```

### 契约测试用例

契约测试是一条接缝的所有提供方都要通过的同一套测试。套件需要两个工厂：

- `New()` 返回一个 `execenv.Provisioner`。
- `NewPeer()` 返回第二个实例，后端和第一个共用，身份各自独立。下文的 peer 就指这个实例。

machine 的工厂返回它对外提供的那个 Provisioner，并且走真实的 holder 路由。故障钩子 RestartWorld、MakeUnreachable、Restore，docker 和 machine 都必须提供。

**接口与作用域**

- `ConsumerPortConformance`：编译期断言 docker、machine、fake 都满足 `execenv.Provisioner`，并且 `execenv.Registry` 满足 `tools.Worlds` 与 `execenv.Deferrer`。environment 直接持有 `execenv.Registry`（`map[string]execenv.Driver`），所以套件测的正是它实际调用的方法。
- `EnsureOwnerMismatch`：用不拥有这台电脑或这份资源的 `Spec.Owner` 调 Ensure，返回 ErrNotFound，也不创建世界。
- `EnsureIdempotentConcurrent`：两个 peer 上的 8 个 goroutine 用同一个 key 调 Ensure，拿到同一个 Ref，`List(label)` 只列出一个世界。
- `ListScopedByLabel`：不同 owner 的 Label 各自 Ensure 后，List 只返回本 Label 下的 Ref。
- `WorldRef`：`Open(ref)` 得到的 World，`Ref()` 等于 ref。`Process.Start` 成功后 `Ref()` 非零。在 peer 上 `Open(Ref())`，按同一个 StartKey 能读到同一个进程的输出。

**生命周期**

- `DestroyReleasesOnlyOwned`：Destroy 两次都返回 nil。之后 Open 和 `Read(key)` 返回 ErrNotFound，进程已终止。RootOwned=false 时，事先放进根目录的文件还在。
- `DestroyThenEnsureSameKey`：Destroy 后用同一个 key 再 Ensure。旧 Ref 和旧 key 都返回 ErrNotFound，不会指向新化身。

**FS**

- `FSRoundTripInPlace`：写进去再读回来，内容一致；原地写，写后文件权限不变。
- `FSGuards`：目标已存在时，CreateIfAbsent 返回冲突。用旧 Version 做 IfVersion 写，返回 ErrVersionConflict。Any 总能成功。
- `FSBoundedRead`：大文件按偏移和 max 分段读，拼起来等于原文件。
- 用户电脑上的语义（hostCases，machine 提供方必选；M60，同旧客户端 `cmd/mochy/ops.go`）：
  - `FSWriteKeepsLinks`：经符号链接写，写到它指向的文件；硬链接两端看到同样的新内容，链接本身不被替换。
  - `FSAbsolutePathOutsideRoot`：根目录外的绝对路径按原样读写，DisplayPath 是绝对路径。
  - `FSWholeFileAcrossChunks`：比一个传输块大的文件，`execenv.ReadFile` 读回来等于原文件。
  - `ScriptSeesLoginPath`：Script 在登录 shell 里跑，看得到用户 profile 设的 PATH。
- `ScratchOutsideRoot`（scratch）：经指向根目录外的符号链接和 `..` 路径去 Read、Write、Remove，都返回 ErrOutsideRoot。根目录外那个哨兵文件的内容不变。
- `ScratchNoProcess`（scratch）：Capabilities 只声明 FS，`Process()` 的所有方法返回 ErrUnsupported，`Ref()` 是零值。

**Process**

- `ArgvNotShell`：参数里带 `;`、`$()`、`*`，原样传给进程。
- `StartKeyOnce`：两个 peer 同时用同一个 key 调 Start。命令每跑一次，就往世界里某个文件追加一行。断言这个副作用的次数是 1。
- `StartCrashRetry`：让一个实例在 Start 中途崩掉，再在 peer 上用同一个 key 重试。副作用次数仍是 1，而且能读到完整输出。
- `ReadUnknownKeyNotFound`：从没 Start 过的 key，Read 和 Wait 都返回 ErrNotFound。
- `KillBeforeStartFences`：对没启动的 key 先 Kill 再 Start。命令不会跑，`Exit.Aborted=true`。
- `OutputOffsets`：分段 Read 拼起来等于完整输出。同一个偏移重复读，字节相同。Exit 只在读到末尾时出现。
- `ReadBlocksUntilData`：没有新数据时 Read 等着，进程写出字节后在有限时间内返回。ctx 取消时立刻返回。
- `BackgroundDescendantDoesNotHangExit`：跑 `sh -c 'sleep 60 & echo x'`，Exit 在 SealGrace 加一点余量之内出现。
- `ReconnectAfterRestart`：扔掉一个实例再新建一个，用 `Open(ref)` 加 `Read(key, off)` 从断点接着读，Wait 能拿到 Exit。
- `WorldRestartLosesProcess`：进程还在跑时调 RestartWorld，在有限时间内拿到 `Exit.Lost=true`，不会一直卡住。
- `CtxCancelDoesNotKill`：取消 Wait 的 ctx 后，进程还在跑，之后能读到完整输出。
- `KillTree`：子进程和孙进程都被终止。对已经退出的进程调 Kill，返回 nil。
- `RawExitFacts`：非零退出码和被信号杀掉，都原样报告，不当作错误。
- `Release`：Release 后 Read 返回 ErrNotFound，再 Release 一次仍返回 nil。
- `ReleaseRunning`：对仍在运行的 key 调 Release，进程在有限时间内结束，之后 Read 返回 ErrNotFound（D-r4b-6）。
- `EnvInherited`：世界跑在其身份下的用户的环境（测试进程里设的哨兵变量）看得到，加上非交互默认值（TERM=dumb、cat 作 pager），`Cmd.Env` 后出现的胜出。服务端自己的变量不进世界由组合方保证：desktop 的 `TestUserEnvDropsHostVariables`、hostexec 的 `TestConfigEnvIsTheBase`。
- `UnsupportedCapability`：没声明的能力返回 ErrUnsupported，和 `Capabilities()` 的声明一致。

**故障与跨进程**

- `Unavailability`（docker、machine 必选）：调 MakeUnreachable 后返回 ErrUnavailable，不是 ErrNotFound。Restore 后同一个 key 能接着读。
- `HolderMovesMidRead`（machine）：读到一半时 holder 换到了 peer，接着读不丢字节，也不重复。
- `RevokeDuringRead`（machine）：电脑被吊销后，Read 返回 ErrNotFound。

**Terminal**

- `TerminalEchoAndResize`：写进去的字节会被回显。Resize 后 `stty size` 输出新尺寸。
- `TerminalCloseOnDisconnect`：Close 后 PTY 里的 shell 被终止，对端 Read 返回 io.EOF。

### 不在契约内

下面这些不归 execenv 管：

- 超时、转后台 yield、10 分钟默认值和 30 分钟上限。这些是 tools 的策略。
- shell 语义（`bash -lc`、`pwsh`）。由 tools 在 Process 之上写一次。
- 挂载审批、焦点和继承。这些归 environment 和 inbox。
- owner 和 Label 怎么编码。由 environment 决定，提供方不解读 Label 的内容，只拿它做比较。
- 文件搜索。它就是在 Process 上跑一个 `rg` 进程。
- 沙箱 confine 策略和路径强制约束（openat2）。它们是 Provisioner 提供方的内部实现，不算契约里的安全边界。例外是 scratch 的 os.Root 边界，见保证第 13 条。
- machine 上主动 setsid 脱离进程组的后代进程。不保证回收。
- 对不走这套协议的外部写入者，做严格的比较并交换。POSIX 和 Windows 都做不到。
- 跨进程路由、holder epoch 和 shim 的实现细节。这些是提供方内部的事。
- 输出留多久。由 execution 的清理 kind 决定什么时候调 Release。
- Terminal 的持久化和续读，以及 stdout/stderr 分开、交互式 stdin、文件监听、配额。现在还没有真正用到它们的消费方（YAGNI）。
