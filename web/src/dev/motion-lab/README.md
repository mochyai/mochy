# Motion Lab 会话动效慢放实验室

本地开发工具入口 `chat-motion-lab.html`（仅 dev server 与 `vite.motion-lab.config.ts`，不进生产构建）。聊天区域在独立 iframe（`chat-motion-lab-frame.html` -> `src/dev/motion-lab/frame.ts`）中运行生产 `ChatLayout / useChatShell / useChat`、API 调用、SSE parser、AG-UI adapter、store 和组件，通过逻辑时钟和脚本回放传输层离线演练 26 组构造场景，也可以导入本地 JSON 场景文件回放。

```sh
bun run dev --host 127.0.0.1 --port 5411 --strictPort
```

访问 http://127.0.0.1:5411/chat-motion-lab.html 。

```sh
VITE_API_BASE_URL='' bunx vite build --config vite.motion-lab.config.ts
```

静态产物为 `dist-motion-lab/`，含回放 iframe，不包含主应用 Service Worker，且生产构建 `bun run build` 不包含任何实验室入口或回放代码。
