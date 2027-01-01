# The agent

## What it does

| Work | When | Result |
| --- | --- | --- |
| Analysis | a report of the project team, or any report after a maintainer presses "Let the agent look" | title, type, description, priority, estimate, checks, similar issues, a note about code |
| Chat | you write in "Codex → Chat" | issues, epics, comments, answers with sources, new decisions |
| Plan | "Break down with Codex" in an epic, story or issue | a tree that you edit before anything is created |
| Memory | 90 seconds after the team wrote something | decisions, constraints, conventions and facts |

**Each chat has its own queue.** You can send follow-ups while Codex works. They survive a page reload. Codex sees only the conversation up to the current prompt. After a reply or a failure the next message starts automatically. This also applies when refining a plan from an idea.

**Reports of other people wait.** The agent starts by itself only when the author runs the project: the owner, a maintainer or an administrator. Everybody else's text waits in the inbox under "Needs permission". New text from the author after your permission needs a new one.

## How it looks around

Codex answers with JSON that has three fields: `note` is one sentence for you, `look` lists what it wants to see, `answer` is the result. goish carries out the requests and asks again, at most 8 rounds with 5 requests each.

| Request | Gives |
| --- | --- |
| `web_fetch` | HTTP status and public text or discovery metadata from a configured HTTPS host |
| `web_search` | up to four public HTTPS sources for a technical query when enabled |
| `recall` | entries of the memory |
| `find_issues`, `read_issue` | issues with discussion, commits and links |
| `list_files`, `search_code`, `read_file` | the newest revision of the branch |
| `commits`, `read_commit` | history and changes |

All of them only read. They work inside the projects of the task and with the rights of one person: a guest for text that everybody will see, the owner for the private note, you in the chat. The code comes as an archive of one commit, stays in memory and is never written to disk or run.

Every step is stored and shown at once: under the message in the chat, in the issue, and for all projects in "Codex → What the agent does". Steps in a private repository are visible only to people who may read it.

### What it never sees

- files with names like `.env`, `*.pem`, `*secret*`, `*token*`, `*password*`, `vendor/`, `node_modules/`, builds;
- lines that look like a key or a password, they are replaced with a mark;
- folders outside "Folders" in the project settings;
- ideas, personal plans, mail addresses, other projects.

## The memory

"Project → Memory" shows everything the agent knows, in four columns or over time. The search there orders entries exactly as the agent gets them, so you can check what it will recall.

- An entry comes from people of the project only: comments, issues, results and the chat. A stranger's words never count, whatever they say.
- Each automatic entry must quote the text word for word. goish compares the quote with the source and drops the entry when it does not match. Anything that looks like a secret is dropped too.
- A new decision replaces the old one, the old one stays in the history. Every change can be taken back.
- "Asks before it remembers" in the settings puts new entries under "To approve".
- Pinned entries are always at hand, up to 20.
- Issues show the decisions behind them, entries show the issues made with them.

**Public projects.** Text prepared for everybody uses only entries marked "Allow in public issues" and those that came from public comments. When the chat relies on a closed entry or closed code in a public project, the issue waits for your click instead of being created at once.

"Read the whole history" starts from the first issue. It costs tokens and respects the daily limits.

## Prompts

They are plain Markdown in [internal/triage/prompts](../internal/triage/prompts):

| File | Purpose |
| --- | --- |
| `base.md` | whom to trust, how to work in steps, how to write |
| `tools.md` | what can be looked up |
| `memory.md` | how to use decisions |
| `tasks.md` | what a good issue looks like, sections by type, priority, estimates, how to split work |
| `triage.md`, `note.md`, `plan.md`, `chat.md` | the task at hand |
| `lessons.md`, `learn.md` | what belongs to the memory |

"Rules for the agent" in the project settings add to them: names, labels, what to always check. The shape of answers is in [api/schemas](../api/schemas), goish checks every answer again and asks once more when it is broken.

## Limits

Each project has runs and tokens per day, the whole server has its own. One run stops looking around after 400,000 tokens. When a limit is reached, work waits for the next day, nothing is lost. Tokens of every run are on the activity page and in the metrics `goish_codex_*`.

Text of issues and pieces of code go to OpenAI. Leave the agent off in projects whose data must stay on your server.

## Revising a prepared issue

A maintainer who can edit the issue can answer any subset of the questions or send a correction in the Codex panel. The request uses the current description and the exact revision of the questions. On public projects the editor must confirm that the answers may appear in the issue. The private request is visible only to editors with permission to run the agent. Automatic revisions keep the previous text in the issue history. A concurrent edit invalidates a pending rewrite.

Set `GOISH_DEFAULT_ASSIGNEE` to a login to preselect a project member on new work and accepted reports. Use `-` at creation to leave an issue unassigned or clear it later. Administrators are exempt from the daily run count. Token budgets still apply.

## Planning an idea

Use **Plan with Codex** to turn a private idea into a proposal. Codex chooses projects, drafts titles and completion criteria, and can split a larger outcome into an epic with child tasks. It receives the title and notes. Files stay in the idea. Clarify the plan in chat and review the latest proposal before you create the issues. Publication to an open project requires explicit confirmation. The server checks access and the idea version again and creates the entire plan in one transaction.
