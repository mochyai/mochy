# 设置

本篇管设置页里的行为：分区与下钻、保存与离开、渠道、模型、Agent、思考档位梯、网页搜索、设备。设置页作为"目的页"的路由层（复用聊天布局、离开目的页的规则、手机上的滑轨）见 [navigation.md](navigation.md)；聊天输入框里的模型药丸和思考档位控件见 [composer.md](composer.md)。

## 依赖的后端行为

出处是旧后端仓库的前端契约文档第 16、17.1、17.3 节。

- 读渠道模型列表、验 Key、查余额都由后端代读（`POST /providers/probe`、`GET /providers/{id}/balance`），浏览器从不直连上游的 `/models`（直连不带 Key，会误报"Key 无效"）。绑定可以没有关联模型；删除模型时，后端把它在各渠道上的 ID 转为未关联，不删除。
- 渠道按格式存请求地址 `endpoints`：`format → {mode: base|full, url}`，完整端点下后端保留 SDK 自带的查询参数。`GET /models/presets` 是内置模型目录（带官方档位梯），`GET /providers/presets` 是知名渠道清单，安装命令的下载地址来自 `GET /machines/install`。

## 1. 分区与导航

### 设置是主从下钻，地址就是位置

路由是 `/chat/settings/:section?/:sub*`，分区（账户、功能、显示、渠道、模型、Agent、网页搜索、设备、用量）只认 `SETTINGS_SECTIONS`。桌面左列表右详情；地址停在 `/chat/settings` 时右边默认显示账户（开了鉴权）或功能，只是视觉默认，不改写地址、不加历史。旧链接 `/chat/models?tab=…`、`settings/models?tab=…` 跳到对应新分区，其余查询参数保留。

- 代码：`src/shared/composables/useDestinationNav.ts` 的 `SETTINGS_SECTIONS`、`legacySettingsRedirect`；`src/components/chat/SettingsView.vue` 的 `activeSection`
- 测试：`src/router/chatRoutes.test.ts`「redirect /chat/models to the section its tab is now, keeping the rest of the query」「redirect an old settings tab link to its own section」；视觉默认分区无测试

### 页面和面板按路径寻址；"返回上一级"不留前进记录；从聊天进来直达正在用的对象

渠道里某个模型 ID 的面板是 `channels/<id>/binding/<渠道内 ID>`，Agent 的模型选择是 `agents/<id>/model`；关面板回到页面自己的地址，同一条历史记录。返回上一级时，上一页正是父页面就后退一步（被离开的页面不留成"前进"记录），否则（从链接或刷新进来）用父页面替换当前记录。从聊天进设置：Agent 模式下用的是已保存的 Agent 就打开它的页面，否则打开当前模型的页面，模型不在列表里或没选则打开模型列表。

- 代码：`src/components/settings/useSettingsNav.ts` 的 `useSettingsNav`；`src/features/settings/settingsEntry.ts` 的 `settingsEntry`
- 测试：`src/components/settings/useSettingsNav.test.ts` 全部用例；`src/features/settings/settingsEntry.test.ts` 全部用例

## 2. 编辑、保存与离开

### 显示偏好在本机保存

主题色下方的「浅色风格」默认选「清透」，可切换到「经典」。选中后立即生效，切换主题色时保留选择，深色模式外观不变。配色规则见 [设计系统](../design-system.md#5-材质与玻璃)。

### 开关、勾选、排序立即生效；文字字段走底部保存条

开关这类一下就完成的操作立即发请求；名称、地址、Key 这类文字字段攒在草稿里，有改动时出现底部浮动保存条。store 不吞错：保存、删除、开关失败都抛给页面显示，本地数据保持原样。

- 代码：`src/components/settings/ui/SaveBar.vue`；`src/features/provider/stores/providerStore.ts`
- 测试：`src/features/provider/stores/providerStore.test.ts`「update, delete and the switches reject and leave the provider as it was」「propagates API errors to caller」

### 有未保存的修改时，离开页面要先确认

任何离开当前页面的导航（返回、链接、换分区、底部导航）都先弹应用内确认框"放弃未保存的修改？"；只改本页查询参数、开关本页的面板不算离开。保存、完成或取消后页面先把 dirty 置假；新建页的"取消"直接回列表，不问。确认一律用应用内确认框（`confirmAction`），不用 `window.confirm`。

- 代码：`src/components/settings/useUnsavedGuard.ts`；`src/components/settings/ui/confirm.ts` 的 `confirmAction`
- 测试：`src/components/settings/useUnsavedGuard.test.ts` 全部用例；`src/components/settings/agents/AgentDetailPage.test.ts`「取消 on a new agent goes back to the list without asking」

### 新建完成回到列表并标出新行；编辑保存留在原页

新建渠道、模型、Agent 成功后回到列表，新行带 `data-just-created` 标一次（滚进视野，动画结束后去掉），之后再回来不再标。编辑已有对象，保存后留在原页。

- 代码：`src/components/settings/ui/useJustCreated.ts` 的 `markCreated`、`useJustCreated`
- 测试：`src/components/settings/agents/AgentsPage.test.ts`「marks the row just added, once」；`AgentDetailPage.test.ts`「saves every field, then goes back to the list marking the new row」

### 列表拖动排序：拖过两端落到首尾，跨过一半才换位

拖到首行以上或末行以下任意远都落到开头或末尾；跨过邻行一半才换位；靠近滚动区边缘自动滚动；Esc 或指针取消放回原位；拖动柄聚焦后也可用 ↑/↓。

- 代码：`src/shared/composables/useDragReorder.ts`；`src/components/settings/ui/useReorder.ts`
- 测试：`src/shared/composables/useDragReorder.test.ts` 全部用例

### 同步遮罩只在设置页，不挡会话

刷新后模型目录、渠道重新同步期间，设置面板上盖模糊遮罩（编辑会被同步覆盖）；会话页不加遮罩（冷启动每次转圈不可接受），模型选择器自己表达状态。遮罩做成它覆盖的面板的子元素，由面板自己的裁切和圆角决定形状，`top` 取面板标题栏高度；外层猜内层几何，在每种形态下都会错位。

- 代码：`src/components/chat/StoreSyncOverlay.vue`；`src/components/chat/SettingsPanel.vue`
- 测试：`e2e/store-sync-overlay.spec.ts`「sync overlay covers the settings below its header」（三种视口）；"会话页没有遮罩"无测试

## 3. 渠道

### 新建渠道：两步随时可切换；自动探测协议并跟着读取勾选，直到用户动过

第一步填连接，第二步选模型；没填完第一步也能先看第二步（列表会说缺什么并给"回到第 1 步"）。知名渠道在输入 Key 后 600ms 由后端检查 Key 并读模型，旧值的结果丢弃；自定义渠道在未手动改过接口格式时，失焦或探测前会自动规整带明确协议尾路径（`/responses`、`/chat/completions`、`/anthropic`、`/v1/messages`、`/gemini`、`/v1beta`）的 Base URL 并切换对应格式，输入 `sk-ant-` / `AIza` 排他前缀 Key 时也会本地推断格式；更换 Base URL 时会清除上次自动识别的格式与端点，避免跨站点残留；填好地址与 Key（或本地回环地址）后同样 600ms 防抖探测，后端并发用零 Token 请求探测实际可用的协议与 Anthropic/Gemini 子路径并自动回填勾选，未填 Key 的非本地地址仍在进入第二步时读；发送位置是不在线的电脑时不读。读到列表后，用户自己的模型里能确定对上的自动勾选，换 Key 重读时重新勾；用户手动勾或取消过一次，之后勾选全归用户。Key 被拒（`auth === 'invalid'`）时什么都不勾，哪怕仍返回了公开列表。几个 ID 对上同一模型时，模型自己的 ID 优先，再是带厂商前缀的，其余平局留给用户。

- 代码：`src/components/settings/channels/ChannelNewPage.vue`（`readNow`、`touched`、`formatsTouched`、`keyRejected`）；`src/features/settings/channels/channelRules.ts` 的 `autoSelect`；`src/features/settings/channels/channelFormatDetect.ts` 的 `normalizeCustomBaseUrl`、`inferKeyFormat`、`isLoopbackUrl`
- 测试：`src/features/settings/channels/channelRules.presets.test.ts` describe「autoSelect: the models a new channel starts with checked」；`src/features/settings/channels/channelFormatDetect.test.ts` 全部用例；`src/components/settings/channels/ChannelNewPage.test.ts` 全部用例；`src/features/provider/api/providerApi.presets.test.ts` describe「probeChannel」

### 读不到远端列表时，不用我们的模型列表凑数

渠道模型列表只放渠道返回的 ID 和渠道上已有的 ID。读不到时说明原因（缺 Base URL、地址无效、渠道不提供列表、读取失败），能重试的给"重试"。"从我的模型中选择"是固定的次要入口，用户自己挑。

- 代码：`src/components/settings/channels/ChannelModelList.vue`；`channelRules.ts` 的 `unreadReason`
- 测试：`src/components/settings/channels/ChannelModelList.test.ts` 全部用例；`src/components/settings/channels/OwnModelsSheet.test.ts` 全部用例

### 只有高置信才自动关联；对不上的 ID 以"未关联"加入渠道，不自动新建模型

渠道列表由后端随探测结果返回匹配建议，手输 ID 也向后端查询。已有绑定按保存的字面值显示。渠道内 ID 和模型比的是"词"：转小写、去掉最后一个 `/` 之前的厂商前缀、去掉 `:free`、去掉尾部的 `latest` 和日期，再在非字母数字处、字母与数字交界处切开。优先级是 ID 原样相同 > 唯一一个 ID 同词 > 唯一一个名称同词；平局不关联，多或少一个词（mini、preview、`:thinking`）也不关联，只用于排序。先比用户自己的模型，再比内置目录里用户还没有的。对不上的 ID 只加进渠道、不建模型；只有用户在关联面板里主动选"新建模型"才进模型列表（ID 是内置模型时按它的名称建）。删除模型后前端重读渠道列表（ID 已转为未关联），渠道行显示"N 个未关联"。

- 为什么：渠道和模型分开，就是为了让聊天的模型选择框不被各渠道的 ID 撑满；低置信关联会挂错模型，宁可让用户自己选。
改渠道内 ID 或换关联时，`PUT /api/channels/{id}/binding` 一次保存绑定和接口格式。改名保留原有的默认顺序和模型单独排序，失败时原绑定不动。

- 代码：后端 `internal/model/app/model_match.go`、`internal/model/data/sql/binding_edit.go`，前端 `providerStore.ts` 的 `attach`
- 测试：`src/features/settings/channels/modelMatch.test.ts` 全部用例；`providerStore.test.ts`「creates no model for one already in the list, nor for an unlinked ID」

### 请求地址预览照后端的规则

Base URL 加该格式的路径；完整端点填 `{model}`（Gemini 还有 `{method}`），并保留 SDK 自带的 `alt=sse`。预览和后端不一致，用户就会按错的地址去配中转站。

- 代码：`channelRules.ts` 的 `requestUrls`、`endpointCheck`
- 测试：`src/features/settings/channels/channelRules.test.ts` describe「request addresses」，含「previews a Gemini full endpoint as the server sends it: the SDK’s alt=sse is kept」

### "官方"只表示知名渠道的官方地址；服务端提供的渠道叫"服务端配置"

知名渠道用它自己的官方地址时标"官方"，地址换成别的（用户自己的代理）就是普通渠道、不标。服务端提供的渠道，文案写"服务端配置的渠道"，标签和名称按服务端给的显示。文案和代码命名不出现"体验额度""DeepSeek 渠道"这类把可变配置当身份的说法；渠道代码不写任何具体中转站的特判。余额只在开关旁显示可花金额，只报花费的不算余额，用尽显示"余额不足"。

- 代码：`src/components/settings/channels/ChannelsPage.vue` 的 `officialOf`；`channelRules.ts` 的 `matchPreset`、`rowBalance`
- 测试：`channelRules.presets.test.ts` describe「matchPreset: which known channel an address is」「balances」；"官方"标签的显示无测试
- 暂缓：去充值入口没有做。

## 4. 模型、Agent 与思考档位

### 没有"默认模型"，Agent 的模型必填

不存在"站点默认模型"，官方渠道也只是一个渠道。新建 Agent 预填 `firstUsableModel`：列表里第一个现在能发送的模型，都不能发就取第一个。Agent 指向已删模型时提示，换一个之前不能保存。"已配置"和"现在能发送"分开说：配了渠道但渠道不可用（如电脑离线）的模型不算能发送。

- 代码：`src/features/settings/models/modelRules.ts` 的 `firstUsableModel`、`sendProblem`
- 测试：`src/features/settings/models/modelRules.test.ts`「a new agent starts on the first model that can be sent, else the first, else none」；`AgentDetailPage.test.ts`「says so, cannot be saved until another is chosen」

### 模型详情页：名片就地编辑、渠道全局/单独排序、上下文压缩策略与高级折叠

已登记的模型顶部显示负空间名片（48px 头像、名称、只读 ID 标签、简介与在线状态提示）；点「编辑」或直接点名称/简介就地进入编辑态，保存立即提交，取消/Esc 恢复原值。新建模型时名称、ID 标签与简介均可直接输入，随底部保存条一并提交。

多于 1 个渠道时，渠道组提供「跟随全局 / 单独排序」切换：跟随全局按渠道列表顺序只读展示序号，切到「单独排序」后显示「已单独排序」徽章与左侧拖动手柄并立即生效；切回「跟随全局」恢复全局顺序。

非纯生图模型显示「上下文与压缩」分组：非内置 ID 模型可经「参照规格」弹窗套用内置模型的上下文窗口、甜点压缩线与默认思考档位；新建未知模型且未选参照规格时，「上下文窗口」前置为必填项，填写有效 token 数前阻止添加。压缩阈值提供「推荐甜点 / 跑满窗口 / 自定义」三档；自定义模式展开凹槽滑条（支持点击数值精确输入、±3% 吸附推荐甜点与一键对齐甜点）。

上下文窗口（非前置时）、思考档位与补充指令收进底部「高级」折叠区：收起态展示摘要标签（修改后转为品牌徽章），展开后提供「恢复默认」（仅存在可恢复项时显示）。补充指令以 developer 角色追加给该模型，支持一键填入后端下发的官方优化模板或清空。

- 代码：`src/components/settings/models/ModelDetailPage.vue`、`ModelCardHeader.vue`、`ModelRoutes.vue`、`ModelNewChannelsSection.vue`、`ModelCompactionSection.vue`、`ReferenceSpecSheet.vue`、`ContextWindowField.vue`、`ModelAdvancedSection.vue`、`useModelChannelTools.ts`
- 测试：`src/components/settings/models/ModelDetailPage.test.ts` 全部用例；`src/features/settings/models/modelRules.test.ts`（`fullCompactionThreshold`、`sweetCompactionThreshold`）

### 思考档位梯：默认配置与自定义；选的档不在梯里时静默取最近的

模型默认跟随内置/参照规格的档位梯（`null` 表示默认配置，标「默认配置」标签）；任何编辑都让它成为用户自己的（标「自定义」），点「恢复默认」回到 `null`。梯有 2 到 10 档；档名是实际发出去的词（小写字母、数字、`-`、`_`，不翻译）；`off` 只能在最左、不能移动或改名；`auto` 是保留词。手动加的新模型从全集（off 到 max）开始，ID 匹配内置模型或选了参照规格时可点「恢复默认」改用其默认梯；新模型默认不选中任何档。Agent 或聊天选的档梯里没有时，静默用最近的标准档（平局取更强的；会思考的档不落到 `off`），不出提示；"重置"是 `high`，没有就取最近的。模型没有档位时，Agent 页在原卡片位置说"该模型无可选思考档位"。

- 代码：`src/features/settings/models/thinkingLadder.ts`；`src/features/agent/thinking.ts` 的 `thinkingWithin`
- 测试：`src/components/settings/models/ThinkingLadderField.test.ts` 全部用例；`src/features/agent/thinking.test.ts` describe「thinkingWithin」

## 5. 网页搜索

### 选择立即保存；当前方式用不到的控件原地禁用；Key 只写

搜索方式三选一：自动（默认）、模型搜索、搜索提供商。模型搜索下选"当前对话的模型"（`model` 为空）或模型列表里的一个（存它的 id），列表和模型设置页同一份目录；搜索提供商下选一家（按服务端给的顺序，不设推荐）并填它的 Key。选择一下就发请求，服务端确认后才移动，失败保持原样并说明；选了搜索提供商但还没选过提供商时，等选了提供商再保存（服务端不收没有提供商的这种方式）。当前方式用不到的控件留在原位、整组禁用，布局不跳。Key 只写：输入框保存后清空，页面只显示"已保存"，"清除"发空串；每家各存一把，切换提供商不丢。部署默认写在方式下面："部署默认：Firecrawl"，或"部署未配置默认提供商，自动方式将使用当前对话模型自带的搜索"。

抓取方式和搜索方式各选各的，同一套做法：自动（默认）、直接抓取、抓取提供商，下面是抓取提供商一组（只列会抓取的几家）。Key 按提供商存，一家一把：在抓取提供商下给 Exa 存了 Key，搜索提供商下的 Exa 也显示"已保存"。部署的抓取默认写在抓取方式下面，没有时写"部署未配置抓取提供商，自动方式将由服务端直接抓取"。

- 依赖的后端行为：`GET`/`PUT /api/tools/web-settings`；`PUT` 总是带全搜索方式、模型、搜索提供商、抓取方式、抓取提供商，`keys` 只列要改的：非空保存（去首尾空白）、空串清除、没列的不动；Key 从不返回。设计见仓库根目录的 `docs/web-search.md` 第 3、4 节和 5.2 节。
- 代码：`src/components/settings/search/WebSearchSettings.vue`（提供商和 Key 那一组是 `ProviderKeyGroup.vue`，搜索和抓取共用）；`src/features/settings/search/searchSettingsApi.ts`
- 测试：`src/components/settings/search/WebSearchSettings.test.ts` 全部用例；`src/features/settings/search/searchSettingsApi.test.ts` 全部用例

## 6. 设备

### 添加设备：一条命令装好并配对，确认后轮询直到新电脑出现

安装命令用部署给的下载地址，`--server` 指向当前页面所在的服务端；按系统切换 sh 与 PowerShell。读不到下载地址时说明并保留输入配对码的方式。确认配对后每 `PAIR_POLL_MS`（3 秒）查一次电脑列表，最多 `PAIR_POLL_MAX`（60）次，看到新电脑就停。撤销要在行内二次确认。

- 代码：`src/features/machines/components/DevicesView.vue` 的 `installCommand`、`submitConfirm`
- 测试：`src/features/machines/components/DevicesView.test.ts`「shows one install command: download from the deployment, pair with this server」「revokes only after the inline confirmation, never via window.confirm」
