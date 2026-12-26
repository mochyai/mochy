# 用户停止一轮运行的呈现

## 原则

停止是用户自己的操作，不是故障。用户需要知道的只有三件事：停在哪了、哪些操作做了一半（可能已有副作用）、能否继续。所以停止的任何呈现都不用红色、不说"错误"、不出现底层错误原文。

同一事实只有一个信号、一个位置：

| 层 | 呈现 | 依据 |
|---|---|---|
| Run | 终止条"本轮已停止" | activity `latest_run.status === 'cancelled'`（持久，`ChatCard.vue` terminalNotice） |
| 消息 | 已产出的文字 / 推理原样保留，不追加文案，不变红；什么都没产出的回复不显示 | 截断轮在历史里带 `_incomplete`（可"继续"），空轮不在历史里 |
| 工具 | 被打断的调用显示中性"已中止" | 调用没有 result 且 run 已结束（`useToolAborted`） |

## 契约

- 后端以 `RUN_ERROR{code:'cancelled'}` 结束被停止的 run，原始流与 `/events` 续接流一致。
- 被停止打断的工具调用没有 result；工具自身的失败仍是 `{"error":...}` result，显示红色失败。
- 后端如何保证这些、模型下一轮看到什么，见已归档旧后端仓库的 run-stop 契约记录；中断时已产生的输出怎样保留，见根目录的 `docs/interrupted-output.md`。

## 实现

`cancelled` 与客户端中止兜底都走 `agUiStreamHandler` 的 `closeStopped()`：与 `RUN_FINISHED` 相同的收尾，并移除完全空的回复占位；之后以库为准。

## 不做

- 不在前端匹配 `"context canceled"` 字符串改写文案：那只统一了表面，持久化和模型看到的仍是错误。
- 历史上已落库的 `{"error":"context canceled"}` 结果仍显示为失败，不做兼容映射。
