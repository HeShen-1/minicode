# AGENTS.md

个人 CLI code agent(单用户,GLM 中转)。Go 单模块:`cmd/` + `internal/`。代码导读与运行方式见 README.md。

## Agent skills

### Issue tracker

GitHub Issues(HeShen-1/mini-agent,`gh` CLI;wayfinder 图 = issue #1)。See `docs/agents/issue-tracker.md`.

### Triage labels

默认五件套:needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix。See `docs/agents/triage-labels.md`.

### Domain docs

single-context:根 `CONTEXT.md` + `docs/adr/`,由 /domain-modeling 懒创建。See `docs/agents/domain.md`.
