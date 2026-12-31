# Working in this repository

goish is an issue tracker in Go, live at https://issues.akarpov.ru. Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) before a larger change, its seven rules come first.

## Commands

```sh
make db        # PostgreSQL for tests
make check     # what CI checks, run it after every change
make generate  # after a change in queries, migrations, REST types or api/
make seed dev  # demo data and the server on :8080
```

One package: `GOISH_TEST_DATABASE='postgres://goish:goish@localhost:5433/goish?sslmode=disable' go test ./internal/service -run TestMemory`.

## Style

- Code, comments, logs and errors are in English. A comment is one line and says why. Most functions need none.
- Small functions, early returns, no layers without a second user. No new dependency without a strong reason.
- Rules live in `internal/service`. Handlers, pages and tools translate input and output, nothing more.
- Errors for people: `domain.Invalid("field", "Text")`, `domain.Conflict("code", "Text")`. The English text is also the key for the translation.
- Changes run inside `run(...)`: it repeats a command with the same key safely and counts it.

## Where things go

| You add | Touch |
| --- | --- |
| a query | `internal/db/queries/*.sql`, `make generate` |
| a table or column | a new migration, up and down, only adding things |
| a REST address | `internal/httpapi/routes.go`, the contract and `client/types.go` follow from `make generate` |
| an MCP tool | `internal/mcpserver/tools.go` |
| a page | a method in `internal/web`, a route in `routes.go`, a template, the list in `TestEveryPage` |
| a text on a page | `{{t "English"}}` in templates, `t("English")` in scripts, a line in `internal/i18n/ru.json` |
| something the agent may look up | `internal/triage/look.go`, `prompts/tools.md`, an icon and a name in `internal/web/funcs.go` |

`TestRussianIsComplete` fails on a missing translation, `TestEveryPage` opens every page and link in both languages.

## Never

- commit `.env`, dumps, tokens or anything from `backups/`;
- edit `*.gen.go`, `api/openapi.yaml`, `client/types.go` or `ru.js` by hand;
- give the Codex container the database, the `data` network or `.env`;
- let text of people outside the team start the agent or enter the memory;
- deploy or run migrations on the server without the owner. The runbook is [docs/DEPLOY.md](docs/DEPLOY.md).

Issues of this project are in goish itself, project `GOISH`. Put the key into commit messages.
