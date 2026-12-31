# goish

An issue tracker in Go for people who run many small projects: a board for every project, one personal plan across all of them, public bug reports, and an agent that prepares issues and knows what the project has already decided. It runs at https://issues.akarpov.ru.

- **Projects** with their own board, limits, labels, releases, epics and roadmap, public or closed.
- **My plan** puts work from all projects into one board with a personal order nobody else sees.
- **Reports** from people outside go to an inbox. They stay out of the board until you accept them, and the agent does not read them until you allow it.
- **The agent** (Codex, `gpt-6.3-astra` by default) works in a separate container. It walks through code, commits, issues and the memory by itself, and every step is visible while it happens.
- **The memory** of a project keeps decisions, constraints and conventions with the exact quote they came from. The agent creates issues with them in mind, you see and edit all of it.
- **A chat** turns plain text into issues, answers questions about the project and writes new decisions down.
- **Copy for an agent** hands an issue to Claude Code or Codex on your computer: text, decisions, code hints and what to ask over MCP.
- **Git** events from Gitea and GitHub at the same time, matched by the issue key in commits, branches and pull requests.
- **REST, a Go client and MCP** with fine-grained tokens: chosen projects, chosen rights, networks and a term.
- **Live pages** in English and Russian, dark and light, on a phone too, with browser notifications and mail.

## Try it

You need Docker and Go 1.27.

```sh
make db      # PostgreSQL for local work on port 5433
make seed    # demo projects, prints a session cookie and a token
make dev     # http://localhost:8080
```

Local mode has no real sign-in. Put the printed `GOISH_SESSION` into a cookie named `goish` for `localhost`.

## Run it on a server

[docs/DEPLOY.md](docs/DEPLOY.md) is a step by step runbook, written so that an agent on your machine can follow it.

| Document | What is inside |
| --- | --- |
| [docs/DEPLOY.md](docs/DEPLOY.md) | First start, nginx, administrator, updates, rollback, backups, monitoring |
| [docs/AUTH.md](docs/AUTH.md) | `auth.akarpov.ru` on Pocket ID, connected to Gitea and to goish |
| [docs/INTEGRATIONS.md](docs/INTEGRATIONS.md) | GitHub and Gitea sign-in, webhooks, Codex, notifications, mail, MCP clients |
| [docs/AGENT.md](docs/AGENT.md) | How the agent works, what it may see, the memory, prompts, limits |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Packages, data, rules that must not break |
| [docs/ACCEPTANCE.md](docs/ACCEPTANCE.md) | What was checked, how, and what was not |

## Work on it

```sh
make check      # vet, script syntax and tests, needs make db
make lint       # golangci-lint
make generate   # after a change in SQL, REST types or api/
make help       # everything else
```

Generated files are committed, CI fails when they are out of date: `internal/db/*.gen.go`, `api/openapi.yaml`, `client/types.go`, `internal/web/static/js/ru.js`. Notes for coding agents are in [CLAUDE.md](CLAUDE.md).

## Use the API

The reference with every address is at `/docs/api`, the contract at `/api/v1/openapi.json` and in [api/openapi.yaml](api/openapi.yaml).

```sh
curl -H "Authorization: Bearer $GOISH_TOKEN" "https://issues.akarpov.ru/api/v1/issues?project=AEGO&group=todo"
```

```go
import "go.akarpov.ru/goish/client"

c := client.New("https://issues.akarpov.ru", os.Getenv("GOISH_TOKEN"))
```

## License

goish is available under the [MIT License](LICENSE). Fonts Golos Text and JetBrains Mono come under the SIL Open Font License 1.1, the licenses of Go dependencies are next to their code in `vendor/`.
