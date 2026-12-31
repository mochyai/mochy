import { locale } from '@/shared/i18n'

const DEMO_MARKDOWN_ZH = `# 前端展示能力综合演示

这个默认会话把思考过程、Markdown 渲染和当前已有的 tool call 展示放在同一个 session 里，方便一次性检查聊天页的主要展示能力。

---

## 1. 基础文本格式

这是普通文本。**这是粗体**，*这是斜体*，***这是粗斜体***。

~~这是删除线文本~~，这是\`行内代码\`。

> 这是一段引用文字。
> 引用可以有多行。

---

## 2. 列表

### 无序列表
- 苹果
- 香蕉
  - 小香蕉
  - 大香蕉
- 橙子

### 有序列表
1. 第一步：准备材料
2. 第二步：开始制作
3. 第三步：完成

---

## 3. 代码块

\`\`\`javascript
function quickSort(arr) {
  if (arr.length <= 1) return arr;
  const pivot = arr[Math.floor(arr.length / 2)];
  const left = arr.filter(x => x < pivot);
  const middle = arr.filter(x => x === pivot);
  const right = arr.filter(x => x > pivot);
  return [...quickSort(left), ...middle, ...quickSort(right)];
}
\`\`\`

---

## 4. 表格

| 功能 | 状态 | 优先级 |
|:-----|:----:|-------:|
| 代码高亮 | ✅ 完成 | 高 |
| Mermaid 图表 | ✅ 完成 | 高 |

---

## 5. Mermaid 图表

\`\`\`mermaid
flowchart TD
    A[开始] --> B{用户登录?}
    B -->|是| C[显示主页]
    B -->|否| D[显示登录页]
    C --> E[结束]
\`\`\`

**演示完毕！**`

const DEMO_MARKDOWN_EN = `# Frontend Capability Showcase

This default conversation combines reasoning, Markdown rendering, and all built-in tool call cards in one session.

---

## 1. Basic Formatting

Regular text. **Bold text**, *italic text*, ***bold italic***.

~~Strikethrough~~ and \`inline code\`.

> Blockquote text.
> Quotes can span multiple lines.

---

## 2. Lists

### Unordered
- Apple
- Banana
  - Small banana
  - Large banana
- Orange

### Ordered
1. Step 1: Prepare materials
2. Step 2: Build
3. Step 3: Done

---

## 3. Code Block

\`\`\`javascript
function quickSort(arr) {
  if (arr.length <= 1) return arr;
  const pivot = arr[Math.floor(arr.length / 2)];
  const left = arr.filter(x => x < pivot);
  const middle = arr.filter(x => x === pivot);
  const right = arr.filter(x => x > pivot);
  return [...quickSort(left), ...middle, ...quickSort(right)];
}
\`\`\`

---

## 4. Table

| Feature | Status | Priority |
|:-----|:----:|-------:|
| Syntax highlight | ✅ Done | High |
| Mermaid diagram | ✅ Done | High |

---

## 5. Mermaid Diagram

\`\`\`mermaid
flowchart TD
    A[Start] --> B{Signed in?}
    B -->|Yes| C[Show Home]
    B -->|No| D[Show Login]
    C --> E[End]
\`\`\`

**Demo complete!**`

export const getDemoMarkdown = (): string =>
  locale.value === 'zh-CN' ? DEMO_MARKDOWN_ZH : DEMO_MARKDOWN_EN
