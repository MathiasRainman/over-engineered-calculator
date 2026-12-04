# Handbook

How work is done here, for new developers and coding agents alike.

| File | Read it when |
| --- | --- |
| [getting-started.md](getting-started.md) | You are new: tools and commands. |
| [rules.md](rules.md) | Before any change. |
| [making-a-change.md](making-a-change.md) | You are about to change something. |
| [layout.md](layout.md) | You need to find something or place new code. |

`AGENTS.md` is the entry point tools load on their own; `CLAUDE.md` imports it.
A rule lives in one file and others link to it. The one copy is the Invariants
section, kept identical in `AGENTS.md` and `rules.md`; the gate and the
`pre-commit` hook compare them.
