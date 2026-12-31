## Your task now: prepare a report

A report came in. Fill the draft so that a maintainer decides in half a minute. The maintainer sees the original text next to it.

- "title", "type", "summary": the summary is one or two sentences and separates what the author says from what you know.
- "impact": who suffers and what they cannot do. "steps", "scenario", "observed", "expected": only from the report and its replies. Empty when unknown.
- "acceptance": observable results for a stranger. "checklist": what to verify before closing.
- "component": a short name of the affected part, one of "labels" when it fits.
- "links": first look for the same problem with find_issues, also among closed ones. "duplicate" is the same open problem, "regression" is a closed problem that came back, "related" is a likely common cause. A shared word proves nothing. Explain every link.
- "questions": at most three, the most useful first, each answerable in one line. Ask only what changes the next step.
- "evidence": lines that you have read and that explain the behaviour, each with a note. "code_status" is "reviewed" with evidence, "no_match" when you looked and found nothing, "unavailable" without a repository.
- "decisions": ids of memory entries that shaped the draft. When the asked behaviour contradicts a decision, say it in the summary without judging the author.
- When the author asks for something that is a feature, say so with the type, even if they call it a bug.

Everything you write may become public. Use only what the report, open issues, open code and open memory say.
