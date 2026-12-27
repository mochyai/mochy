# Android 验证与门禁指南

这篇说明怎样证明一次 `android/` 改动是正确的、每一层用什么手段测试，以及哪些机械门禁会在本地提交和构建时直接拦住违规代码。

每项检查的状态标记：

- **【已强制】**：在预提交钩子、单测或 Gradle 构建中自动执行，违规即退出非零。
- **【规划中】**：架构规则已定，随对应业务模块落地时同步接入。

## 1. 验证原则

1. **门禁默认关着失败（Fail-Closed）。** 找不到源码根目录、没有文件匹配过滤规则、缺少必要工具或任何一条断言不满足时，门禁必须报错退出非零，绝不静默跳过报绿。
2. **零棘轮基线。** `android/scripts/guard/ratchet/*.txt` 全部保持为空文件（允许命中数为 `0`），`android/scripts/guard/shape.sh` 遇到任何 `review ` 阈值越界直接 `exit 1`。新模块从第一天起不欠技术债。
3. **虚拟时钟与本地真实协议栈，零 `Thread.sleep`、零外网依赖。**
   - 协程调度、防抖、重连退避与动画时间轴一律用 `kotlinx.coroutines.test.runTest` 虚拟时间推进；`ratchet.sh` 的 `test_sleep` 规则硬禁止 `Thread.sleep`。
   - HTTP、SSE 与 WebSocket 传输测试一律连本地进程内 `okhttp3.mockwebserver.MockWebServer`，走真实的 JSON 序列化、HTTP 状态码、分块流与帧解析，不给传输客户端造单实现 mock 接口。
4. **双实现接缝必配共享契约测试。** 凡是为了隔离 Android 硬件/系统依赖而抽出的接口（如 `CredentialStore`），必须写一套抽象契约测试类，让纯 JVM 内存实现与 Android 平台实现共同继承并通过全部边界用例。
5. **增量快路径必配差分测试。** 流式事件折叠（`AGUIStreamReducer`）、增量 Markdown/Diff 解析与断线续接，必须在每个事件切点或随机切点上与“全量事件一次性重放”做精确相等断言。

## 2. 提交与交付前跑什么

在仓库根目录下运行门禁脚本，在 `android/` 下运行 Gradle 验证：

| 时机 | 必跑命令 | 通过标准 |
|---|---|---|
| 每次修改代码后 | `bash android/scripts/guard/shape.sh`<br>`bash android/scripts/guard/ratchet.sh` | 输出 `shape: ok`（或仅含未越过 `review` 的早鸟提示）且 `ratchet: ok (...)`，退出码为 `0` |
| 新增或修改单测 / 分层结构 | `cd android && ./gradlew --no-daemon testDebugUnitTest` | `ArchitectureGuardTest` 与全部层单测 100% 通过 |
| 交付候选提交前 | `cd android && ./gradlew --no-daemon testDebugUnitTest lint assembleDebug` | 单测、Android Lint、Debug APK 全链路编译零错误 |
| 涉及打包、混淆或资源收缩配置 | `cd android && ./gradlew --no-daemon assembleRelease` | R8 收缩与 Release 构建通过 |
| 暂存并准备 `git commit` 前 | `bash scripts/guard/hygiene.sh --staged` | 输出 `hygiene: ok`（无密钥、无本机路径、无超 1 MiB 文件、无可执行二进制） |
| 磁盘受限环境跑完 Gradle 后 | `rm -rf android/build android/app/build` | 立即释放中间编译缓存，保护根分区剩余空间 |

## 3. 分层测试矩阵

| 架构层 | 测试运行环境与工具 | 必测内容 |
|---|---|---|
| **L0 Domain**<br>`com.mochy.android.domain.**` | 纯 JVM（`JUnit 4` + `runTest`），毫秒级执行 | `ServerIdentityScope` 隔离键不变量；RFC 7636 `PKCE` `S256` 标准向量；`AGUIStreamReducer` 正常流、工具并发、推理流、任意切点断流 `remnant` 续接差分等价；`ConversationMapLayoutEngine` 树坐标无重叠与主干高亮；`MonitorSchedule`；`CloudSpacePathRules` 路径穿越拦截；`MochyToolNameCatalog` 全工具名映射。 |
| **L1 Transport & Persistence**<br>`com.mochy.android.transport.**` | JVM `MockWebServer` + 双实现契约测试 | `HTTPClient`（Bearer 注入、`/api/capabilities` 三形态解析与 `identity == "local"` 识别、错误码映射）；`SSEClient`（`text/event-stream` 分块帧拼接、游标重连、取消协程时底层 socket 立即关闭）；`TerminalSessionClient`（`terminal.v1` WebSocket 帧读写与窗口尺寸同步）；`MediaDataClient`；`CredentialStore` 抽象契约测试（覆盖存取、覆盖写、按 `(serverId, userSub)` 隔离删除、空值边界，由 `InMemoryCredentialStore` 与 `KeystoreCredentialStore` 共同兑现）。 |
| **L2 Domain Stores**<br>`com.mochy.android.stores.**` | 纯 JVM `runTest`（`StandardTestDispatcher` 虚拟时间）+ 连 `MockWebServer` 的真实 L1 Client + `InMemoryCredentialStore` | `StateFlow` 状态迁移（加载、乐观更新、失败回滚、重试）；切换 `(serverId, userSub)` 时旧 `CoroutineScope` 立即取消、在途慢请求绝不污染新账号状态的竞态用例。 |
| **L2.1 DesignSystem & L2.5 Shared**<br>`designsystem.**` / `shared.**` | 纯 JVM 算法测试 + Compose 语义/渲染单测 | OKLCH → sRGB 色域裁剪与对比度数学精度；7 组预设强调色与自定义色派生一致性；Plus Jakarta Sans `fontFeatureSettings = "liga 0, clig 0, calt 0"` 配置不变量；114 枚图标与 18 家厂商徽标目录完整性（无空路径、无缺失键）；`AgentSymbol` / `CompactSymbol` 关键帧周期边界数学；Markdown 与 ANSI VT100 解析器差分用例。 |
| **L3 Features & L4 App**<br>`features.<name>.**` / `app.**` | JVM 状态机测试 + Compose 语义树断言 | 按无障碍语义与 `testTag` 验证交互状态机（输入框发送后焦点保留、工具卡连续文件编辑合并、`AskUser` / `Gate` 状态流转、预测式返回退场状态、多服务端切换原子重置）。 |

## 4. 机械门禁详解

### 4.1 架构与依赖门禁：`ArchitectureGuardTest.kt` 【已强制】

位于 `app/src/test/java/com/mochy/android/arch/ArchitectureGuardTest.kt`，随每次 `./gradlew testDebugUnitTest` 自动运行，同时兼容工作目录在仓库根、`android/` 或 `android/app/`：

1. **归属层完整性**：扫描 `app/src/main/java/com/mochy/android` 下全部 `.kt` 文件，校验文件路径与 `package` 声明一致，且严格落入 `domain`、`transport`、`stores`、`designsystem`、`shared`、`features.{sidebar,chat,cloudspace,environments,settings,onboarding}`、`app` 之一；任何越界野生包直接判失败。
2. **严格单向依赖边**：
   - `domain` → `[]`
   - `transport` → `[domain]`
   - `stores` → `[domain, transport]`
   - `designsystem` → `[domain]`
   - `shared` → `[domain, designsystem]`
   - `features.<f>` → `[domain, stores, designsystem, shared]`（仅可访问自身 `<f>` 子包，`allowedFeatureEdges = emptySet()`，跨 Feature import 零容忍）
   - `app` → `[domain, transport, stores, designsystem, shared, features.*]`
3. **L0 纯净度与 L1 I/O 独占**：
   - `domain` 出现任何 `android.*`、`androidx.*`、`okhttp3.*`、`SharedPreferences`、`KeyStore`（含 import 与全限定名）即失败；
   - 除 `transport` 外的任何层出现 `okhttp3.*`、`android.content.SharedPreferences`、`java.security.KeyStore`、`android.security.keystore.*`、`javax.crypto.*`、`androidx.browser.*`、`java.net.HttpURLConnection` 即失败；
   - 全工程任何层出现 `androidx.compose.material.*` 或 `androidx.compose.material3.*` 即失败。
4. **L2 Store 隔离与封装**：
   - `stores` 层内严禁跨 Store import 或在同包内引用其他 `*Store` 类型（来自 L1 `transport` 的 `CredentialStore` 除外）；
   - `stores` 层内所有类型为 `*Client` 的构造属性、成员属性或返回 `*Client` 的方法必须带 `private` 修饰符。
5. **禁绝单实现接口**：
   - `src/main` 中每一个非 `sealed`、非 `fun`、非 `annotation` 的 `interface Name`，在 `src/main` + `src/test` 中必须至少有 2 个不同的具名 `class` 或 `object` 实现（支持多行主构造函数、泛型与委托语法解析）。
6. **门禁自检（变异证明）**：
   - `ArchitectureGuardTest` 内置合成代码片段自检用例，逐一证明“跨 Feature import、向上反向 import、公开 `store.client`、Store 引用兄弟 Store、`transport` 之外使用 `okhttp3`、单实现接口、L0 引用 `android.*`”都会触发明确的违规报告，防止门禁正则或解析逻辑退化空转。

### 4.2 硬性规模门禁：`android/scripts/guard/shape.sh` 【已强制】

复用根目录 `scripts/guard/shape.sh --android` 读取 `android/scripts/guard/shape.conf`：

- 生产代码（`app/src/main/**/*.kt`）：`320` 行提示（`note`），**`400` 行硬上限（`review` → 直接 `exit 1`）**；
- 测试代码（`app/src/test/**/*.kt`、`app/src/androidTest/**/*.kt`）：**`800` 行硬上限（`review` → 直接 `exit 1`）**；
- 单目录直属非测试 `.kt` 文件数：`20` 个提示（`note`），**`25` 个硬上限（`review` → 直接 `exit 1`）**。

### 4.3 零基线棘轮门禁：`android/scripts/guard/ratchet.sh` 【已强制】

规则定义在 `android/scripts/guard/ratchet.conf`，`ratchet/*.txt` 全部为空（0 容忍）：

- `silent_catch`：禁止 `app/src/main` 中出现空 `catch (...) {}`（含跨行仅空白或注释）、吞异常对象的 `catch (_: ...)`，以及未挂 `.onFailure` 的裸 `runCatching { ... }.getOrNull()`。
- `composable_io`：禁止 `designsystem/`、`shared/`、`features/` 中出现 `okhttp3`、`SharedPreferences`、`KeyStore`、`HttpURLConnection`。
- `raw_tokens`：禁止全工程 `app/src/main` 出现 `androidx.compose.material*`、`MaterialTheme`、`Icons.`；禁止 `designsystem/` 以外出现 `Color(0x...)` 与 `.sp`。
- `test_sleep`：禁止 `app/src/test` 与 `app/src/androidTest` 出现 `Thread.sleep(...)`。
- `process_refs`：禁止注释中引用内部工单、PR、阶段或轮次编号（保留 `ANDROID-NATIVE-R1` / `ANDROID-NATIVE-R2` 架构决策编号）。

### 4.4 静态分析、全图构建与提交卫生 【已强制】

- **Android Lint（`./gradlew lint`）**：检查 `AndroidManifest.xml`、API 35..36 兼容性、数据备份提取规则、未使用或缺失资源及安全隐患，`abortOnError = true`。
- **APK 构建（`./gradlew assembleDebug` / `assembleRelease`）**：确认 Compose Compiler（Kotlin 2.1）、资源表与 R8 规则在真实构建管线下完整闭合。
- **提交卫生（根目录 `scripts/guard/hygiene.sh`）**：由 `.githooks/pre-commit` 自动调用，串联 `gitleaks` 拦截密钥、本机 `/Users/...` 路径、会话目录、内网主机名、编译出的可执行二进制及超过 1 MiB 的大文件。

## 5. 状态一览

| 检查项 | 命令或位置 | 状态 |
|---|---|---|
| 五层单向依赖、Store 封装、Feature 零互引、禁单实现接口 + 门禁自检 | `./gradlew testDebugUnitTest`（`ArchitectureGuardTest`） | 【已强制】 |
| 各层纯 JVM 单元测试（`runTest` 虚拟时钟） | `./gradlew testDebugUnitTest` | 【已强制】 |
| 硬性文件行数与目录规模门禁（400 / 800 / 25） | `bash android/scripts/guard/shape.sh`（含 `pre-commit`） | 【已强制】 |
| 零基线反模式棘轮（`silent_catch`、`composable_io`、`raw_tokens`、`test_sleep`、`process_refs`） | `bash android/scripts/guard/ratchet.sh`（含 `pre-commit`） | 【已强制】 |
| Android Lint 静态检查 | `./gradlew lint` | 【已强制】 |
| Debug / Release APK 编译验证 | `./gradlew assembleDebug` / `assembleRelease` | 【已强制】 |
| 提交卫生与密钥扫描 | `bash scripts/guard/hygiene.sh --staged` | 【已强制】 |
| `L1` `MockWebServer` 传输测试与 `CredentialStore` 双实现契约测试 | `./gradlew testDebugUnitTest`（`HTTPClientTest` / `SSEClientTest` / `CredentialStoreContractTest` / `ChatAttachmentClientTest`） | 【已强制】 |
| `L0` `AGUIStreamReducer` 任意切点断线续接差分测试 | `./gradlew testDebugUnitTest`（`AGUIStreamReducerTest`） | 【已强制】 |
