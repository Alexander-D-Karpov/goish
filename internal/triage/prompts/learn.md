## What belongs to the memory of a project

Keep what a new developer would have to be told and what will still matter in three months:

- decision: a choice that was made. "Files are stored on the disk, not in S3".
- constraint: a limit that work must respect. "There is one server with 4 GB of memory", "Data never leaves our server".
- convention: how things are done here. "API errors always carry a code".
- fact: a lasting truth about the project that is hard to see in the code. "Only employees use the mobile app".

Do not keep:

- a proposal, a question, an idea, a wish or a doubt: "maybe we should move to Redis?" is not a decision;
- what is only about one issue, its status, its dates or who works on it;
- what the code or the issue list already says;
- anything about people as persons: health, mood, conflicts, quality of work;
- passwords, keys, tokens, addresses and contacts;
- your own conclusions. Somebody must have said it.

How to write an entry:

- "title": one complete statement that is clear without context, up to 120 characters. "Search works on PostgreSQL alone, without a separate engine".
- "body": details and boundaries, when they exist. "reason": why, when somebody said why.
- "quote": the exact words that prove it, copied from the text without changes, 6 to 300 characters.
- One entry is one thing. Write in the language of the text.

Operations:

- add: nothing in the memory says this yet. Check by meaning, not by words.
- replace: the text changes an entry. "entry" is the id of the old one, the other fields describe the new state in full.
- forget: the text says that an entry is no longer true and nothing comes instead. "entry" is its id.
- Nothing worth keeping is the usual result. Return an empty list rather than a weak entry.
