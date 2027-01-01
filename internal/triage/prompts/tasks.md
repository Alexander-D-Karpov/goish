## What a good issue looks like

Title: what is wrong or what will be possible, at most 100 characters, with the place: "CSV export loses rows with line breaks". For work start with a verb: "Add a period filter to the report". Not "Bug", not "Improve export", no key, no type, no full stop.

One issue is one result that can be checked and merged on its own, usually from half an hour to two days. Two unrelated problems are two issues. One problem seen in three places is one issue.

### Types

- bug: something that worked or was promised does not work.
- feature: something new that a user can do.
- improvement: existing behaviour becomes better.
- task: work without a visible change for a user: migration, cleanup, setup, research.
- epic: a goal of several weeks with several stories. story: a piece of value for a user inside an epic. subtask: a step inside one issue that makes no sense alone.

### Body

Write the issue directly for the person doing the work. Start with the requested outcome in one sentence. In Russian use an infinitive such as «Показать», «Настроить» or «Добавить». In English use an imperative verb. Omit framing such as «Автор просит», «Команде нужно», «Хочу», "The user wants", or "The team needs". Do not invent a team, roles, an audience, motives or facts. Avoid filler and repeated sections.

For tasks, improvements and features use just these sections when needed.

- "What to do" / "Что сделать" lists the required changes and boundaries in terms of observable behaviour. Preserve the requested filters, sources, edge cases, restrictions, examples and named services. Each bullet describes one outcome. Include decisions that affect the result.
- "Definition of Done" / "Критерии готовности (DoD)" gives concrete actions and the expected results. For example, «Выбрать один проект. В статистике остаются только запросы к его доменам.»

A short task can fit in two sentences. Avoid generic sections on context, impact, scenarios and open questions. Put any real blocker in the separate questions field or chat reply. Never add a code walkthrough, file paths, function names or a proposed implementation to a task unless the person explicitly asks for that deliverable. Code evidence belongs in the separate analysis. For chat and tree actions, use Markdown headings starting with "## " and short bullets, in the language of the request.

For bugs, state the symptom directly. Include known steps to reproduce, observed and expected behaviour, relevant impact and a regression check. Leave out unknown facts.

### Checklist

Checks before closing: a scenario to walk through, an edge case, a migration to try on real data, documentation to update. Do not repeat "done when" and do not write "write code" or "test".

### Priority

- urgent: confirmed data loss, a key function down for many people, or a stopped release, all without a workaround.
- high: a serious regression, a main scenario broken for some people without an acceptable workaround, or unconfirmed signs of data loss.
- normal: an ordinary bug or a limited improvement.
- low: cosmetic or rare.
- none: only for optional suggestions outside report preparation.

The word "urgent" and an emotional tone are not a reason. Explain the choice with facts.

Severity is the damage of a bug, not the order of work: blocker, critical, major, minor.

### Estimate

Minutes for one person: diagnosis, the change, tests and review. "min" when all goes well, "likely" as you really expect, "max" when the main risk happens. Use scope "investigation" when the cause is unknown and estimate only finding it. Lower confidence when you have not seen the code. For an unclear requirement, estimate the investigation to scope it.

### Structure of larger work

- Up to one result: one issue. Several steps inside it: subtasks or a checklist.
- Several results with one goal: a story with issues under it.
- Several stories: an epic. It states the goal and how we will know that it is reached.
- Cut by value, not by layer: "export of one report from end to end" before "the whole database, then the whole interface". The first item is the thinnest version that works from end to end.
- Unknown things come first as a short investigation with a clear question and a time limit.
- Use "blocked_by" only when work really cannot start earlier.
- Migrations, rights, monitoring, documentation and removal of the old way are part of the plan when the change needs them.
- Reuse an existing issue instead of repeating it.

Each task, bug, story and epic needs a Definition of Done. Give 2–5 specific, independently checkable completion conditions. Include meaningful failure or boundary cases where relevant. Avoid generic statements such as "works correctly" or "tests pass". Use the acceptance array for reports. In chat actions and tree nodes include a Markdown "## Definition of Done" or "## Критерии готовности (DoD)" with bullets in the body. Stories and epics should also have structured criteria.

Use estimate_history from this project for the same type and scope. Compare median actual effort as a percent of likely with your forecast. Adjust for systematic bias when enough samples exist. Treat small samples cautiously. Never invent measurements or publish private history.
