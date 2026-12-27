# Mochy iOS 客户端：给接手开发的人和 agent

先读[仓库开发指南](../AGENTS.md)，再读这一页，再按第 5 节的路由表读对应文档。规则以本仓库的文档和代码为准；个人记忆、会话历史、外部笔记都不是依据。

## 1. 这是什么

本目录（`ios/`）是 Mochy 的纯原生 Swift 6 / iOS 26+ 客户端：零 WebView 套壳，零第三方架构框架（不引入 TCA、VIPER、RxSwift 或 Combine 响应管道）。

工程由 `project.yml`（XcodeGen）驱动生成，不把 `Mochy.xcodeproj` 提交进仓库，包含五个部分：

- `Packages/MochyCore`：SwiftPM 核心包（支持 iOS 26+ 与 macOS 26+，可在宿主机直接运行 `swift test`），承载领域模型、网络传输、持久化（含 App Group 入站共享队列）、状态 Store 与纯函数归约器。
- `App`：主应用目标（`Mochy`），承载设计系统、共享基础设施、业务 Feature 视图、系统快捷指令与操作按钮入口（`App/Intents`）以及组合根。
- `LiveActivity`：WidgetKit / ActivityKit 灵动岛与锁屏实时活动扩展（`MochyLiveActivity`）。
- `ShareExtension`：系统“分享到 Mochy”入站扩展（`MochyShareExtension`），从任意应用将文本、链接、图片或文件写入 App Group 队列并唤醒主应用。
- `UITests`：端到端 UI 测试目标（`MochyUITests`）。

后端是仓库根目录的 Go 模块 `github.com/mochyai/mochy`。视觉、交互与中文文案默认遵循 `WEB-PIXEL-PARITY`（与线上 `web/` 像素级对齐）；仅在 [iOS UI 总规范](../docs/ios-ui-spec.md) 登记的 `IOS-NATIVE-R1` / `IOS-NATIVE-R2` 台账范围内做 iOS 26 原生特化。

## 2. 红线

违反下面任何一条的改动不能合并。每条后面的括号写今天靠什么挡：写了脚本或测试名的是机械检查，都在 `make -C ios verify` 或 pre-commit 钩子里；“评审”表示没有机械检查，评审时逐条对照。理由和展开见 [设计原则](docs/principles.md)，各检查的现状见 [验证与门禁](docs/verification.md)。

1. **严格 5 层单向依赖。** 依赖方向等于调用方向，层号表覆盖所有目录：`L0 Domain`（`MochyCore/Domain`，零 `URLSession`/`URLRequest`/`UserDefaults`/`JSONDecoder`/`JSONEncoder`）-> `L1 Transport/Persistence`（`MochyCore/Transport`、`MochyCore/Persistence`）-> `L2 Stores`（`MochyCore/Stores`，零 `URLSession`/`URLRequest`/`HTTPHelper` 且零同级 Store 互引）-> `L2.1 DesignSystem`（`App/DesignSystem/{Core,Artwork,Components}`）-> `L2.5 Shared`（`App/Shared`）-> `L3 Features`（`App/Features`）-> `L4 Composition Root`。低层不得反向引用高层；`DesignSystem`、`Shared`、`Features`、`App/Intents` 与 `ShareExtension` 均零 `AppContainer`、零 L1 `Transport`/`Persistence` 引用。（`ArchitectureGuardTests`）
2. **Feature 间零互相依赖。** `allowedFeatureEdges = []`，禁止任何 Feature 直接引用另一个 Feature 的类型、视图或控制器；跨功能跳转一律经 `Shared/Navigation` 路由意图完成。（`ArchitectureGuardTests`）
3. **领域纯洁与视图零直连网络/全局持久化。** `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`HTTPHelper` 仅限 `MochyCore/Transport`；`JSONDecoder`、`JSONEncoder` 禁入 `MochyCore/Domain` 与非组合根视图；`UserDefaults.standard`、`.urlSession` 与 `.authorizedRequest(` 禁入 `DesignSystem`、`Shared` 与 `Features`。（`ratchet.sh view_networking` + `ArchitectureGuardTests`）
4. **Store 不暴露底层 Client。** 所有 `*Store` 持有的 `client` 必须声明为 `private`，视图与外部只调用 Store 语义方法；跨 Store 协同只在 `L4 AppContainer` 连线。（`ArchitectureGuardTests`）
5. **组合根只组装，禁止 Service Locator 渗透。** `AppContainer`、`AppDelegate` 只做依赖组装、跨 Store 连线和系统生命周期托管，不写业务规则与协议解析，且持有零 L3 Feature 类型；`MochyApp`、`MainTabView` 仅在入口组装 L3 根视图并通过 `.environment(...)` 注入聚焦的 L2 Store 与 L2.5 Service，`DesignSystem`/`Shared`/`Features` 零 `AppContainer` 引用。（评审 + `ArchitectureGuardTests`）
6. **错误不静默。** 生产代码零 `try?`、零无理由裸 `_ =`；延时等待必须写成 `do { try await Task.sleep(...) } catch { return }` 显式处理任务取消，禁止吞掉 `CancellationError` 后继续执行后续逻辑。（`ratchet.sh silent_try` & `bare_discard`）
7. **Swift 6 严格并发零逃生舱。** 全仓（生产代码与测试）零 `@unchecked Sendable` 与 `nonisolated(unsafe)`；共享可变状态使用 `Synchronization.Mutex`、`actor`、`@MainActor` 或不可变值类型。（`ratchet.sh unsafe_concurrency`）
8. **协议只为真实接缝而存在。** 禁止单实现仪式接口；每个 `protocol` 至少有 2 个真实实现并配共享契约测试，否则直接使用具体类型（网络层直接使用具体 L1 `APISession` 并通过 `URLProtocol` 做传输层测试注入）。（`ArchitectureGuardTests`）
9. **`WEB-PIXEL-PARITY` 默认对齐，视觉值只来自 Token 与图标库。** `DesignSystem/` 外零裸色值、裸字号、SF Symbol、`Form`、`.insetGrouped`；任何 iOS 原生偏离必须先登记在 `docs/ios-ui-spec.md` 的 `IOS-NATIVE-R1/R2` 决策台账。（`ratchet.sh raw_tokens` + 评审）
10. **Extension 与 Intents 安全边界。** `DesignSystem/Core` 与 `DesignSystem/Artwork` 零 `import UIKit` 与 `UIApplication` 引用，整目录无条件共享给 `MochyLiveActivity` 与 `MochyShareExtension` 扩展编译；`App/Intents` 零引用 `App/Features`、`AppContainer` 与 L1；`ShareExtension` 零引用 `App/Features`、`App/Shared`、`AppContainer` 与 L1，统一经 `MochyCore` L0/L2（`InboundShareStore`）完成 App Group 入站交接。（`ArchitectureGuardTests`）
11. **测试确定性。** 测试代码零 `Task.sleep`、`Thread.sleep`、`usleep`，用事件、状态信号或确定性时钟驱动时序；全仓注释零过程编号。（`ratchet.sh test_sleep` & `process_refs`）
12. **形状与提交卫生。** 生产 `.swift <= 400` 行（审查线 `500`），测试 `<= 800` 行，单目录非测试文件 `<= 25` 个；提交必须过 `scripts/guard/hygiene.sh`，禁止密钥、本机路径、二进制产物与超过 1 MiB 的文件。（`ios/scripts/guard/shape.sh` + pre-commit）

## 3. 怎么干活

1. **开工。** 不在主检出上读写。从最新的目标分支开 worktree，在仓库根执行一次 `git config core.hooksPath .githooks` 打开提交前检查（根钩子会依次跑 Go、Web 与 `ios/.githooks/pre-commit`）。确认本机已装 **Xcode 27.1+**（**iOS 27.1 SDK**，`deploymentTarget: 26.0`，Swift 6.2；用于编译 `UIHingeInteraction` 与视图保留区域 `UIView.reservedRegions(kind:)` 的 `divisionRegions` / `occlusionRegions` API）与 `xcodegen`。
2. **读。** 按第 5 节的路由表先读设计原则、UI 规范与对应 Web 行为文档，再读现有 Swift 实现。
3. **定方案。** 非平凡改动先写方案：改动落在哪几层、是否触及 `IOS-NATIVE-R1/R2` 台账、改变了哪些已有行为、如何验证。涉及可见交互变化或新原生特化的，先确认再动手。
4. **实现。** 守红线，过三问自检（最简、必要、忠实，见根目录 `docs/principles.md` 3.1–3.3）。新状态优先放进 `MochyCore` 的 Store 或纯函数 Reducer，让核心逻辑在 macOS `swift test` 下毫秒级可测。
5. **验证。** 推送和交付前，按 [验证与门禁](docs/verification.md) 对最终候选跑齐 `make -C ios verify`（必要时补跑 `verify-build-device` 与 `test-ui`）。遇到规模提示，交付前必须按第 6 节检查项目卫生。
6. **审查。** 合并前做隔离审查：需求、设计各一个独立只读审查者，质量（正确性、并发、内存/生命周期、异常恢复）由作者自审。
7. **合并。** 遵循仓库根目录的 PR 流程，不直推主线。同步更新受影响的文档、台账和棘轮清单。

## 4. 命令

在仓库根目录执行（或在 `ios/` 目录下省去 `-C ios`）：

```sh
make -C ios verify                                   # 依次跑 verify-guard、verify-core、verify-build-sim
make -C ios verify-guard                             # 文件/目录形状检查 + 全量 7 条 iOS 棘轮规则
make -C ios verify-core                              # Packages/MochyCore 全量单测（含架构与契约守卫，-warnings-as-errors）
make -C ios verify-build-sim                         # 模拟器全目标 build-for-testing（临时 DerivedData，退出自动清理）
make -C ios verify-build-device                      # 真机 Release 编译（generic/platform=iOS，无签名，退出自动清理）
make -C ios test-ui                                  # 模拟器 UI 端到端测试（默认自动解析可用 iPhone/iPad 模拟器 UDID；支持 SIM_DEST=... 覆盖与 DERIVED_DATA_PATH 复用，退出自动清理）
make -C ios clean                                    # 清理生成的 Mochy.xcodeproj 与 SwiftPM .build
bash ios/scripts/guard/shape.sh                      # 单独跑形状检查（加 --all 展开早期提示）
bash ios/scripts/guard/ratchet.sh                    # 单独跑全量棘轮（加 --quick 只跑 pre-commit 子集，或指定规则名）
bash scripts/guard/hygiene.sh --staged               # 提交前卫生检查（查密钥、本机路径、体积与二进制）
```

每道门禁验证什么、临时 `-derivedDataPath` 如何管理，见 [验证与门禁](docs/verification.md)。

## 5. 改什么，先读什么

| 要做的事 | 先读 |
|---|---|
| 架构分层、并发、错误处理、协议与 Store 边界 | [ios/docs/principles.md](docs/principles.md) |
| 门禁、单测、架构守卫、契约测试与构建验证 | [ios/docs/verification.md](docs/verification.md) |
| 三端统一设计、最新色彩口径、原生第一性原理与分化台账 | [docs/mobile-design-system.md](../docs/mobile-design-system.md) |
| 页面层级、四标签导航、`WEB-PIXEL-PARITY` 与 `IOS-NATIVE-R1/R2` 台账 | [docs/ios-ui-spec.md](../docs/ios-ui-spec.md) |
| OKLCH 色彩、字体阶梯、玻璃材质、切边与阴影规范 | [web/docs/design-system.md](../web/docs/design-system.md) |
| 动效编排意图、弹簧参数、打断与 reduced-motion | [web/docs/motion.md](../web/docs/motion.md) |
| 各功能行为基线（流式、滚动、输入框、导航、会话树、工具卡、运行与停止、设置） | [web/docs/behavior/README.md](../web/docs/behavior/README.md) |
| 后端接口契约、AG-UI 事件流与全仓验证流程 | [AGENTS.md](../AGENTS.md)、[docs/verification.md](../docs/verification.md) |

## 6. 项目卫生与零债务棘轮

**规模超限必须审查结构。** `ios/scripts/guard/shape.sh` 对生产文件设 400 行软提示 / 500 行审查线，测试文件设 800 行审查线，单目录非测试文件设 20 提示 / 25 审查线。超限本身不强制阻断，但凡触及的存量与新增文件必须一视同仁地审查职责边界、重复逻辑与拆分可能；明显改善可读性或结构的就当次整理，不要为压行数牺牲清晰度或删掉有价值的注释。

**零债务棘轮（`ios/scripts/guard/ratchet/*.txt`）。** 7 条规则定义在 `ios/scripts/guard/ratchet.conf`：

- `process_refs`：注释中的内部过程编号、波次、阶段、工单或 PR 号。
- `silent_try`：生产代码里的 `try?`。
- `bare_discard`：生产代码里未带行内 `//` 理由的裸 `_ = ...`。
- `test_sleep`：测试代码里的 `Task.sleep` / `Thread.sleep` / `usleep`。
- `raw_tokens`：`DesignSystem/` 之外的裸色值、系统字号、SF Symbol、`Form` 与 `.insetGrouped`。
- `view_networking`：组合根之外 `App/` 目录中的网络客户端、JSON 编解码器、`UserDefaults.standard`、`.urlSession` 与 `.authorizedRequest(`。
- `unsafe_concurrency`：全仓的 `@unchecked Sendable` 与 `nonisolated(unsafe)`。

棘轮清单只许变短，新增命中直接失败；文件清零后必须立刻从对应 `.txt` 清单删掉，整表归零即转为永久硬禁令。

**碰到耦合太紧的代码**（改一处牵动多层、View 直接掏 Store 内部或绕路发请求），不要绕开，查清耦合点并顺手清理，保持边界干净。

## 7. 写作规范

- 文档用中文，说人话，先写意思再写出处。
- 提交信息用英文，格式 `type(scope): summary`（常见如 `feat(ios): ...`、`fix(ios): ...`、`refactor(ios): ...`、`test(ios): ...`、`docs(ios): ...`），写行为变化，不写过程编号。
- 注释写不变量、并发前提和平台约束（例如为什么必须保留边缘侧滑手势或为什么这里不能加 backdrop 模糊），不写内部波次、轮次或工单编号（`ratchet.sh process_refs` 强制拦截）。
- 测试名和注释只描述被测规则，不写渠道名、模型供应商特判或某次事故编号。
