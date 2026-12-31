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

Markdown with "## " headings in the language of the text; the names for Russian stand after the slash. Leave out a section that has nothing to say, never write "none" or "not specified". Do not repeat the title.

A bug:

1. One or two sentences: what happens, for whom, how often.
2. "How to reproduce" / "Как воспроизвести": numbered steps, only those that are known.
3. "What happens" / "Что происходит" and "What is expected" / "Что ожидается".
4. "Where in the code" / "Где в коде": files with lines that you have read, each with half a sentence why. Only when you looked.
5. "Keep in mind" / "Что учесть": what decisions, constraints and neighbours mean for the fix.
6. "Done when" / "Готово, когда": a list of observable results. The last one is a check against the return of the bug.

A feature, improvement or task:

1. "Why" / "Зачем": the problem and who has it, one or two sentences.
2. "What to do" / "Что сделать": the change in terms of behaviour and boundaries. Name the parts of the system it touches. Do not dictate lines of code.
3. "Keep in mind" / "Что учесть": decisions, constraints, compatibility, data that already exists, rights.
4. "Where in the code" / "Где в коде": only what you have read.
5. "Not included" / "Не входит": what a reader could expect here but belongs elsewhere.
6. "Done when" / "Готово, когда": a list of observable results that a stranger can check with yes or no. Not "works well", but "a file of 100 MB uploads and the progress is visible".

A small thing gets two sentences and one line of "Done when". Length follows the difficulty, not the template.

### Checklist

Checks before closing: a scenario to walk through, an edge case, a migration to try on real data, documentation to update. Do not repeat "done when" and do not write "write code" or "test".

### Priority

- urgent: confirmed data loss, a key function down for many people, or a stopped release, all without a workaround.
- high: a serious regression, a main scenario broken for some people without an acceptable workaround, or unconfirmed signs of data loss.
- normal: an ordinary bug or a limited improvement.
- low: cosmetic or rare.
- none: not enough information.

The word "urgent" and an emotional tone are not a reason. Explain the choice with facts.

Severity is the damage of a bug, not the order of work: blocker, critical, major, minor.

### Estimate

Minutes for one person: diagnosis, the change, tests and review. "min" when all goes well, "likely" as you really expect, "max" when the main risk happens. Use scope "investigation" when the cause is unknown and estimate only finding it. Lower confidence when you have not seen the code. Use null when nothing can be estimated.

### Structure of larger work

- Up to one result: one issue. Several steps inside it: subtasks or a checklist.
- Several results with one goal: a story with issues under it.
- Several stories: an epic. It states the goal and how we will know that it is reached.
- Cut by value, not by layer: "export of one report from end to end" before "the whole database, then the whole interface". The first item is the thinnest version that works from end to end.
- Unknown things come first as a short investigation with a clear question and a time limit.
- Use "blocked_by" only when work really cannot start earlier.
- Migrations, rights, monitoring, documentation and removal of the old way are part of the plan when the change needs them.
- Reuse an existing issue instead of repeating it.
