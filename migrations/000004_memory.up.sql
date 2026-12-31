create table memories (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  kind text not null check (kind in ('decision', 'constraint', 'convention', 'fact')),
  state text not null default 'active' check (state in ('proposed', 'active', 'replaced', 'forgotten')),
  title text not null,
  body text not null default '',
  reason text not null default '',
  pinned boolean not null default false,
  open boolean not null default false,
  source text not null default 'human',
  quote text not null default '',
  issue_id uuid references issues on delete set null,
  comment_id uuid references comments on delete set null,
  author_id uuid references users,
  replaces uuid references memories on delete set null,
  decided_at timestamptz not null default now(),
  version bigint not null default 1,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  search tsvector generated always as (
    setweight(to_tsvector('russian', title), 'A') || setweight(to_tsvector('english', title), 'A') || setweight(to_tsvector('simple', translate(title, './:_\()', '       ')), 'A') ||
    setweight(to_tsvector('russian', body || ' ' || reason), 'B') || setweight(to_tsvector('english', body || ' ' || reason), 'B') || setweight(to_tsvector('simple', translate(body || ' ' || reason, './:_\()', '       ')), 'C')
  ) stored
);
create index memories_project on memories (project_id, state, decided_at desc);
create index memories_replaces on memories (replaces) where replaces is not null;
create index memories_text on memories using gin (search);

create table memory_revisions (
  id bigserial primary key,
  memory_id uuid not null references memories on delete cascade,
  action text not null,
  actor_id uuid references users,
  source text not null default 'human',
  client text not null default '',
  before jsonb,
  created_at timestamptz not null default now()
);
create index memory_revisions_memory on memory_revisions (memory_id, id desc);

create table memory_uses (
  memory_id uuid not null references memories on delete cascade,
  issue_id uuid not null references issues on delete cascade,
  created_at timestamptz not null default now(),
  primary key (memory_id, issue_id)
);
create index memory_uses_issue on memory_uses (issue_id);

create table agent_runs (
  id uuid primary key default gen_random_uuid(),
  kind text not null check (kind in ('analysis', 'chat', 'plan', 'memory')),
  state text not null default 'running' check (state in ('running', 'done', 'failed')),
  project_id uuid references projects,
  user_id uuid references users on delete cascade,
  issue_id uuid references issues on delete cascade,
  subject uuid,
  title text not null default '',
  model text not null default '',
  error text not null default '',
  items integer not null default 0,
  saved integer not null default 0,
  tokens_in integer not null default 0,
  tokens_out integer not null default 0,
  started_at timestamptz not null default now(),
  finished_at timestamptz
);
create index agent_runs_day on agent_runs (started_at desc);
create index agent_runs_project on agent_runs (project_id, started_at desc);
create index agent_runs_issue on agent_runs (issue_id, started_at desc) where issue_id is not null;
create index agent_runs_subject on agent_runs (subject) where subject is not null;

create table agent_steps (
  id bigserial primary key,
  run_id uuid not null references agent_runs on delete cascade,
  tool text not null,
  target text not null default '',
  note text not null default '',
  found integer not null default 0,
  private boolean not null default false,
  state text not null default 'running' check (state in ('running', 'done', 'failed')),
  started_at timestamptz not null default now(),
  finished_at timestamptz
);
create index agent_steps_run on agent_steps (run_id, id);

create table memory_marks (
  project_id uuid primary key references projects,
  read_at timestamptz not null,
  read_id text not null default ''
);

alter table analysis_policies add column rules text not null default '';
alter table analysis_policies add column memory text not null default 'auto' check (memory in ('off', 'suggest', 'auto'));
alter table chat_messages add column memories jsonb not null default '[]';
alter table issues drop constraint issues_analysis_state_check;
alter table issues add constraint issues_analysis_state_check check (analysis_state in ('needs_approval', 'queued', 'running', 'ready', 'needs_review', 'retry_wait', 'paused', 'failed', 'skipped'));
