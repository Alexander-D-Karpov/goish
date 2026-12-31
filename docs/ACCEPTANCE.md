# Acceptance

State of 31 December 2026, version 1.1 before the first deployment. The numbers T01–T80 come from the specification.

- **PASS**: ran on this build, the evidence is named.
- **PARTIAL**: the logic ran, a part of the scenario needs something real that was not available.
- **NOT RUN**: nobody has done it yet, treat it as unknown.

Tests ran against PostgreSQL 16 on the development machine, the containers against PostgreSQL 18. Real accounts of GitHub, Gitea, OpenAI, a mail server and the production server were not available, so nothing here proves them.

## Whole checks

| Check | Result |
| --- | --- |
| `go test -race ./...` | passes, no races |
| `golangci-lint` 2.16.0 | no remarks, reviewed exceptions are in `.golangci.yml` |
| `govulncheck` | no known vulnerabilities |
| Generated files and `vendor/` | match their sources |
| Migrations down 4, up, down 1, up | pass on an empty database |
| Compose from `.env.example` | all containers healthy, `goish check` ends with ok |
| Backup, deletion, restore | same issues, memory and steps, by checksum |
| Browser, 41 steps in Chrome | board, dragging, undo, panel, conflict, tokens, phone at 360 px, work without JavaScript, memory, permission for the agent, copying |
| Every page and link, English and Russian | opens, valid structure, no missing texts |

## Load

93,639 issues, 468,068 comments, 50 projects, one project with 20,000 issues. Server, database and generator shared one machine with 2 virtual cores. Time is measured by the client.

| | p95 at 25 requests per second | p95 at 50 | target |
| --- | --- | --- | --- |
| Project board | 64 ms | **131 ms** | 80 ms |
| My board | 55 ms | **88 ms** | 80 ms |
| Card | 17 ms | 30 ms | 30 ms |
| List | 15 ms | 25 ms | 30 ms |
| Writes | up to 13 ms | up to 20 ms | 60 ms |
| Search | 76 ms | **163 ms** | 150 ms |

No request failed. At 25 per second every target is met, at 50 the boards and the search miss theirs on this machine. Repeat on the server: `make bench`.

## Scenarios

| | Status | Evidence and what is missing |
| --- | --- | --- |
| T01 | PASS | compose from an empty machine, repeated migrations, restart |
| T02 | PARTIAL | `TestT02SignIn`, `TestSignInKeepsItsState`; not with a real provider |
| T03–T09 | PASS | `TestT03`–`TestT09` in `internal/service` |
| T10 | PASS | `TestUploads`, `TestGuestsSeeOnlyPublicThings` |
| T11 | PASS | `TestT11CloseAndReopen` |
| T12 | PARTIAL | return to the form and similar reports are covered; the path from a phone through a real sign-in is not |
| T13–T17, T19 | PASS | `TestT13T14Triage`, `TestT15Hide`, `TestT16Plan`, `TestT17PersonalOrder`, `TestT19Anchors` |
| T18, T20, T21 | PASS | browser scenario: groups, undo, keyboard, 360 px |
| T22 | PARTIAL | key I and saving in the browser; not on two devices |
| T23–T25 | PASS | `TestT23T24Ideas`, `TestT25Reminders` |
| T26–T29 | PASS | `TestT26T57Search`, `TestT27Notifications`, `TestT28Events`, `TestT29Replay` |
| T30 | PARTIAL | `TestT30T32Agent`, `TestOAuth` with the official Go SDK; not with Claude Code or Codex on another machine |
| T31–T34 | PASS | `TestT31TokenLimits`, `TestT31Registry`, `TestT30T32Agent`, `TestT33ClaimNext`, `TestT34Confirmations` |
| T35 | PASS | `TestT35Uploads`, `TestHTML`, `TestFormsNeedTheirToken` |
| T36 | PARTIAL | the table above; browser timings on a small set were not recorded |
| T37 | PARTIAL | database stopped: writes refused, `readyz` 503, recovery; a broken file volume was not tried |
| T38 | PARTIAL | restored on the same machine; not on another host, RPO and RTO not measured there |
| T39 | PARTIAL | migrations both ways; there is no older released version to update from |
| T40–T43, T45 | PASS | `TestT41Limits`, `TestT42T43Hierarchy`, `TestT45Release`, `TestT40Columns` |
| T44 | PARTIAL | templates, filters and collections are covered; a weekly summary was not received as a real letter |
| T46 | PASS | `TestT46Stdio` |
| T47 | NOT RUN | the two-hour run; only the short load above |
| T48 | NOT RUN | full restore plus the whole scenario on another host |
| T49 | PARTIAL | the client builds and passes alone; `go get` through `go.akarpov.ru` needs the published repository |
| T50 | PARTIAL | `TestT50Identities`; `auth.akarpov.ru` does not exist yet |
| T51–T54 | PASS | `TestContract`, `TestT52Resolve`, `TestT53Checklist`, `TestT54Links` |
| T55 | PASS | `TestT55Quarantine`; by the later decision of the owner the agent starts after a separate permission, not after leaving quarantine |
| T56 | PASS | browser: line of insertion, Esc, drop outside, phone |
| T57–T59 | PASS | `TestT26T57Search`, `TestT58Scenario`, `TestT59PriorityAndEstimate` |
| T60, T61 | PARTIAL | `TestT60T61Login` against a stand-in, the real CLI 0.180.0 starts in its container; nobody signed in with a real account |
| T62–T65 | PARTIAL | `TestT63T64PublicCode` checks the pipeline with prepared answers; the quality of real answers is unknown |
| T66–T69 | PASS | `TestT66Analysis`, `TestT67PrivateCode`, `TestT67PrivatePass`, `TestT68Failures`, `TestT23T24Ideas`, with prepared answers |
| T70 | PARTIAL | `promtool` accepts the rules, metrics exist; no live Prometheus and Grafana |
| T71, T72 | PARTIAL | `TestT71T72Git`, `TestWebhooksOfBothHosts` with recorded formats; no delivery from a real host |
| T73–T75 | PARTIAL | `TestT73T75Mail`, `TestT73T74Mail` against test servers; no real mailbox |
| T76 | NOT RUN | needs all real services at once |
| T77–T79 | PASS | `TestT42T43Hierarchy`, `TestT78T79StoryProgress` |
| T80 | PARTIAL | `TestPlanAndChat` with prepared answers |

## Added after the specification

| | Status | Evidence |
| --- | --- | --- |
| Memory: entries, search, replacing, undo, proposals | PASS | `TestMemoryLife`, `TestProposedMemory`, browser |
| Memory learns only from the team and only with an exact quote | PASS | `TestLearningReadsOnlyTheTeam`, `TestLearnJob` |
| The agent looks through code, commits and issues in steps | PARTIAL | `TestAgentWalksThroughCode`, `TestCodeStaysInsideItsFolders`; not with real Codex and a real repository |
| Closed code and decisions do not slip into public issues | PASS | `TestPublicDraftSeesOnlyOpenMemory`, `TestChatUsesAndKeepsDecisions`; a paraphrase is not detected, only copies and citations |
| Reports of other people wait for permission | PASS | `TestAgentWaitsForPermission`, browser |
| Steps of the agent are visible live | PASS | browser, about 0.2 s after the step is stored |
| Copy for an agent | PASS | browser, `TestMemoryLife` |
| Browser notifications | PARTIAL | `TestBrowserReadsTheMessage` decrypts a message the way a browser does; no delivery through Google, Mozilla or Apple |

## First things to check on the server

1. Sign in with GitHub, then grant the administrator (T02).
2. Connect Codex and press "Test connection" (T60).
3. One real report from start to finish: analysis, code, commit with the key, closing (T62–T65, T71, T76).
4. A restore on another machine (T38, T48).
5. `make bench` on the server.
