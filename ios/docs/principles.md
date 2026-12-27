# iOS 工程设计原则

这篇写 Mochy 原生 iOS 客户端（`ios/`）长期要守的架构与工程宪法：为什么选这套架构、层与层之间怎么隔离、并发与错误怎么处理、测试和视觉边界怎么守。总入口在 [ios/AGENTS.md](../AGENTS.md)，门禁明细在 [verification.md](verification.md)，UI 像素对齐与原生特化台账在 [ios-ui-spec.md](../../docs/ios-ui-spec.md)。

每条原则按同一格式写：

- **规则**：一句话结论。
- **为什么**：从语言、运行时和工程维护的底层事实推出。
- **怎么检查**：对应的机械门禁或评审项。

---

## 1. 第一性原理选型：5 层 Domain-Store + Pure Reducers

**规则**：使用 Swift 6 原生结构化并发、`@MainActor @Observable` 领域 Store 与无副作用纯函数 Reducer/Engine，不引入 VIPER、TCA、RxSwift 或 Combine 状态管道。

**为什么**：

从 Swift 6.2 + iOS 26 的底层事实出发：

1. **SwiftUI + `@Observable` 已经原生具备字段级依赖追踪。** 以前引入 Combine 或全局单一 State Tree 的主要理由是手动管理 `ObservableObject` 的粗粒度刷新和异步事件串联；在 iOS 26 上，`@Observable` 宏直接追踪视图实际读取的属性，精细度天然优于单树全量 diff。
2. **结构化并发（`async/await`、`AsyncThrowingStream`、`Task` 取消树）取代了响应式操作符图。** 网络流式读取（SSE）、取消与超时、并发预取都能用直白的控制流表达，堆栈清晰、取消传播确定，没有 Combine 的 `AnyCancellable` 生命周期泄漏或隐式线程切换。
3. **复杂逻辑的真正可测性来自“纯数据归约”，不是框架样板。** AG-UI 流式状态机（`AGUIStreamReducer`）、会话树布局算法（`ConversationMapLayoutEngine`）、工具原文解转义（`ToolSourceDecoding`）和输入图片规格化（`ChatImageNormalizer`）都不依赖 UIKit/SwiftUI 或网络，写成纯值类型与纯函数后，macOS `swift test` 在毫秒内就能穷举所有状态迁移。
4. **VIPER 与 TCA 的代价对本客户端是净负值。** VIPER 为每个页面制造 5 个样板文件和大量单实现协议；TCA 引入重型第三方宏依赖，并在流式 token 高频刷屏（每秒数十次增量）时放大单树 Action 派发与视图重算开销。

结论：用最薄的原生组合（领域 Store 管状态所有权与异步生命周期 + 纯函数 Reducer 管协议与算法 + SwiftUI 视图只做声明式投影），把复杂度严格关在边界清晰的小模块里。

**怎么检查**：靠评审与 `Package.swift` / `project.yml` 依赖审计（零第三方架构框架）。

---

## 2. 精确 5 层单向依赖与层号表

**规则**：所有源码必须落入明确的架构层级，依赖方向严格自高向低，Feature 之间零互相依赖，Extension 共享目录零 UIKit 引用。

### 2.1 层号表

| 层号 | 名称 | 归属目标 / 目录 | 职责边界 | 允许依赖 |
| --- | --- | --- | --- | --- |
| **L0** | **Domain** | `MochyCore/Domain/`（`Auth`、`Capabilities`、`Chat` 含纯函数 `ToolSourceDecoding`、`CloudSpace`、`Contracts`、`Environments`、`Preferences`、`SessionTree`、`SettingsAdmin`、`Share`、`Streaming`） | 领域实体、值类型、无 IO 纯函数状态机与算法；**零** `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`UserDefaults`、`JSONDecoder`、`JSONEncoder` | 仅 Swift 标准库与 `Foundation` |
| **L1** | **Transport / Persistence** | `MochyCore/Transport/`（`Core` 含具体类型 `APISession`、`AuthAPIClient`、`HTTPHelper`、`SSEClient`、`MediaDataClient`、`CapabilitiesClient`、`PreferencesAPIClient`、`PushRegistrationClient`；`Chat` 含 `ChatAPIClient`、`ActivityFeedClient`、`ResponderAPIClient`、`AttachmentUploader`、`ConversationTreeClient`、`HistoryMapper`；`CloudSpace`；`Environments`；`SettingsAdmin`）+ `MochyCore/Persistence/`（`CredentialStore`、`LastConversationCache`、`AskUserDraftStore`、`ThemeDefaultsStore`、`SharedInboundQueueStore`） | HTTP/SSE/WebSocket 传输、JSON 编解码与协议映射、Keychain 与本地/App Group 缓存与入站队列实现 | L0 |
| **L2** | **Stores** | `MochyCore/Stores/`（`@MainActor @Observable` 领域 Store，含 `InboundShareStore` 与 `TerminalSessionController`） | 领域状态唯一主人、乐观更新与回滚、并发任务去重、错误态汇总；**零** `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`HTTPHelper`，所有 `client` 成员严格 `private` | L0、L1（禁止引用同级 Store） |
| **L2.1** | **DesignSystem** | `App/DesignSystem/{Core,Artwork,Components}` | OKLCH 色彩令牌、字体阶梯、玻璃材质、切边阴影、Hugeicons 矢量路径、通用原子控件；`Core` 与 `Artwork` 零 `UIKit`/`UIApplication`，整层零 L1 `Persistence`/`Transport`、零 L2/L2.5/L3、零 `AppContainer` | L0（仅必要值类型） |
| **L2.5** | **Shared** | `App/Shared/{Navigation,Device,Feedback,Media,Markdown,Workspace,Pairing,ServerConnect}` | 跨 Feature 复用的导航路由意图、设备服务、触感/音效反馈、媒体与 Markdown 渲染、工作区面板、配对与服务器连接视图；零 `AppContainer` 与零 L1 `Transport`/`Persistence` | L0、L2、L2.1 |
| **L3** | **Features** | `App/Features/{Sidebar,Chat,CloudSpace,Environments,Settings,Onboarding}` | 单一业务域的界面投影与页面级交互编排；消费精细的 SwiftUI `@Environment` Store/Service；零 `AppContainer` 与零 L1 `Transport`/`Persistence` | L0、L2、L2.1、L2.5（**禁止引用其他 L3 Feature**） |
| **L3-ext** | **Intents & ShareExtension** | `App/Intents/`（iPhone 操作按钮与系统快捷指令）+ `ShareExtension/`（`MochyShareExtension`） | 系统入站入口：解析共享内容/快捷指令参数并经 L2 `InboundShareStore` 写入 App Group 队列；零 `AppContainer`、零 L1 `Transport`/`Persistence`、零 L3 `Features`（`ShareExtension` 另零 L2.5 `Shared`） | `App/Intents`：L0、L2、`AppIntents`；`ShareExtension`：L0、L2、`DesignSystem/{Core,Artwork}` |
| **L4** | **Composition Root** | `App/{MochyApp,AppDelegate,AppContainer,AppContainer+Stores,AppContainer+Inbound,MainTabView}.swift` + `App/LiveActivity/` + `LiveActivity/` | 创建并装配 Store/Client/Service、连线跨 Store 回调、托管 App/Push/LiveActivity 与 App Group 入站消费生命周期及顶层导航；`AppContainer`/`AppDelegate` 零 L3 Feature 类型；`MochyApp`/`MainTabView` 组装 L3 根视图并通过 `.environment(...)` 注入 L2 Store 与 L2.5 Service | L0–L2.5、L3（仅 `MochyApp`/`MainTabView` 组装 L3 根视图） |

### 2.2 为什么采用具体 `APISession`（L1）与 SwiftUI `@Environment` 注入

1. **为什么传输层直接使用具体类型 `APISession`，不抽单生产实现协议：**
   客户端只有一套生产网络栈（承载当前服务器源站、Bearer 令牌头、请求构造与 `URLSession` 调度）。如果为了给单测传假对象而额外定义仅有一个生产实现的请求执行协议，既拉长调用跳转，又把仅服务测试的抽象污染进生产 API。把 `APISession` 作为 L1 具体类型放在 `MochyCore/Transport/Core` 后，所有 L1 `*Client` 直接依赖具体 `APISession`，而单元测试通过自定义 `URLProtocol` 在 `URLSessionConfiguration` 层注入确定性响应夹具——既消除了单实现仪式协议，又让序列化、鉴权头、状态码与错误处理路径在测试里 100% 走真实代码。
2. **为什么用精细 SwiftUI `@Environment` 注入替代 `AppContainer` Service Locator：**
   如果允许 `DesignSystem`、`Shared` 或 `Features` 视图直接读取 `AppContainer`，组合根就会退化成全局 Service Locator：任意子视图都能顺手抓出任何不相关的 Store 或 L1 Client，依赖边界无法机械验证，预览和局部重构也会牵一发动全身。改为由 `MochyApp` / `MainTabView` 在 L4 顶层通过 `.environment(...)` 按需注入 L2 Store 与 L2.5 Service 后，每个 Feature 视图只在 `@Environment` 里声明自己真正依赖的状态与服务，`AppContainer` 被牢牢关在 L4 组合根内，由 `ArchitectureGuardTests` 机械拦截任何向下渗透。

### 2.3 Feature 间零互相依赖

`allowedFeatureEdges = []`。例如聊天页需要打开文件预览或跳转到某台环境机器，不直接 `import` 或实例化另一个 Feature 的视图控制器，而是向 `Shared/Navigation` 派发路由意图，由顶层路由壳承载跳转。这样任意 Feature 都可以独立重构、拆分和预览，不会演变成网状互指。

### 2.4 Extension 与 App Intents 安全边界

`MochyLiveActivity` 与 `MochyShareExtension` 是独立 App Extension，不能链接受限的 `UIApplication.shared` 等主应用 API，也不应背负主应用全量 UI 依赖。`DesignSystem/Core` 与 `DesignSystem/Artwork` 必须保持零 `import UIKit`、零 `UIApplication` 引用，确保整个目录可以无条件共享进两个扩展编译，让灵动岛、分享面板与主应用永远共享同一套 OKLCH 令牌、字体与品牌符号，不出现拷贝漂移。

同时，`App/Intents/`（Action Button / Shortcuts）与 `ShareExtension/` 严禁直接访问 `AppContainer`、L1 `Transport`/`Persistence` 或 L3 `Features`（`ShareExtension/` 也不得引用 L2.5 `Shared`）：它们只通过 L2 `InboundShareStore.makeDefault()` 读取最近会话快照并入队 `SharedInboundItem`，再由主应用在 L4 `AppContainer+Inbound`（仅当 `sessionStore.state` 为 `.ready` 时）消费队列、上传附件、路由会话并触发发送。

**怎么检查**：`ArchitectureGuardTests`（扫描源码强制验证层向依赖、L0 零 `JSONDecoder`/`JSONEncoder`、L2 零 `URLSession`/`HTTPHelper`、L2.5/L3/`App/Intents`/`ShareExtension` 零 `AppContainer` 与零 L1 引用、`allowedFeatureEdges = []`、L4 `AppContainer`/`AppDelegate` 零 L3 Feature 类型以及 Extension/Intents 隔离边界）。

---

## 3. Swift 6 严格并发纪律（零逃生舱）

**规则**：全仓（含生产代码与测试代码）开启 `SWIFT_STRICT_CONCURRENCY = complete` 与 Swift 6 语言模式，彻底禁止 `@unchecked Sendable` 和 `nonisolated(unsafe)`。

**为什么**：

`@unchecked Sendable` 和 `nonisolated(unsafe)` 等于手动关闭编译器的数据竞争证明。它们往往在“现在只有一个线程访问”的口头假设下引入，等下一次并发重构或异步重试加进来时，就会在真机上变成难以复现的崩溃或状态损坏。

在 Swift 6.2 + iOS 26 下，没有任何场景需要逃生舱：

- **同步临界区共享状态**（例如 SSE 看门狗状态、内存凭证存储、测试里的 `URLProtocol` 请求分发器与状态盒）：使用标准库 `Synchronization.Mutex<State>`。`Mutex` 原生满足 `Sendable`，强制用闭包 `withLock { state in ... }` 访问受保护值，杜绝 `NSLock` 忘记 `unlock`、跨 `await` 持锁和裸属性绕过锁的问题。
- **异步串行资源**：使用 `actor`。
- **UI 状态与领域 Store**：标注 `@MainActor`。
- **跨隔离域传递的数据**：使用不可变 `struct` / `enum` 值类型（自动 `Sendable`）。

**怎么检查**：`ios/scripts/guard/ratchet.sh unsafe_concurrency`（清零后永久禁止）+ `swift test -Xswiftc -warnings-as-errors`。

---

## 4. 错误处理与取消语义：为什么 `try? await Task.sleep` 是真 Bug

**规则**：生产代码零 `try?`，零无理由裸 `_ = ...`；所有延时等待必须写成 `do { try await Task.sleep(...) } catch { return }`（或向上抛出 `try await`），显式响应取消。

**为什么**：

1. **为什么 `try? await Task.sleep(...)` 是真实的并发取消 Bug：**
   当所在 `Task` 被取消（用户切走会话、关闭页面、新轮询替换旧轮询）时，`Task.sleep` 不会等满设定时长，而是**立刻抛出 `CancellationError`**。如果写成：
   ```swift
   // 错误：取消时立即醒来并继续执行后面的副作用
   try? await Task.sleep(for: .seconds(5))
   await refreshFromServer()
   ```
   结果是任务越被取消，越会在取消瞬间立刻触发一次多余的网络请求或状态覆盖；若放在 `while true` 循环里，甚至会退化成无间隔空转死循环。正确写法必须显式拦截取消并退出：
   ```swift
   do {
       try await Task.sleep(for: .seconds(5))
   } catch {
       return
   }
   ```
2. **为什么禁止生产代码里的其他 `try?` 和裸 `_ =`：**
   - `try? JSONDecoder().decode(...)` 会把服务端字段协议变更伪装成“数据为空”，掩盖真实解析退化。
   - 裸 `_ = try await store.update...` 或 `_ = await ...` 丢弃了返回值与失败语义；若确实有意忽略某个最佳努力调用（如通知刷新或并行元组收尾），必须在同一行末尾写明 `// 理由`，让下一位读者和审查者能核对意图。

**怎么检查**：`ios/scripts/guard/ratchet.sh silent_try bare_discard`。

---

## 5. 状态所有权：为什么 Store 绝不能暴露底层 Client

**规则**：所有 `*Store` 持有的网络/持久化 `client` 必须声明为 `private`；视图只能调用 Store 的语义动作方法；跨 Store 协同只在 `L4 AppContainer` 中连线。

**为什么**：

一旦 `settingsAdminStore.client` 或 `environmentsStore.client` 对外可见，视图层就会为了省事在按钮闭包里直接写 `store.client.deleteBinding(...)` 或 `store.client.confirmPair(...)`。这会立即破坏三个不变量：

1. **状态与服务端失同步**：绕过 Store 发出的写请求不会同步刷新 Store 内存列表、错误态与加载态，界面看起来“点了没反应”或退回重进才变。
2. **乐观更新与去重失效**：同一个资源的并发写入、失败回滚和防抖逻辑无法在 Store 内统一收口。
3. **跨 Store 耦合渗入视图**：页面开始同时拼接多个 Store 的底层 Client，边界迅速腐烂。

把 `client` 锁死为 `private` 后，每个业务动作只有一个唯一入口；需要多个 Store 联动时（例如切换服务器后清空缓存并重建会话列表、登录态变化后同步推送令牌），统一在 `L4 AppContainer` 里通过闭包或显式编排连线。

**怎么检查**：`ArchitectureGuardTests`（校验所有 `*Store` 的 `client` 属性均为 `private`）+ `ratchet.sh view_networking`。

---

## 6. 协议接缝与共享契约测试纪律

**规则**：不为单实现类型定义仪式接口；每一个 `protocol` 必须至少有 2 个真实实现，并为该接缝配备共享契约测试。

**为什么**：

“每个 Service/Client 先写一个 `FooProtocol` 再写一个 `DefaultFoo`”是典型的无效间接层：它把每次跳转拉长一倍，却没有任何第二种生产实现或有价值的语义抽象。对于 HTTP 传输，直接使用 L1 具体类型 `APISession`，并通过 `URLProtocol` 在传输层注入确定性响应夹具，就能测试真实 `APISession` / `ChatAPIClient` / `Store` 的完整序列化、重试与错误处理路径，完全不需要手写一堆假 Client 协议。

真正值得声明 `protocol` 的是架构接缝（如 `CredentialStore`，一侧是系统 Keychain 的 `KeychainCredentialStore`，另一侧是隔离测试与无持久化环境的 `InMemoryCredentialStore`）。在 macOS `swift test`（无签名 SwiftPM 测试宿主，缺少 Keychain entitlement）下，`CredentialStoreContractTests` 对 `InMemoryCredentialStore` 跑满整套读写、覆盖、删除、多服务器隔离与并发访问契约断言，并对 `KeychainCredentialStore` 校验协议遵循、service 命名空间隔离与错误描述；真实 `SecItem` Keychain 读写则需在带签名与 Keychain entitlement 的 iOS/macOS 宿主包中验证。

**怎么检查**：`ArchitectureGuardTests`（核对协议实现数 `>= 2`）+ `CredentialStoreContractTests`。

---

## 7. 视觉与交互治理：`WEB-PIXEL-PARITY` 与 `IOS-NATIVE-R1/R2`

**规则**：默认严格执行 `WEB-PIXEL-PARITY`（与线上 Web 像素、语义、中文文案与状态机对齐）；所有视觉值只来自 `DesignSystem/` Token 与图标库；任何 iOS 原生偏离必须先登记在 [docs/ios-ui-spec.md](../../docs/ios-ui-spec.md) 的 `IOS-NATIVE-R1/R2` 决策台账。

**为什么**：

Mochy 是跨端同一产品，不是另一套换皮应用。如果在页面里随手写 `Color(red: ...)`、`.font(.system(size: ...))`、`Image(systemName: ...)` 或 SwiftUI `Form` / `.insetGrouped`，明暗主题、OKLCH 窗光对比度、字号阶梯和图标语义会在几周内分崩离析。

只批准两类受控特化：

- **`IOS-NATIVE-R1`**：iOS 26 HIG Liquid Glass 悬浮铬层（底部导航坞、聊天顶栏岛与提示胶囊、回底水滴钮、悬浮弹出层与半屏抽屉玻璃壳），但标签数量、能力门控、尺寸与交互语义 100% 忠实于 Web。
- **`IOS-NATIVE-R2`**：Web 无法实现的硬件与 OS 原生能力（边缘侧滑返回、触感与微音效、灵动岛 Live Activity、APNs 推送、OAuth2 PKCE + Keychain + 多服务器、原生媒体/PDF/分享、键盘交互式收起与发送保活、省略无效果的桌面端开关、系统入站 Share Extension 与 iPhone 操作按钮 / App Intents 快捷指令）。

**怎么检查**：`ios/scripts/guard/ratchet.sh raw_tokens` + 评审对照 `docs/ios-ui-spec.md`。

---

## 8. 零债务机械守卫原则

**规则**：凡能机械检查的红线全部沉淀为自动化门禁；棘轮清单只许单调递减，清零后自动升级为永久硬禁令；测试必须确定性无 `sleep`。

**为什么**：

仅写在文档里的规范在高压迭代中终会失效。把规则拆成四道自动防线：

1. **结构与架构守卫（`ArchitectureGuardTests`）**：随 `swift test` 毫秒级运行，直接拦截越层依赖、Feature 互引、暴露 `client`、单实现协议与 Extension 越界。
2. **模式棘轮（`ios/scripts/guard/ratchet.sh`）**：把存量违规按文件精确计数，新代码零容忍；随着清理推进逐步归零并删除基线条目，最终变为零债务硬禁令。
3. **形状提示（`ios/scripts/guard/shape.sh`）**：超过 400/500 行或单目录超 20/25 个文件时强制提醒结构审查，防止巨型 View 文件和垃圾桶目录蔓延。
4. **提交卫生（`scripts/guard/hygiene.sh` + pre-commit）**：在提交前拦截密钥、本机路径、二进制产物和大文件。

**怎么检查**：`make -C ios verify` 与 `.githooks/pre-commit`。
