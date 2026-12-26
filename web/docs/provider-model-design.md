# 渠道与模型目录管理系统设计

> 权威接口与契约说明见 [provider-api-design.md](./provider-api-design.md)；前端实现位于 `src/features/provider/` 与 `src/components/settings/`，后端权威规则与存储位于 `internal/model/`。

## 核心目标

设计一个**多渠道轻松接入、模型自动归并到统一目录、优先级灵活可调**的模型与渠道管理体验：

1. **多渠道归并** — 接入新渠道时，其上游模型自动识别并绑定到统一目录（Catalog）中的逻辑模型，而不是为同一逻辑模型制造多条重复目录项。同一逻辑模型在不同渠道下可能有不同上游 ID（例如带前缀的 `vendor/model-id` 与裸 `model-id`），由绑定关系映射。
2. **渠道优先级与故障切换** — 同一目录模型挂载多个渠道时，支持全局渠道顺序与单模型渠道优先级覆盖；实际路由解析、凭据读取与失败自动切换全部由后端 `model` 上下文执行。
3. **低摩擦接入** — 填写渠道地址与 API Key → 服务端探测拉取上游模型 → 勾选启用并自动匹配目录项 → 回到对话直接使用。
4. **双视角清晰分离** — 渠道详情页以渠道视角（上游模型 ID 为主语）管理绑定，对话页模型选择器以用户视角（统一目录模型名称与能力）展示，两种视角不混淆。

---

## 三层数据模型（后端 `model` 上下文主导）

```
Catalog（用户视角的逻辑模型目录，携带名称、能力、思考档位与单模型渠道优先级）
  ↕ Binding（渠道到目录模型的映射，含上游模型 ID 与支持的请求协议格式）
Channel（渠道配置，含基础地址、协议格式、加密保存的 API Key 与全局顺序）
```

- **Catalog（`/api/catalog*`、`/api/models*`）**：对话页选择模型与展示能力描述的唯一来源；支持乐观并发 `version` CAS、全局排序与单模型渠道优先级重排。
- **Channel（`/api/channels*`）**：承载接入端点、协议格式与启停状态；API Key 仅通过 `PUT /api/channels/{id}/key` 写入并由服务端加密落库，读接口只返回脱敏状态，前端不持有已保存明文密钥。
- **路由与故障切换（`/api/routing-policy`、`/api/models/{id}/route-preview`）**：聊天请求只携带目标目录模型 ID（及可选的指定渠道 ID），由后端按单模型优先级与全局渠道顺序解析候选链路并执行故障切换。

---

## 核心交互流程

### 1. 接入渠道与服务端探测

- 新建或编辑渠道时，点击“探测 / 拉取模型”分别调用 `POST /api/channels/probe`（未保存配置）或 `GET /api/channels/{id}/remote-models`（已保存渠道），统一由服务端代向上游拉取模型列表，避免浏览器跨域（CORS）限制和前端暴露密钥。
- 请求带明确超时，不静默重试；失败时把后端返回的分类错误直接展示给用户。

### 2. 上游模型匹配与目录绑定

- 拉取到上游模型列表后，经 `POST /api/models/match` 由后端按规范化规则匹配已有目录模型：
  - 命中已有目录项时，直接建立渠道绑定（`POST /api/catalog/{id}/bind` 或 `PUT /api/channels/{id}/binding`）并保留该渠道固有的上游模型 ID；
  - 无法匹配时，新建目录项或保留在渠道未关联列表（`/api/channels/{id}/unlinked`）供用户手动关联。
- 不做不可预测的模糊猜测；用户可在渠道详情页的绑定编辑器中随时调整“绑定到”的目标目录模型与支持的请求协议格式。

### 3. 渠道详情页展示视角

- 已启用绑定：主行显示该渠道固有的上游模型 ID，次行显示 `→ {目录模型名称}`；编辑时可切换目标目录模型与协议格式，不直接改写渠道固有上游 ID。
- 统一搜索与分区：渠道详情顶部提供统一搜索框，同时过滤“已启用”与“未启用”两个分区，并保留手动从目录挑选绑定的入口。

---

## 契约与验证

- 后端接口明细见 [provider-api-design.md](./provider-api-design.md)。
- 前后端响应结构由共享契约样本 `internal/model/httpapi/testdata/web-provider.json` 与前端 `src/features/provider/api/modelApi.contract.test.ts`、`src/features/provider/api/providerApi.contract.test.ts` 双向守卫。
