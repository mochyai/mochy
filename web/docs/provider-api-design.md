# Provider 与模型管理后端接口

> 权威代码入口：后端 [`internal/model/httpapi/`](../../internal/model/httpapi/)，前端 [`web/src/features/provider/api/`](../src/features/provider/api/)（`modelApi.ts`、`providerApi.ts`）。字段与响应形态由共享契约样本 `internal/model/httpapi/testdata/web-provider.json` 及前端 `*.contract.test.ts` 共同钉住。

## 设计原则

模型目录（Catalog）、渠道（Channel）、绑定关系、路由策略和凭据管理均由后端 `model` 上下文作为唯一业务规则主人持久化与校验：

- **统一原生接口**：直接由 `internal/model/httpapi` 在 `/api/*` 下导出，管理员系统作用域挂在 `/api/admin/*`。
- **凭据安全**：API Key 经 `model/data/credsealed` 服务端加密落库，读接口仅返回掩码/配置状态，轮换走独立的 `PUT /api/channels/{id}/key`；聊天请求不携带明文 key，也不由客户端拼上游 URL。
- **乐观并发控制**：渠道与目录项均携带单调递增的 `version`，修改与删除按版本 CAS，冲突返回 `409`。
- **多形态一致**：SQLite 与 PostgreSQL 共用同一套 HTTP 语义与存储契约。

---

## 端点总览

### 模型与路由预览（`modelApi.ts`）

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/models` | 列出当前用户可见的模型目录、可用性与绑定摘要 |
| `GET` | `/api/models/presets` | 获取内置模型预设目录 |
| `POST` | `/api/models/match` | 按上游模型 ID 匹配已有目录模型 |
| `GET` | `/api/models/{id}/route-preview` | 预览某个模型在当前策略下的候选渠道链路 |
| `GET` | `/api/models/{id}/capabilities` | 查询模型的能力与思考档位 |
| `GET` | `/api/request-formats` | 查询后端支持的请求协议格式列表 |

### 模型目录维护（`modelApi.ts` / `providerApi.ts`）

| 方法 | 路径 | 用途 |
|---|---|---|
| `POST` | `/api/catalog` | 新建模型目录项 |
| `PATCH` | `/api/catalog/{id}` | 更新模型名称、描述、能力或参数（带 `version` CAS） |
| `PUT` | `/api/catalog/{id}/capabilities` | 更新模型能力声明 |
| `DELETE` | `/api/catalog/{id}` | 删除模型目录项（带 `version`） |
| `POST` | `/api/catalog/{id}/bind` | 将渠道模型绑定到该目录项 |
| `PUT` | `/api/catalog/{id}/bindings` | 调整绑定的支持格式 |
| `POST` | `/api/catalog/{id}/unbind` | 解除绑定 |
| `POST` | `/api/catalog/{id}/reorder` | 调整单个模型的渠道优先级 |
| `POST` | `/api/catalog/reorder` | 调整目录模型全局排序 |
| `POST` | `/api/catalog/reset` | 重置用户目录配置 |

### 渠道与探测（`providerApi.ts`）

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/channels` | 列出用户渠道（API Key 脱敏） |
| `POST` | `/api/channels` | 新建渠道 |
| `PATCH` | `/api/channels/{id}` | 更新渠道名称、地址、协议、参数等（带 `version` CAS） |
| `PUT` | `/api/channels/{id}/key` | 写入、轮换或清空渠道 API Key |
| `PUT` | `/api/channels/{id}/enabled` | 启用或停用渠道 |
| `DELETE` | `/api/channels/{id}` | 删除渠道（带 `version`） |
| `PUT` | `/api/channels/{id}/binding` | 替换渠道某条模型绑定 |
| `POST` / `PUT` / `DELETE` | `/api/channels/{id}/unlinked` | 管理尚未关联目录项的渠道模型 |
| `GET` | `/api/channels/{id}/remote-models` | 由服务端代拉取渠道上游模型列表 |
| `GET` | `/api/channels/{id}/balance` | 查询渠道余额 |
| `GET` | `/api/channels/presets` | 获取内置渠道模板 |
| `GET` | `/api/channels/official` | 获取部署方提供的服务端渠道列表 |
| `POST` | `/api/channels/probe` | 探测未保存或已保存渠道的连接与可用模型 |
| `POST` | `/api/channels/reorder` | 调整渠道全局优先级 |
| `POST` | `/api/channels/reset` | 重置用户渠道配置 |

### 路由策略与管理员接口

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` / `PUT` | `/api/routing-policy` | 读取或更新用户的渠道切换与容错策略 |
| `GET` / `POST` / `PATCH` / `PUT` / `DELETE` | `/api/admin/channels*`、`/api/admin/catalog*` | 管理员维护系统级渠道与模型目录 |
| `POST` | `/api/admin/channels/{id}/credits` | 管理员为带初始余额的渠道入账 |
| `POST` | `/api/admin/keyring-check` | 检查服务端密钥环可读性 |

---

## 对话集成与验证

- 聊天请求只传目标模型标识与可选的指定渠道标识；路由解析、凭据解密、重试和故障切换全部在后端 `model/app` 完成，前端不传输明文密钥。
- 前后端接口契约由 `internal/model/httpapi/testdata/web-provider.json` 与前端 `modelApi.contract.test.ts`、`providerApi.contract.test.ts` 双向守卫；后端路由与并发冲突由 `internal/model/httpapi/*_test.go` 覆盖。
