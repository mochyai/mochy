# Provider & Model 管理系统设计

## 核心目标

设计一个**多 provider 轻松添加、模型自动并入已有目录**的供应商管理系统，支持灵活切换供应商优先级。

### 目标分解

1. **多 provider 并入** — 添加新 provider 时，其模型能自动识别并合并到已有的统一模型目录，而非产生大量重复条目。同一逻辑模型（如 Claude Opus 4.6）在不同 provider 有不同 ID（`claude-opus-4-6` vs `anthropic/claude-opus-4.6`），系统需要自动建立映射关系。
2. **供应商优先级** — 同一模型被多个 provider 提供时，支持全局 provider 排序和 per-model provider 优先级覆盖，决定实际使用哪个 provider 发送请求。
3. **低摩擦** — 子目标：填 API key → 选模型 → 聊天，操作步骤尽量少；映射过程尽量自动化，前缀匹配覆盖大多数情况，手动调整只在需要时出现。
4. **认知清晰** — 子目标：Provider tab 以 provider 视角展示（provider 的 ID 为主语），Chat 页面以用户视角展示（干净的 catalog model 名称）。两种视角不混淆。

所有设计决策优先服务于"多 provider 并入"和"优先级切换"两个核心能力，低摩擦和认知清晰是实现方式上的约束。

---

## 三层数据架构

```
CatalogModel (用户视角的"模型"，干净 ID)
  ↕ ProviderModelBinding (映射关系，含 overrideApiId)
Provider (供应商，含 baseUrl/apiKey/formats)
```

- **CatalogModel**: `{ id, name, description, providerPriority? }` — 用户在 chat 页面看到和选择的
- **ProviderModelBinding**: `{ modelId, overrideApiId?, supportedFormats }` — 某个 provider 如何提供某个 catalog model
- **Provider**: `{ id, name, baseUrl?, apiKey?, supportedFormats, models[] }` — 嵌套 bindings

### 解析链路 (resolveApiModelId)

Chat 发消息时：`catalogModelId` → 按 provider 优先级找 binding → 返回 `overrideApiId ?? catalogModelId`

- 支持 per-model provider priority（CatalogModel.providerPriority）覆盖全局 provider 顺序
- Fallback: 如果 priority 列表里没找到，继续搜剩余 provider

---

## 用户场景分析

### 场景 1: 首次添加 Provider

1. 填 name/URL/key/formats
2. 点"获取模型"→ 从 `/v1/models` 拉取远程模型列表
3. 从"未启用"列表点击添加
4. 自动创建 catalog entry + binding → 回 chat 页面即可使用

### 场景 2: 添加第二个 Provider，模型有重叠

三种情况：

- **精确 ID match**: 静默合并（addBinding 到已有 catalog model）
- **前缀匹配**: strip 已知前缀（`vendor/model` → `model`），匹配到 catalog → 自动设 `overrideApiId`
- **无法匹配**: 作为新 catalog model 添加

### 场景 3: 远程获取后自动填充 overrideApiId

`autoFillOverrideIds`: fetch 完成后遍历远程模型，prefix-strip 后匹配已有 binding，自动 update overrideApiId。仅填充尚未设置 overrideApiId 的 binding。

### 场景 4: 手动调整映射

编辑 binding 的"绑定到"combobox，可以重新选择 catalog model。overrideApiId 保持不变（是 provider 的固有 ID）。

---

## 核心设计决策

### 1. Provider tab 展示视角：以 provider 自己的 ID 为主语

- 主行显示 `overrideApiId || modelId`（provider 认识的 ID）
- 次行显示 `→ {catalog model name}`（绑定到哪个 catalog model）
- 编辑时用 combobox 选择/搜索 catalog model（替代原来的 "Override API ID" 输入框）

### 2. 前缀匹配规则

`stripPrefix`: split on first `/`, take everything after. Simple, predictable, covers 90% case (OpenRouter `vendor/model-name` pattern).

- 不做模糊匹配 — 模糊匹配不可预测，容易误判
- 匹配到 → 绑定到已有 catalog model + 设 overrideApiId
- 匹配不到 → 创建新 catalog entry

### 3. 远程模型获取：服务端探测与兼容路径

- 常规拉取经服务端代理完成（`POST /api/channels/probe` 与 `GET /api/channels/{id}/remote-models`），避免浏览器跨域（CORS）限制和在前端暴露已保存密钥
- 浏览器直连 `{provider.baseUrl}/models` 仅适用于上游开启 CORS 的场景；部分上游或聚合网关不支持浏览器 CORS，失败时给出清晰的中文错误提示
- 请求有明确超时，不静默重试

### 4. 统一模型面板（非分离 picker）

Provider 展开后：顶部搜索框 + 统计 → "已启用" section + "未启用" section

- 搜索统一过滤两个 section
- "已启用"带 inline edit（绑定到 combobox + 格式选择）
- "未启用"点击添加（自动 prefix match）
- Catalog picker 保留作为手动添加入口

### 5. overrideApiId 不由用户直接编辑

- 它是 provider 的固有模型 ID，在 addRemoteModelToProvider 时自动设置
- 编辑 binding 时只能改"绑定到"（catalog model）和 formats
- 如果需要改 provider ID，删掉重新从远程添加

---

## 尚未实现 / 后续迭代

| 项目 | 优先级 | 说明 |
|------|--------|------|
| Provider 创建 wizard（两步式） | 高 | 第一步填基本信息，第二步选模型。当前是分开的操作 |
| Chat 页面模型选择器改造 | 高 | 模型数量膨胀后需要搜索/分组/收藏 |
| 默认模型策略 | 中 | 新对话默认选哪个模型 |
| Provider 健康检查 | 中 | 配置完 key 后可选 test call，或 chat 时标记不可用 |
| 删除 Provider 时级联提示 | 中 | 某些模型可能只有这一个 provider |
| 模型能力差异 | 低 | 同模型不同 provider 的能力差异（function calling 等） |
| 批量选择优化 | 低 | 远程模型 50+ 时需要全选/按厂商分组等 |
| 后端原生模型与渠道接口 | 已落地 | 统一由 `internal/model/httpapi` 提供 `/api/models*`、`/api/catalog*`、`/api/channels*`、`/api/routing-policy` 与 `/api/admin/*` 接口，后端负责持久化、CAS 版本控制、API Key 加密与路由解析。详见 `docs/provider-api-design.md` |
