# Diagrams

![Overview](overview.svg)

[`overview.svg`](overview.svg) shows the six services as built, with the
planned parts dashed around them. [`overview.txt`](overview.txt) is its text
source; change both together.

| File | Shows |
| --- | --- |
| [calculate-request.md](calculate-request.md) | One calculation: the request with its token check and steps, then the event from outbox to history or to the dead letters. |
| [login.md](login.md) | Sign-in on the page, and the token check every service makes. |
| [settings.md](settings.md) | A settings change on its way to every replica, and what a replica does at start. |
| [data-model.md](data-model.md) | The tables, by schema. |

Conventions: Mermaid 11, with no colours set, so the diagrams read the same in
light and dark themes. Every edge has a label. Each file starts with a status
line and has at most two diagrams. The exception is data-model.md, which has
one diagram per schema and a few lines of notes. Diagrams change in the same
change as the code.
