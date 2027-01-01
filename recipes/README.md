# Recipes

Each one says when to use it, when not to, what it costs, and what would make you switch.

| You need | Start with | Status |
|---|---|---|
| [One small service](one-service.md) | Go, SQLite, systemd | **Measured** |
| [A small local model](local-model.md) | llama.cpp and a 1.2B model | **Measured**, answers on 3 questions only. The model for meanings: not yet |
| [Several machines writing at once](postgres.md) | PostgreSQL | **Tested**, not under load |
| [Background jobs](jobs.md) | A table in the same database | **Measured** |
| [Something kept the way you described it](desired-state.md) | A loop, then maybe Kubernetes | Loop **tested**, Kubernetes part is advice |
| [Your program on your phone](telegram.md) | A Telegram bot | **Measured** against a stand-in, not with Telegram itself |
| [A thread for each conversation](slack.md) | A Slack app | **Tested** against a stand-in, not with Slack itself |
| [Looks at your machine](checks.md) | A list of fixed commands | **Tested** |
| [Any command, after your yes](commands.md) | A user without rights, reached over SSH | The tool is **tested**, the user and its walls are advice |
| [What is known about your machine](handbook.md) | A folder of short pages | The program is **tested**, how well a model uses it is not measured yet |
| [Pages of the web](web.md) | A plain request, and Chromium only where that isn't enough | **Measured** against pages on the same machine, not with the real web |
| [Conversations to look into](conversations.md) | A file of JSON lines for each day | **Tested** |
| [A public address with HTTPS](https.md) | Caddy | **Tested** on localhost, not with a public domain |

**Measured** means that it ran and the numbers are from that run. **Tested** means that it ran and passed, with no useful numbers.
**Advice** means that nobody ran it for this repository.

Unless a recipe says otherwise, it ran on a cloud Linux machine with 4 cores of an Intel Xeon at 2.3 GHz, on December 30, 2026.
Memory carries over to other machines well. Speed does not.
