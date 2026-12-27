## 接缝 blob（对象存储）

blob 是存文件字节的那一层，也就是对象存储。它是一条接缝：接口只有一套，背后的实现可以换（本地目录或 S3）。每个具体实现叫一个提供方。

- 接口定义在 `blob` 包里，归 store 上下文（durable-infra）所有。上下文指一块独立的业务，有自己的数据和规则。
- 契约测试放在 `blob/blobtest`。契约测试是所有提供方都必须通过的同一套测试。

blob 的方法签名只在本节定义（D-blob-22）。战略层和 store 上下文的文档里出现下面这些名字时，都按本节理解：

- `PutIfAbsent` 就是 `Put`。
- `GetRange` 就是带 `GetOpts` 的 `Get`。
- CAS（先比对版本、一致才写入）已删除。
- 能力位（比如 `PublicURLReachable()`）通过 `Capabilities()` 读取。能力位是表示“这个实现支持什么”的开关。
- 提供方的包统一叫 `blob/localfs` 和 `blob/s3`（旧写法 `store/data/localfs` 按此理解）。

为什么只能有一份签名：Go 按方法集的结构匹配接口，一个提供方只能实现一套方法。如果同时存在几份签名，总会有某个消费方满足不了。

### 契约（接口长什么样）

一句话概括：对象写一次就不再变，每个 key 在写入前由调用方绑定到唯一一份内容；写入时必须申报大小和哈希，提供方边写边校验。完整接口如下。

```go
package blob

// Store 是对象存储。所有方法并发安全。
// 对象写入后不可变，没有 CAS。
type Store interface {
	// Put 边写边校验申报的 Size 和 SHA256；校验不符时返回 ErrMismatch，对象不被创建。
	// 调用方保证每个 key 写入前只绑定一份确定的内容：相同内容的重复 Put 返回 nil 或 ErrExists，
	// 原内容不变；支持原子创建的提供方（localfs）对已存在的 key 写入不同内容也会返回 ErrExists。
	// 返回 nil 表示对象已持久，并且完整可见。
	// 确定结果只有四种：ErrExists、ErrMismatch、ErrInvalidKey、发送前 ctx 已取消。
	// 其他错误都表示结果未知：key 要么不存在，要么就是这次写入的完整内容。
	Put(ctx context.Context, key string, r io.Reader, opts PutOpts) (Info, error)

	// Get 返回完整对象，或按 Offset/Length 截取的一段（Length<0 表示读到末尾）。
	// 调用方负责 Close。越界返回 ErrInvalidRange。
	Get(ctx context.Context, key string, opts GetOpts) (io.ReadCloser, Info, error)

	// Stat 只读元数据。SHA256 是写入时校验过的值。不存在时返回 ErrNotFound。
	Stat(ctx context.Context, key string) (Info, error)

	// Delete 无条件执行，并且幂等：key 不存在时返回 nil。
	// 不保证删除后能立刻用同名 key 重新创建。
	Delete(ctx context.Context, key string) error

	// List 无序遍历 prefix 下的对象。
	// 只用于回放层清理和运维排查，不用于 GC。
	List(ctx context.Context, prefix string) iter.Seq2[ListEntry, error]

	// SignedURL 生成限时、限方法的 URL。
	// GET 的 TTL 上限 7 天。
	// PUT 的 TTL 上限 15 分钟，必须绑定 Size（≤5GiB）、ContentType 和 SHA256。
	SignedURL(ctx context.Context, key string, opts SignOpts) (Signed, error)

	// Capabilities 返回构造时确定的能力位，进程生命周期内不变。
	Capabilities() Caps
}

type SHA256 [32]byte

type PutOpts struct {
	ContentType string
	Size        int64
	SHA256      SHA256
}

type GetOpts struct{ Offset, Length int64 }

type Info struct {
	Key         string
	Size        int64
	ContentType string
	SHA256      SHA256
}

type ListEntry struct {
	Key  string
	Size int64
}

type SignOpts struct {
	Method      string // GET | PUT
	TTL         time.Duration
	ContentType string
	Size        int64
	SHA256      SHA256
	Filename    string
}

// ExpiresAt 取请求的 TTL 与凭据到期时间中较早的一个。
// Headers 是客户端必须原样发送的请求头。
type Signed struct {
	URL       string
	Method    string
	Headers   http.Header
	ExpiresAt time.Time
}

type Caps struct{ PublicURLReachable bool }

// 用 errors.Is 识别。其他错误一律视为结果未知的传输故障。
var ErrNotFound, ErrExists, ErrMismatch, ErrInvalidKey, ErrInvalidRange error

// ValidKey 是两种提供方共用的唯一键规则。
func ValidKey(key string) error

// InlineSafe 是唯一的可内联类型白名单：image/png、jpeg、gif、webp 和 text/plain。
// 其余类型强制下载。
func InlineSafe(contentType string) bool
```

下面几项是故意不放进接口的：

- 没有版本号 `Version`（D-blob-2）。对象写了就不变，key 也不复用，所以 key 本身就能标识内容。
- 没有修改时间 `ModTime`，也没有 `startAfter`（D-blob-10）。垃圾回收（GC）不靠它们。
- `Get` 不支持 `IfVersion`（D-blob-7）。对象不会变，分几次按范围读，也不会拼出两个版本的内容。
- `List` 只返回 `Key` 和 `Size`（D-blob-21）。S3 的 ListObjectsV2 不返回 ContentType 和 checksum。要补齐就得对每个对象再调一次 Head，而 List 的用途用不到这两项。

### 词汇

- **Key**：对象的名字，由调用方自己起。规则统一由 `blob.ValidKey` 判定：
  - UTF-8，用 `/` 分段；
  - 不以 `/` 开头，不含 `.` 或 `..` 段；
  - 每段不超过 80 字节，总长不超过 512 字节。

  两种提供方接受的 key 完全一样。
- **Object（对象）**：某个 Key 下一份完整的字节内容，再加上 ContentType 和 SHA256。每个 Key 只写一次，写完内容不变；删掉的 Key 也不再复用。
- **SHA256**：对象全部字节的摘要（`[32]byte`）。每次写入，提供方都按申报值校验一遍。`Stat` 返回的就是校验过的值。
- **单写者铸键**：每个 Key 只由一个写者生成，这是调用方的责任。比如 files 用 owner/ULID，capture 用会话/段号。判断重试结果要靠这条前提。
- **SignedURL（签名 URL）**：一个限时、限方法的 URL，附带浏览器必须原样发送的请求头。浏览器拿着它直接上传或下载字节，不经过业务 API。
- **Caps.PublicURLReachable**：签名 GET URL 能不能被公网上的第三方（模型厂商）拉到。为 false 时，model 把图片直接内联进请求。
- **InlineSafe**：`blob` 包里唯一的“可以直接在浏览器里显示”的类型白名单。它决定签名 GET 是直接显示还是强制下载。

### 每个提供方必须守住的保证

1. **不可变，一 key 一内容**（D-blob-1）。每个 key 在写入前就由调用方绑定到唯一确定的内容（新 ULID 或内容哈希），重复写入同一份内容幂等（返回 nil 或 `ErrExists`），已有内容不变。支持原子创建的提供方（`localfs`）还会拒绝向已有 key 写入不同内容并返回 `ErrExists`。小对象和走分段上传的大对象都是这样。

   blob 层不提供 CAS。原因是事实只存在 DB 里：先写一个新 key（或在 DB 中先锁定内容摘要），再在带 fence 的 Tx（事务）里提交对它的引用。fence 是写数据时附上的租约代号，代号过时数据库就拒写。blob 层再做 CAS，就和 D-fence-1 的围栏、行 version 重复了。
2. **完整性**（D-blob-19）。每个对象的字节都和写入时申报的 Size、SHA256 一致。Put 和签名 PUT 都适用；对不上时对象不被创建。`Stat` 和 `Get` 返回的 `Info.SHA256` 就是校验过的值，调用方不用把内容读回来自己算哈希。
3. **原子可见**。读者只会看到两种状态：“不存在”或“完整对象”。`Put` 返回 nil 时，对象已经持久：
   - localfs：先写临时文件并 fsync，校验通过后用 link 原子地创建正式文件，再 fsync 目录。Windows 上依赖 NTFS 元数据日志。
   - s3：以 PutObject 或 CompleteMultipartUpload 成功为准。不发 `If-None-Match:*`，以兼容未实现条件写入的 S3 兼容存储。
4. **结果未知时怎么办**（D-blob-13）。Put 只有四种结果是确定的：`ErrExists`、`ErrMismatch`、`ErrInvalidKey`、发送前已取消。其他错误都表示结果未知，但对象不会只写一半。
   - 因为 key 只由一个写者绑定一份内容，重发同一份字节的 `Put` 是幂等的：拿到 `nil` 或 `ErrExists` 都表示对象已就位。
   - 需要确认时，用 `Stat` 比对 SHA256。
   - 哈希校验发生在对象可见之前，所以 `ErrMismatch` 一定表示对象没有创建。
5. **强一致**。`Put` 返回后，任何进程的 `Get`、`Stat`、`List` 都立即能看到。`Delete` 返回后，`Get` 和 `Stat` 立即返回 `ErrNotFound`。做不到这一点的 S3 兼容后端过不了契约测试，不允许接入。
6. **读和删可以同时发生**（D-blob-14）。读者打开对象期间，`Delete` 可以成功，已经打开的读者照常读完。Windows 上 localfs 用 `FILE_SHARE_DELETE` 打开读句柄。删除挂起期间名字还被占着，但 key 不复用，所以无害。
7. **键规则一致**（D-blob-12）。非法 key 在任何 I/O 之前就返回 `ErrInvalidKey`。两种提供方接受和拒绝的 key 完全相同。文件系统是否区分大小写、有哪些保留名、NAME_MAX（单个文件名长度上限）是多少，都不影响结果。
8. **不带围栏**（D-blob-3）。blob 没有租约（Lease），也不参与 `store.Tx`。正确顺序是先落盘，再在带 fence 的 Tx 里提交引用（先落盘再引用）。这样做唯一的代价是可能留下没人引用的孤儿对象，由 files 的上传意向收尾。
9. **签名 PUT 绑定完整内容**（D-blob-11）。Size、ContentType、SHA256 和 `x-amz-meta-sha256` 都签进请求（`localfs` 额外带 `If-None-Match:*`；`s3` 省略条件写入头以兼容主流 S3 兼容存储）。下面任一情况都会被拒，对象不被创建：
   - 任一签名项和实际请求不符；
   - 请求体哈希和申报值不同；
   - 签名被篡改、已过期或方法不对。

   这样 URL 即使泄露或被重放，也只能幂等写回同一份申报字节，无法写入其他内容或篡改元数据。
10. **签名 GET 不会在应用的源下执行用户内容**（D-blob-18）。`InlineSafe` 以外的类型，一律强制 `Content-Disposition: attachment` 和 `application/octet-stream`，浏览器只会下载。S3 预签名设不了 CSP，所以两种提供方用不同手段达到同一个保证：
    - localfs 的 Handler 额外加 `nosniff` 和 `CSP sandbox`；
    - s3 的端点必须和应用不同源，由 host 启动时校验。
11. **如实报告有效期**（D-blob-17）。`ExpiresAt` 不晚于请求的 TTL，也不晚于凭据到期时间（STS 临时凭据会让 URL 提前失效）。
12. **失败有上限**。提供方只做有限次重试（使用 SDK 标准重试策略），ctx 取消时及时返回。

### 各部署形态的提供方

同一份代码有三种部署形态：desktop（桌面客户端）、single（单台服务器）、cloud（多实例云端）。

| 提供方 | 形态 | `PublicURLReachable` |
|---|---|---|
| `blob/localfs` | desktop、single | 恒为 false |
| `blob/s3` | cloud；single 也可以通过配置选用 | 取自配置（D-blob-5） |

`blob/s3` 的 `PublicURLReachable` 要从配置读，因为能不能从公网访问是部署上的事实，代码推断不出来。

host 拒绝 `form=cloud` 搭配 `localfs`，原因是多台机器之间不共享这个目录。并发正确性本身不是问题，因为 link 跨进程也是正确的。

**blob/localfs**

- **key 怎么映射成路径**（D-blob-12）：每个路径段做可逆转义，`[a-z0-9_-]` 以外的字节转成小写 `%xx`。目录段加前缀 `d`，叶段（最后一段）加前缀 `f`。这样带来四个结果：
  - 转义后只剩小写字符，不受大小写影响；
  - Windows 保留名都以 c/p/a/n/l 开头，加了前缀就撞不上；
  - `a` 和 `a/b` 可以同时存在；
  - 单段最长 1+3×80=241 字节，不超过 NAME_MAX。
- **元数据存哪**（D-blob-15）：对象文件带一个定长头部，存 ContentType 和 SHA256，和内容随同一次 link 一起原子生效。Size 等于文件长度减去头部长度。按范围读时跳过头部。
- **写入过程**：写临时文件时同时算 SHA256、数字节数，和申报值一致才 link。并发创建由 `os.Link` 保证恰好一个成功，不用进程锁（D-blob-6）。临时文件放在 `root/tmp`，不在 key 的命名空间里，启动时清理。
- **构造时检查**：构造时探测文件系统支不支持硬链接，不支持就报错。
- **签名服务**（D-blob-4）：host 把 `Handler()` 挂到 `/blob/`，用 HMAC 校验签名。签名 PUT 和 `Put` 走同一条校验加创建的路径。因此三种形态都走同一条 UploadPlan 路径，host 只负责挂载。

**blob/s3**

- **上传方式**：按申报的 Size 选单次 PutObject 还是分段上传。Size 事先知道，所以可以直接选。
- **整对象 SHA256 怎么校验、怎么读回**（D-blob-20）：
  - 单次上传带 `x-amz-checksum-sha256`，由 S3 校验，`BadDigest` 映射为 `ErrMismatch`。
  - 分段上传时每段带自己的 checksum，提供方在本地累计整个对象的 SHA256。对不上就 Abort，对上了才 CompleteMultipartUpload。
  - 两条路径都省略 `If-None-Match:*`（兼容不支持条件写入的 S3 兼容存储），并把校验过的值写进 `x-amz-meta-sha256`，`Stat` 读的就是这个值。这样做是因为 S3 分段上传只给按段组合出来的哈希，HeadObject 读不到整个对象的值。
- **申报签名 PUT**：签进 `Content-Length`、`Content-Type`、`x-amz-checksum-sha256` 和 `x-amz-meta-sha256`（不带 `If-None-Match:*`）。元数据头和 checksum 头签成同一个值，客户端没法单独篡改元数据。
- **旧客户端直传**：旧前端只发 Content-Type，不提供大小、摘要或其他签名头。`SignOpts.Unmeasured` 只允许上传到 `StagingKey` 的临时命名空间，绑定类型和有效期；S3 临时对象的 `Info.SHA256` 可以为零。files 首次使用时读取内容，检查大小、计算 SHA256/MD5，先在 DB 中按版本 CAS 钉死该对象的摘要，再以普通 `Put` 保存到正式键，最后准备对应云空间文件并在同一事务发布附件与条目；这样即使并发提交且临时对象被覆写，也只有一个摘要胜出、不会把不同内容竞态写入正式键。临时对象由原 pending 回收任务在签名到期后删除；签名重放只能改变临时对象。三种形态共用这条流程。代价是首次使用时有一次读取和两份不可变对象写入，后续使用直接读取已提交元数据。申报上传保持原校验规则。
- **签名 GET**：用 `response-content-type` 和 `response-content-disposition` 处理白名单以外的类型。
- **有效期**：`ExpiresAt` 不超过 STS 凭据的到期时间。

**blob/s3 的实现（MP-43）**

- 只有一个 aws-sdk-go-v2 原生 client，不用 gocloud（D-mp43-1）。blob URL 带 `prefix=` 时，所有调用（Put、分段上传、Get、Stat、Delete、List、签名 GET 和 PUT）都经同一个 `key()` 拼上前缀，List 返回的 key 去掉前缀（code:platform#55）。
- 配了 `presign_endpoint` 时，签名用的 client 由主 client 的 Options 克隆，只换 BaseEndpoint；Put、Get、签名 GET 前的 Stat 都走内网端点（commits-1#17）。
- 配了 `presign_public_origin` 时，SDK 签完才替换交付给客户端的协议、主机和端口，代理回源时恢复签名用的 Host。任一选项非空都声明 `PublicURLReachable` 为真。见[反向代理配置](../quickstart.zh-CN.md#通过反向代理直传-s3)。
- blob URL 接受的参数和旧 gocloud 的对照见 D-mp43-2，其余参数打开时报错。凭据只走 AWS 默认链。
- 写入省略 `If-None-Match:*`，校验不符（`BadDigest` / `XAmzContentChecksumMismatch` / `InvalidDigest`）映射为 `ErrMismatch`，其余交由 SDK 默认重试策略处理。
- 不超过 20MB 的对象先在内存里校验再发；更大的分段上传，每段 8MiB（D-mp43-4）。
- 签名 GET 先 Stat 拿类型，用 `blob.Download` 的规则签进 `response-content-*`（D-mp43-5）。
- 上面第 10 条“s3 的端点必须和应用不同源，由 host 启动时校验”**还没有做**：新系统的 server 只监听 loopback，应用的公网来源（反向代理后的域名）不是可靠的输入；等 cloud 形态配置了公网来源时再加。

```mermaid
flowchart LR
  Def["blob 定义包<br/>Store / ValidKey / InlineSafe"]
  LFS["blob/localfs<br/>desktop | single"]
  S3["blob/s3<br/>cloud | single 可选"]
  Test["blob/blobtest<br/>契约测试套件"]
  LFS -->|"按结构满足接口"| Def
  S3 -->|"按结构满足接口"| Def
  Test -->|"验证"| LFS
  Test -->|"验证"| S3
```

### 消费方（谁在用 blob）

**files（主要消费方）**

- 每个内容版本起一个新 key。
- 签发 URL 或调用 `Put` 之前，先在 DB 里写一条上传意向，记下申报的 Size、ContentType 和 SHA256。上传意向就是“我准备往这个 key 写这样一份内容”的登记。
- 浏览器直传完成后，用 `Stat` 核对这三项，再在 Tx 里提交引用，并把意向消费掉。
- GC 只看意向行和引用行（D-blob-10）。
  - 意向行在 Put 之前就写好了，所以 DB 是完整的索引。
  - 提交引用和 GC 回收都对同一条意向行做 CAS，恰好一方胜出，不会留下指向已删对象的引用。
- SpaceEntry 的令牌 CAS 留在 DB 里。
- files 的 `Blobs` 端口（files 自己声明“我需要什么”的接口）：
  - 在 app 层声明，直接使用 blob 的类型。
  - 取 `Store` 方法的子集：`Put`、`SignedURL`、`Stat`，以及带 `GetOpts` 子集的 `Get`。
  - `blob/localfs` 和 `blob/s3` 按结构直接满足这个端口（D-blob-23）。
  - `domain.ContentHash` 和 `blob.SHA256` 之间只是一行类型转换，在 app 层完成。
  - 不为它单独写 `files/data/blob` 适配器包，没有必要。这一点偏离了 ddd 发现的建议。
  - 原端口里的 `SignPut`、`Open(off,n)`，分别改写成 `SignedURL(PUT)` 和 `Get(GetOpts)`。

**memory（经 files）**

- 每次整合记忆的结果，写成 `.memory/` 下的一个新 key。
- 文档头、水位（`ConsolidatedThrough`，表示已经整合到哪）和当前 key 的引用，放进 DB 里的一个小聚合，在带 fence 的 Tx 里用 version CAS 一起提交。
- 不存在 `DocStore.CAS`（D-blob-24）。水位是进度事实，事实只在 DB 里。引用和水位在同一个 Tx 里提交，接管重跑时就不会重复合并。

**capture（录制）**

- 一份录制是一个 gzip bundle，key 由开始那天的 UTC 日期、录制 id 和 bundle 的 SHA256 推出，所以同一份内容重写落在同一个 key 上，遇到 `ErrExists` 就当作已经写过；内容变了就是新 key，行提交后删旧的。
- 录制用一个自己的 Store，不和 files 共用。保留期扫描用 `List` 按日前缀找过期的 bundle 并删掉（D-mp48-7），这是 D-blob-10 说的清理用途。

**model**

- model 自己声明的窄接口只包含 `Capabilities()`（D-blob-9）。
- 图片字节和 URL 一律经 files 做 owner 校验后再拿（C009），model 不直接调 `Get` 或 `SignedURL`。

### 契约测试

入口是 `blobtest.Run(t, newStore)`。下面每个用例，每个提供方都必须通过。

- **RoundTrip**：Put 之后，Get 和 Stat 返回相同的字节、Size、ContentType 和 SHA256。0 字节的对象和超过分段阈值（20MB）的对象都要通过。
- **Integrity**：申报错误的 SHA256 或 Size（偏大、偏小）时返回 `ErrMismatch`。之后 key 不存在，可以再用正确内容创建。小对象和分段对象各跑一遍。
- **NotFound**：对不存在的 key，Get 和 Stat 返回 `ErrNotFound`，Delete 返回 nil。删除后 Get 立即返回 `ErrNotFound`。
- **CreateOnly**：所有提供方都必须通过同内容的顺序与并发幂等 Put（返回 `nil` 或 `ErrExists`，内容不变）；支持原子创建的提供方（`localfs`、内存实现）额外断言不同内容的第二次 Put 返回 `ErrExists`、并发 Put 恰好一个成功。小对象和分段对象各跑一遍。
- **AckLost**（写成功但回复丢了）：
  - s3 在 HTTP client 外包一层，已提交的写入返回 2xx 后丢掉响应（效果和丢响应的代理相同，TLS 端点也能用，D-mp43-9）；
  - localfs 在 link 之后注入失败。
  - 随后重试得到 `ErrExists`（`localfs`/内存实现）或 `nil`/`ErrExists`（`s3`），Stat 的 SHA256 和原内容一致。
- **AtomicVisibility**：写到一半取消，或 reader 报错之后，key 不存在，临时文件也不出现在 List 里。
- **DeleteWhileReading**：读者打开期间 Delete 成功，读者照样读完全部字节。Windows CI 上同样通过。
- **Range**：从偏移处读、读到末尾都正确；越界返回 `ErrInvalidRange`。
- **KeyRules**：两种提供方对同一组样例判定一致。下面这些都能独立读写：`a` 和 `a/b` 并存、`A` 和 `a` 并存、`con`、`a:b`、结尾带点或空格、80 字节和 81 字节的段。MinIO 在有对象 `a` 时不列出 `a/b`（仍能读写），`Subject.UnlistedUnderObject` 写明这个原因，这类 key 只用 Stat 和 Get 检查（D-mp43-9）。
- **List**：只返回前缀内的对象，Size 正确，写入后能看到，删除后消失。
- **SignedURL GET**：
  - 普通 http 客户端能取回字节。
  - `text/html` 返回 attachment 和 nosniff（localfs 还有 CSP sandbox）。
  - 过期、被篡改、方法不对的请求被拒。
  - TTL 超过 7 天时报错。
- **SignedURL PUT**：
  - 以下情况都被拒：请求体和申报的 SHA256 不符、Size 或类型不符、缺少已签名的请求头（支持 `CreateOnly` 的提供方额外断言覆盖已有 key 被拒）。被拒后 key 要么不存在，要么保持原内容。
  - 全部相符时，Stat 返回申报的 SHA256。
  - TTL 超过 15 分钟或 Size 超过 5GiB 时报错。
  - `ExpiresAt` 不晚于请求的 TTL。
- **Capabilities**：多次调用返回值相同。

在哪些环境跑：

- localfs 在 Linux、macOS、Windows 上跑。
- s3 对 docker 里的 MinIO 兼容实现跑（`blob/blobtest/s3server`，镜像 `pgsty/silo`，D-mp43-9），每个用例一个新前缀，所以整套契约也走了一遍前缀。`MOCHY_REQUIRE_S3=1` 时没有 docker 就失败，CI 设它。
- 设置 `BLOBTEST_S3_URL`（一个 blob URL，凭据走 AWS 默认链）后，可以在部署前对目标对象存储的 staging bucket 跑同一套测试，不带 MinIO 的例外（D-blob-16），验证真实服务端的校验和、分段上传与预签名行为。

### 不在契约内的内容

| 不在契约内 | 由谁负责或怎样处理 |
|---|---|
| 与 `store.Tx` 的原子性 | 靠先落盘再引用，加上 files 的上传意向衔接 |
| 覆盖、CAS、Version、ModTime、copy/rename、版本历史 | 不提供。新内容用新 key |
| 按哈希寻址与去重 | 不做。SHA256 只用于校验，不参与键 |
| owner 授权与受保护前缀 | files |
| 上传意向、引用和 GC 策略 | files，以及各拥有方注册的 work kind |
| 配额、限流、静态加密与 KMS | 提供方配置 |
| 可续传的分段上传 API、超过 5GiB 的浏览器直传、CDN、病毒扫描 | 不做 |
| 沙箱内文件和工具结果 spill 文件 | execenv |
