# Mochy Android：给接手开发的人和 agent

先读[仓库开发指南](../AGENTS.md)，再读这一页，再按第 5 节的路由表读对应文档。规则以本仓库的文档和代码为准；个人记忆、会话历史、外部笔记都不是依据。

## 1. 这是什么

本目录（`android/`）是 Mochy 的纯原生 Android 客户端：Kotlin 2.1+ 与 Jetpack Compose，`compileSdk = 36`，`targetSdk = 36`，`minSdk = 35`，JDK 21。

- **纯原生实现**：零 WebView 壳，零 Flutter / React Native / KMP 混合运行时，零重型第三方框架（不引 Dagger / Hilt / Koin / Retrofit / Room / Jetpack Navigation XML）。
- **编译期根除 Material 3**：`libs.versions.toml` 与 `app/build.gradle.kts` 不引入 `androidx.compose.material3` 与 `material-icons-*`，只依赖 `androidx.compose.foundation`、`ui`、`ui-graphics`、`ui-text`、`animation`、`runtime`。紫色 tonal 容器、`Card`、`TopAppBar`、`Switch`、`NavigationBar`、Material `Icons.*` 与 Roboto `MaterialTheme` 在编译期即不可用。
- **直连原生后端协议**：与根目录 Go 后端（`github.com/mochyai/mochy`）的 `/api/*` 原生接口、AG-UI 1.0 流式事件（`?profile=3&remnant=1`）、WebSocket `terminal.v1` 终端协议以及 `/api/push/devices/{id}` 推送注册接口直接通信，完整适配单机（`single`，内置账号或 OIDC）、云端多实例（`cloud`，OIDC）与桌面端探测友好拦截（`desktop`，`identity == "local"`）。

## 2. 红线

违反下面任何一条的改动不能合并。每条后面的括号写机械检查手段；写“评审”的在合并前逐条核对。

1. **Web 像素级对齐（`WEB-PIXEL-PARITY`），禁绝 Material 3 视觉与组件。** 对话区按真人 IM 呈现；所有色彩、字号、材质、动效与图标对齐 Web 设计系统。任何 Android 原生平台适配必须登记在 `ANDROID-NATIVE-R1` 或 `ANDROID-NATIVE-R2` 决策账本中，未登记的差异按缺陷处理。（编译期无 `material3` 依赖 + `scripts/guard/ratchet.sh` 的 `raw_tokens` 规则 + `ArchitectureGuardTest`）
2. **五层严格单向依赖（依赖方向等于调用方向）。** 代码严格落入 `L0 domain` → `L1 transport` → `L2 stores` / `L2.1 designsystem` → `L2.5 shared` → `L3 features.<name>` → `L4 app`，严禁反向 import、跨层回调逃逸或新建未登记顶层包。（`ArchitectureGuardTest`）
3. **L0 领域层纯 Kotlin。** `com.mochy.android.domain.**` 严禁出现 `android.*`、`androidx.*`、`okhttp3.*`、`SharedPreferences`、`KeyStore` 引用，保证所有协议折叠、布局与调度算法在纯 JVM 下毫秒级可测。（`ArchitectureGuardTest`）
4. **外部 I/O 与系统凭据只进 L1。** `com.mochy.android.transport.**` 是唯一允许触碰 `okhttp3`、SSE、WebSocket、Android Keystore、`SharedPreferences`、Custom Tabs 的层；UI 与 Store 严禁直接读写网络或持久化 API。（`ArchitectureGuardTest` + `scripts/guard/ratchet.sh` 的 `composable_io` 规则）
5. **Store 间零耦合、零客户端泄漏、切账号确定性取消。** `com.mochy.android.stores.**` 严禁互相 import 或持有其他 `*Store` 引用，跨 Store 联动一律在 `L4 AppContainer` 编排；Store 内的 `*Client` 属性必须声明为 `private`（严禁暴露 `store.client`）；切换 `(serverId, userSub)` 时必须取消旧 `CoroutineScope` 并重建内存态。（`ArchitectureGuardTest` + Store 作用域单测）
6. **Feature 间零横向依赖（`allowedFeatureEdges = []`）。** `com.mochy.android.features.<name>.**`（`sidebar`、`chat`、`cloudspace`、`environments`、`settings`、`onboarding`）之间严禁互相 import；跨页面复用面板下沉至 `L2.5 shared`，路由与跨页协调上提至 `L4 app`。（`ArchitectureGuardTest`）
7. **视觉值与排版只走 DesignSystem Token。** `Color(0x...)` 与 `.sp` 字面量只许出现在 `com.mochy.android.designsystem.**`；全应用强制使用 Plus Jakarta Sans 并关闭连字（`fontFeatureSettings = "liga 0, clig 0, calt 0"`）；图标只使用对齐 Web 的 114 枚矢量图标目录与 18 家模型厂商徽标。（`scripts/guard/ratchet.sh` 的 `raw_tokens` 规则）
8. **禁绝单实现仪式接口。** `src/main` 中每一个非 `sealed`、非 `fun` 的 `interface`，在 `src/main` + `src/test` 中必须至少有 2 个具名 `class`/`object` 实现（如真实现加内存替身，并配共享契约测试）；只有一个实现的类型直接注入具体类。（`ArchitectureGuardTest`）
9. **错误不静默，协程取消不吞没。** 生产代码禁止空 `catch (...) {}`、吞异常的 `catch (_: ...)`，以及无 `.onFailure` 处理的裸 `runCatching { ... }.getOrNull()`；捕获 `Exception` 或 `Throwable` 的分支必须优先重抛 `CancellationException`。（`scripts/guard/ratchet.sh` 的 `silent_catch` 规则 + 评审）
10. **不写渠道特判，不擅自改变已有业务行为。** 按服务端 `/api/capabilities` 与模型能力字段渲染，不按渠道名或模型名写死分支；新增上限、默认值或删减交互前先核对 Web 行为文档与 UI 规格。（评审）
11. **测试确定性，零 `Thread.sleep`。** 协程时序一律用 `kotlinx.coroutines.test.runTest` 虚拟时钟推进，HTTP/SSE/WebSocket 传输层用本地 `MockWebServer` 验证，严禁在单测或仪器测试里调用 `Thread.sleep`。（`scripts/guard/ratchet.sh` 的 `test_sleep` 规则）
12. **零棘轮债务、硬性规模上限与提交卫生。** 所有 `scripts/guard/ratchet/*.txt` 基线恒为 `0`（零容忍硬禁止）；生产源码 `<= 400` 行、测试源码 `<= 800` 行、单目录直属非测试源文件 `<= 25` 个，超限直接失败；严禁提交密钥、本机路径、内网地址、构建产物、超 1 MiB 文件或注释过程编号。（`scripts/guard/shape.sh` + `scripts/guard/ratchet.sh` + 根目录 `scripts/guard/hygiene.sh`）

## 3. 怎么干活

1. **开工。** 不在主检出上读写；从目标分支开独立 worktree，在仓库根执行一次 `git config core.hooksPath .githooks` 开启提交前钩子（自动串联根目录与 `android/.githooks/pre-commit`）。
2. **读。** 按第 5 节路由表先读架构原则、UI 执行规格与对应 Web 行为文档，不从零臆造交互或字段。
3. **定方案。** 核对功能在三种服务端形态（`single`、`cloud`、`desktop` 探测拦截）及多服务端账号隔离 `(serverId, userSub)` 下的行为；涉及原生体验差异的，核对 `ANDROID-NATIVE-R1` / `ANDROID-NATIVE-R2` 账本。
4. **实现。** 守红线，过三问自检（最简、必要、忠实）。单文件接近 `320` 行或单目录接近 `20` 个文件时即按职责边界拆分，不堆砌上帝类。
5. **验证与磁盘纪律。** 按第 4 节跑齐门禁脚本与 Gradle 单测、Lint、构建；在磁盘受限机器上，Gradle 验证通过后立即删除 `android/build` 与 `android/app/build` 释放构建缓存。
6. **审查。** 合并前做需求与设计双路独立只读审查，质量（并发、取消、重连、内存泄漏、边界输入）由作者自审。
7. **合并。** 遵守仓库根目录 PR 流程，不直推主线。

## 4. 命令

在仓库根目录下：

```sh
bash android/scripts/guard/shape.sh                  # 硬性规模门禁（>400 生产行 / >800 测试行 / >25 文件即 exit 1）
bash android/scripts/guard/ratchet.sh                # 零基线棘轮门禁（silent_catch / composable_io / raw_tokens / test_sleep / process_refs）
bash scripts/guard/hygiene.sh --staged               # 提交前卫生检查（密钥、本机路径、可执行文件、>1 MiB 文件）
```

在 `android/` 目录下：

```sh
./gradlew --no-daemon testDebugUnitTest              # 运行含 ArchitectureGuardTest 在内的全部 JVM 单元测试
./gradlew --no-daemon testDebugUnitTest --tests "com.mochy.android.arch.ArchitectureGuardTest"
./gradlew --no-daemon lint                           # Android Lint 静态检查（API 35..36、Manifest、资源与安全）
./gradlew --no-daemon assembleDebug                  # 编译 Debug APK，验证全图编译与资源链接
./gradlew --no-daemon assembleRelease                # 编译 Release APK，验证 R8 压缩与混淆规则
rm -rf build app/build                               # 验证通过后清理构建产物，保护宿主机磁盘空间
```

各层测试策略、契约测试与门禁细则见 [docs/verification.md](docs/verification.md)。

## 5. 改什么，先读什么

| 要做的事 | 先读 |
|---|---|
| 任何分层、依赖边、状态归属、接口设计 | [docs/principles.md](docs/principles.md)、`app/src/test/java/com/mochy/android/arch/ArchitectureGuardTest.kt` |
| 测试写法、门禁规则、MockWebServer 与契约测试 | [docs/verification.md](docs/verification.md) |
| Android 端整体定位、PKCE 登录、推送与三形态衔接 | [../docs/android-app.md](../docs/android-app.md) |
| 三端统一设计、最新色彩口径、原生第一性原理与分化台账 | [../docs/mobile-design-system.md](../docs/mobile-design-system.md) |
| 视觉 Token、OKLCH 色彩、Z 轴四层材质、`ANDROID-NATIVE-R1/R2` 账本 | [../docs/android-ui-spec.md](../docs/android-ui-spec.md)、[../web/docs/design-system.md](../web/docs/design-system.md)、[../web/docs/motion.md](../web/docs/motion.md) |
| 导航、浮动玻璃 Dock、预测式返回、登录引导、会话侧栏 | [../docs/android-ui-spec/01-navigation-and-sidebar.md](../docs/android-ui-spec/01-navigation-and-sidebar.md) |
| 聊天顶栏浮岛、SessionPanel、2D 会话地图、长图分享 | [../docs/android-ui-spec/02-chat-header-panel-and-map.md](../docs/android-ui-spec/02-chat-header-panel-and-map.md) |
| IM 消息流、工具卡与文件 Diff 合并、思考块、输入框与键盘交互 | [../docs/android-ui-spec/03-chat-transcript-and-composer.md](../docs/android-ui-spec/03-chat-transcript-and-composer.md) |
| 云空间、执行环境与 `terminal.v1` 终端、9 节设置、Android 16 Live Updates | [../docs/android-ui-spec/04-files-environments-settings-and-live.md](../docs/android-ui-spec/04-files-environments-settings-and-live.md) |
| 既有产品行为基线（流式、滚动、会话树、运行与停止、设置） | [../web/docs/behavior/README.md](../web/docs/behavior/README.md) |
| 后端原生 HTTP / SSE / Push 协议语义 | [../AGENTS.md](../AGENTS.md)、`../internal/` 对应上下文的 `httpapi` 包 |

## 6. 项目卫生与零棘轮策略

`android/` 从第一天起实行**零历史债务**策略，不设存量宽限名单：

- **零棘轮基线**：`android/scripts/guard/ratchet/*.txt` 全部为空文件，即所有反模式命中数上限为 `0`。任何新增命中直接阻断提交，不允许往 `ratchet/*.txt` 写入文件名豁免。
- **硬性文件与目录形状上限**：`android/scripts/guard/shape.conf` 规定生产文件预警 `320` 行、硬上限 `400` 行；测试文件硬上限 `800` 行；单目录直属非测试 `.kt` 文件预警 `20` 个、硬上限 `25` 个。`android/scripts/guard/shape.sh` 遇到任何 `review ` 越界直接 `exit 1`。
- **按职责拆分，不为凑行数毁可读性**：触及预警线时按领域子概念、独立组件或协议编解码职责做自然拆分，严禁靠删掉不变量注释、把多句压成一行或拆出无意义透传包装类来凑数。

## 7. 写作

- 文档用中文，说人话，先给结论再写机制与代码落点。
- 提交信息用英文，格式严格遵守仓库 `commitmsg.sh` 门禁：`type(scope): summary`（`type` 只取 `feat`、`fix`、`perf`、`refactor`、`test`、`docs`、`chore`，如 `feat(android): ...`）。
- 注释只写不变量、并发契约和 Android 平台约束（例如为什么软键盘动画与焦点保持必须分离处理），严禁写工单号、PR 号、轮次或阶段编号（`process_refs` 规则硬禁止）。
