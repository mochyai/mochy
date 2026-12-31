[English](CONTRIBUTING.md) · **简体中文**

# 参与 Mochy 开发

## 开始改动

先读[仓库开发指南](AGENTS.md)。改前端时还要看[前端开发指南](web/AGENTS.md)。两份指南的第 5 节都按任务列出了相关文档。改动会影响用户看到的内容或操作方式时，先和项目负责人确认方案。

从最新的 `main` 创建分支和独立工作树。下面假设项目仓库的远端名为 `origin`。提交前检查需要安装 `gitleaks`。

```sh
git fetch origin main
git worktree add -b my-change ../mochy-change origin/main
cd ../mochy-change
git config core.hooksPath .githooks
```

## 验证改动

按[验证指南第 8 节](docs/verification.md)核对本次改动需要的检查，推送前对最终候选一次跑齐可等价执行的部分。

- 后端主模块用 `make verify`。未设置 `TEST_DATABASE_DSN` 时会跳过 PostgreSQL 测试。
- 前端在 `web/` 下运行 `bun install --frozen-lockfile`，按[前端验证指南第 2 节](web/docs/verification.md)检查。Vitest 在隔离环境中运行。

## 提交 Pull Request

用英文写提交信息，格式为 `type(scope): summary`。只推送自己的分支。开 PR 前先取得项目负责人确认，再向 `main` 提交 PR，说明解决了什么问题、改了什么、实际跑过哪些检查及结果。

Mochy 采用 [Apache-2.0](LICENSE)，附有 [NOTICE](NOTICE)。按[项目决策](docs/decisions.md)第 4.2 节，贡献者无需签署贡献者许可协议（CLA）。
