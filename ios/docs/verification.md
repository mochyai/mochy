# iOS 验证与门禁

这篇写给改 `ios/` 的人和 agent：怎样证明一次 iOS 改动是对的，每道门禁查什么、怎么跑，以及构建缓存与临时工程的清理规矩。全仓发布条件与跨端检查矩阵见 [仓库验证指南](../../docs/verification.md)。

---

## 1. 原则

- **门禁关着失败（fail-closed）。** 命令报错、测试编译出现任何警告（`-warnings-as-errors`）、棘轮规则异常或过滤结果为空都必须非零退出，不能静默放过。
- **棘轮只降不升。** 纳入 `ios/scripts/guard/ratchet.conf` 的 7 条规则中，未登记文件出现 1 条即失败，已登记文件计数上升即失败，清零后未从基线删除同样失败。
- **测试确定性。** 单元测试禁止 `Task.sleep` / `Thread.sleep` / `usleep`，必须用状态信号、延续（continuation）或确定性时钟推进时序，避免在慢机器上偶发失败、在快机器上空等。
- **测过 `MochyCore` 不等于整包能编过。** `swift test` 跑在 macOS 宿主机上，不会编译 `App`（含 `App/Intents` 元数据提取）、`MochyLiveActivity`、`MochyShareExtension` 和 `MochyUITests`；改动 UI、App Intents、资源、Extension 共享文件或 `project.yml` 后必须过 `verify-build-sim`，涉及真机 SDK、链接或发布优化时必须过 `verify-build-device`。
- **临时构建产物不留垃圾。** 所有 `xcodebuild` 验证命令使用临时 `-derivedDataPath`，退出时用 shell `trap` 自动清除，不把几百 MB 的构建缓存留在默认 `DerivedData` 或工作树中。

---

## 2. 门禁分层总览

| 层级 | 命令 | 覆盖范围 | 前置条件 |
| --- | --- | --- | --- |
| **L1 形状与棘轮** | `make -C ios verify-guard` | `shape.sh`（行数与目录文件数）+ `ratchet.sh`（7 条代码卫生与边界棘轮） | 仅需 bash / git（秒级，pre-commit 自动跑） |
| **L1b 提交卫生** | `bash scripts/guard/hygiene.sh --staged` | 密钥（gitleaks）、本机路径、内网地址、编译产物、超 1 MiB 文件 | `gitleaks`（pre-commit 与 CI 自动跑） |
| **L2 核心包单测与守卫** | `make -C ios verify-core` | `Packages/MochyCore` 全量测试，含 `ArchitectureGuardTests`、`CredentialStoreContractTests`、`FontLigatureTests`、Reducer 与 Store 集成测试；强制 `-Xswiftc -warnings-as-errors` | Swift 6.2 工具链（macOS 直接跑，秒级） |
| **L3 模拟器全目标构建** | `make -C ios verify-build-sim` | `Mochy` App（含 `AppIntents` 元数据）+ `MochyLiveActivity` + `MochyShareExtension` + `MochyUITests`（`generic/platform=iOS Simulator`，`build-for-testing`） | macOS + **Xcode 27.1+**（iOS 27.1 SDK，`deploymentTarget: 26.0`，用于 `UIHingeInteraction` 与视图保留区域 `divisionRegions` / `occlusionRegions` API）+ `xcodegen` |
| **L4 真机 Release 构建** | `make -C ios verify-build-device` | `Mochy` App + `MochyLiveActivity` + `MochyShareExtension`（`generic/platform=iOS`，`Release` 配置，无签名） | macOS + **Xcode 27.1+**（iOS 27.1 SDK，`deploymentTarget: 26.0`，用于 `UIHingeInteraction` 与视图保留区域 `divisionRegions` / `occlusionRegions` API）+ `xcodegen` |
| **L5 模拟器 UI 测试** | `make -C ios test-ui` | `MochyUITests` 端到端界面烟测（同一次生命周期内自包含 `build-for-testing` + `test-without-building`） | macOS + **Xcode 27.1+**（iOS 27.1 SDK）+ `xcodegen` + 至少一台可用 iPhone/iPad 模拟器（裸跑 `make -C ios test-ui` 自动经 `xcrun simctl` 选择可用模拟器 UDID；也可传 `SIM_DEST='platform=iOS Simulator,name=...'` 或 `id=...` 显式覆盖，可选传 `DERIVED_DATA_PATH` 复用） |

聚合入口 `make -C ios verify` 依次执行 `verify-guard` -> `verify-core` -> `verify-build-sim`。

---

## 3. 核心守卫各自证明什么

### 3.1 `ArchitectureGuardTests`

随 `make -C ios verify-core` 运行，对 `ios/` 源码做静态结构断言，证明：

1. **L0 领域纯洁**：`MochyCore/Domain` 零 `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`UserDefaults`、`JSONDecoder`、`JSONEncoder`，且零 L1 `Transport`/`Persistence` 与 L2 `Stores` 引用。
2. **L1 零向上引用**：`MochyCore/Transport` 与 `MochyCore/Persistence` 零引用 `MochyCore/Stores`。
3. **L2 Store 隔离与传输边界**：`MochyCore/Stores` 零同级 Store 互相引用，且零 `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`HTTPHelper`。
4. **L2 Store 封装完整**：`MochyCore/Stores` 暴露零 `public` `client` 属性，所有底层 Client 均为 `private`，不存在视图绕过 Store 直接调 Client 的洞口。
5. **L2.1 DesignSystem 边界与 Extension 安全**：`App/DesignSystem/Core` 与 `App/DesignSystem/Artwork` 零 `import UIKit` 与 `UIApplication` 引用（可安全编入 `MochyLiveActivity` 与 `MochyShareExtension`）；整个 `App/DesignSystem` 零引用 L1 `Transport`/`Persistence`、L2 `Stores`、L2.5 `Shared`、L3 `Features` 与 `AppContainer`。
6. **L2.5 Shared、L3 Features、App/Intents 与 ShareExtension 边界隔离**：`App/Shared` 零引用 `App/Features`；`App/Shared`、`App/Features`、`App/Intents` 与 `ShareExtension` 均零引用 `AppContainer` 及 L1 `Transport`/`Persistence` 类型；`App/Intents` 零引用 `App/Features`；`ShareExtension` 零引用 `App/Features` 与 `App/Shared`（只经 `MochyCore` L0/L2 与 `DesignSystem/{Core,Artwork}` 工作）。
7. **L3 Feature 间零互相依赖**：`allowedFeatureEdges = []`，任意 Feature 目录不引用其他 Feature 的类型。
8. **L4 组合根纯净**：`AppContainer` 与 `AppDelegate` 零引用 L3 `Features` 类型（仅 `MochyApp` / `MainTabView` 在顶层入口组装 L3 根视图并通过 `.environment(...)` 注入 L2 Store 与 L2.5 Service）。
9. **单实现协议禁令**：全仓每个 `protocol` 至少存在 2 个遵循类型（conformers），消除单实现仪式接口。

### 3.2 `CredentialStoreContractTests`

针对 `CredentialStore` 协议接缝的契约测试套件。在 macOS `swift test`（无签名 SwiftPM 测试宿主，缺少 Keychain entitlement）下，对 `InMemoryCredentialStore` 运行完整行为契约（写入、读取、覆盖更新、删除、缺失键返回、多服务器隔离与并发读写），同时验证 `KeychainCredentialStore` 的协议遵循、service 命名空间隔离与错误描述；真实 `SecItem` Keychain CRUD 需要带代码签名与 Keychain entitlement 的 iOS/macOS 宿主包运行。

### 3.3 `FontLigatureTests`

验证打包进 `App/Resources/Fonts/` 并注册在 `UIAppFonts` 里的 `PlusJakartaSans-Variable.ttf` 与 `PlusJakartaSans-Italic-Variable.ttf` 可被 CoreText / 字体解析逻辑正确加载，字重轴与连字特性按设计规范生效，防止字体路径失效或静默退回系统字体。

### 3.4 `ios/scripts/guard/shape.sh`

包装仓库根 `scripts/guard/shape.sh --ios`，配置文件为 `ios/scripts/guard/shape.conf`，只扫描受 git 跟踪的 `App/`、`LiveActivity/`、`UITests/`、`Packages/MochyCore/{Sources,Tests}/` 下的 `.swift` 文件（排除 `.build/`）：

- 生产 `.swift` 文件：超过 `400` 行输出早期提示（`note`），超过 `500` 行输出审查提示（`review`）。
- 测试 `.swift` 文件：超过 `800` 行输出审查提示（`review`）。
- 单目录非测试 `.swift` 文件数：超过 `20` 个提示，超过 `25` 个审查提示。

遇到提示时，必须按 [ios/AGENTS.md](../AGENTS.md) 第 6 节一起审视本次触及的存量与新增代码结构。

### 3.5 `ios/scripts/guard/ratchet.sh`

按文件计数守卫 7 条规则（定义在 `ios/scripts/guard/ratchet.conf`，基线在 `ios/scripts/guard/ratchet/<rule>.txt`）：

| 规则名 | 检查范围 | 拦截模式 |
| --- | --- | --- |
| `process_refs` | 全部 `*.swift` 注释行 | `M[0-9]{2}`、`MP-[0-9]+`、`D-[a-z0-9]+-[0-9]+`、`Wave [0-9]+`、`Phase [0-9A-Z]+`、`(UI\|PR\|issue)? #[0-9]{2,5}` |
| `silent_try` | 生产 `.swift` 非注释行 | `try?` |
| `bare_discard` | 生产 `.swift` 非注释行 | 行首 `_ =` 且同行无 `//` 理由注释 |
| `test_sleep` | `MochyCore/Tests/` 与 `UITests/` 非注释行 | `Task.sleep(`、`Thread.sleep(`、`usleep(` |
| `raw_tokens` | `App/` 下排除 `App/DesignSystem/**` 的非注释行 | `Color(red:`、`Color(white:`、`Color(.sRGB`、`#colorLiteral`、`UIColor(`、`.font(.system(size:`、`Image(systemName:`、`Form {`、`.insetGrouped` |
| `view_networking` | `App/` 下排除 5 个组合根文件的非注释行 | `URLSession`、`URLRequest`、`URLSessionWebSocketTask`、`JSONDecoder`、`JSONEncoder`、`UserDefaults.standard`、`.urlSession`、`.authorizedRequest(` |
| `unsafe_concurrency` | 全仓 `*.swift`（生产 + 测试）非注释行 | `@unchecked Sendable`、`nonisolated(unsafe)` |

常用命令：

```sh
bash ios/scripts/guard/ratchet.sh                    # 全量检查
bash ios/scripts/guard/ratchet.sh --quick            # pre-commit 入口（当前等同全量）
bash ios/scripts/guard/ratchet.sh silent_try         # 单独检查某一条或几条规则
bash ios/scripts/guard/ratchet.sh --baseline silent_try  # 导出当前计数，仅用于调低基线
```

---

## 4. 提交和推送前跑什么

| 改动类型 | 必跑命令 |
| --- | --- |
| 任意改动（提交前自动触发） | `.githooks/pre-commit`（含 `hygiene.sh --staged`、`shape.sh`、`ratchet.sh --quick`） |
| 仅改文档或守卫脚本 | `make -C ios verify-guard` + `bash scripts/guard/hygiene.sh --staged`（改到根 `scripts/guard/shape.sh` 时补跑 `GOWORK=off go test -count=1 ./internal/archtest -run TestGuard`） |
| 改 `Packages/MochyCore` | `make -C ios verify-core` + `make -C ios verify-guard` |
| 改 `App/`、`LiveActivity/`、`ShareExtension/`、`project.yml` 或交付最终候选 | `make -C ios verify`；涉及真机特性、扩展嵌入、发布配置或重大重构时加跑 `make -C ios verify-build-device` |
| 改关键端到端交互路径 | 在上述基础上跑 `make -C ios test-ui`（干净检出可直接裸跑，默认经 `xcrun simctl` 自动挑选可用 iPhone/iPad 模拟器 UDID；也支持 `SIM_DEST='platform=iOS Simulator,name=...'` 显式覆盖与 `DERIVED_DATA_PATH=/path/to/dd` 复用缓存） |

---

## 5. 临时 `-derivedDataPath` 与工程文件清理策略

`ios/Makefile` 中的 `verify-build-sim`、`verify-build-device` 与 `test-ui` 严格遵守以下磁盘卫生策略：

1. 每次运行默认用 `mktemp -d "${TMPDIR:-/tmp}/mochy-ios-*-dd.XXXXXX"` 创建独立临时 DerivedData 目录，并通过 `-derivedDataPath "$dd"` 传给 `xcodebuild`。其中 `test-ui` 在同一次生命周期内使用同一个 DerivedData 目录先后执行 `build-for-testing` 与 `test-without-building`，因此可在干净检出上直接自包含运行；若调用方显式传入 `DERIVED_DATA_PATH=...`，则复用该目录且退出时不删除调用方目录。
2. 在脚本开头注册 `trap cleanup EXIT`，无论构建或测试成功、失败还是被中断，退出时都会立即 `rm -rf "$dd"` 释放由本次命令创建的临时编译产物，避免多 worktree 并行开发把本机磁盘占满，也避免不同分支之间互相污染模块缓存。
3. `Mochy.xcodeproj` 是 XcodeGen 的生成产物（已列入 `ios/.gitignore`）。如果命令启动前 `Mochy.xcodeproj` 不存在、由本次命令调用 `xcodegen generate --spec project.yml` 临时生成，则 `cleanup` 在退出时一并删除它；如果开发者已经手动运行 `make -C ios generate` 在 Xcode 里打开了工程，则保留已有的 `Mochy.xcodeproj`，不破坏本地 IDE 状态。

---

## 6. 已知缺口

- **评审兜底项**：L4 组合根是否暗藏业务分支、视觉微调是否偏离 `WEB-PIXEL-PARITY`（且未入 `IOS-NATIVE-R1/R2` 台账）、触感/微音效是否在禁区触发，目前仍需结合代码评审与真机/模拟器目视核对。
- **实时 Keychain CRUD 测试边界**：`CredentialStoreContractTests` 在 macOS 无签名 `swift test` 环境下对 `InMemoryCredentialStore` 执行完整行为契约，并对 `KeychainCredentialStore` 校验 service 命名空间隔离与错误描述；直接调用系统 `SecItem` API 的实时 Keychain 读写测试需要带代码签名与 Keychain entitlement 的 iOS/macOS 宿主包（无法在无签名 SwiftPM 进程中执行）。
- **环境依赖**：`verify-build-sim`、`verify-build-device` 与 `test-ui` 依赖 macOS 与 **Xcode 27.1+**（**iOS 27.1 SDK**，`deploymentTarget: 26.0`，用于编译 `UIHingeInteraction` 与视图保留区域 `UIView.reservedRegions(kind:)` 的 `divisionRegions` / `occlusionRegions` API）；在无 Xcode 27.1+ 的环境里只能运行 `verify-guard`（以及受限的 Swift 工具链检查），交付时必须如实写明缺项及原因。
