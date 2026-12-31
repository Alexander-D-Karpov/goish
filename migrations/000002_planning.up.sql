create table releases (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  name text not null check (char_length(name) between 1 and 100),
  goal text not null default '',
  description text not null default '',
  notes text not null default '',
  planned_on date,
  released_at timestamptz,
  state text not null default 'planned' check (state in ('planned', 'active', 'released', 'cancelled')),
  position integer not null default 0,
  version bigint not null default 1,
  created_at timestamptz not null default now(),
  unique (project_id, id)
);
create unique index releases_name on releases (project_id, lower(name));
alter table issues add foreign key (project_id, release_id) references releases (project_id, id);
create index issues_release on issues (release_id) where release_id is not null;

create table release_items (
  release_id uuid not null references releases on delete cascade,
  issue_id uuid not null references issues,
  title text not null,
  type text not null,
  primary key (release_id, issue_id)
);

create table story_criteria (
  id uuid primary key default gen_random_uuid(),
  issue_id uuid not null references issues on delete cascade,
  text text not null check (char_length(text) between 1 and 500),
  result text not null default 'pending' check (result in ('pending', 'pass', 'fail')),
  checked_by uuid references users,
  checked_at timestamptz,
  position integer not null,
  version bigint not null default 1
);
create index story_criteria_issue on story_criteria (issue_id, position);

create table epic_details (
  issue_id uuid primary key references issues on delete cascade,
  goal text not null default '',
  scope text not null default '',
  done_when text not null default '',
  starts_on date,
  ends_on date
);

create table saved_views (
  id uuid primary key default gen_random_uuid(),
  owner_id uuid not null references users on delete cascade,
  project_id uuid references projects,
  name text not null check (char_length(name) between 1 and 100),
  query text not null,
  version bigint not null default 1,
  created_at timestamptz not null default now()
);

create table issue_commits (
  repository_id uuid not null references repositories on delete cascade,
  sha text not null,
  issue_id uuid not null references issues on delete cascade,
  title text not null,
  author text not null default '',
  committed_at timestamptz not null,
  primary key (issue_id, sha, repository_id)
);
create index issue_commits_issue on issue_commits (issue_id, committed_at desc);

create table pulls (
  repository_id uuid not null references repositories on delete cascade,
  number integer not null,
  title text not null,
  url text not null,
  state text not null check (state in ('open', 'draft', 'merged', 'closed')),
  author text not null default '',
  branch text not null default '',
  checks text not null default '' check (checks in ('', 'pending', 'success', 'failure')),
  updated_at timestamptz not null default now(),
  primary key (repository_id, number)
);

create table pull_issues (
  repository_id uuid not null,
  number integer not null,
  issue_id uuid not null references issues on delete cascade,
  primary key (repository_id, number, issue_id),
  foreign key (repository_id, number) references pulls on delete cascade
);
create index pull_issues_issue on pull_issues (issue_id);

create table git_events (
  id bigserial primary key,
  repository_id uuid not null references repositories on delete cascade,
  project_id uuid not null references projects,
  kind text not null,
  title text not null,
  url text not null default '',
  actor text not null default '',
  issue_id uuid references issues on delete cascade,
  created_at timestamptz not null default now()
);
create index git_events_project on git_events (project_id, id desc);

create table git_deliveries (
  repository_id uuid not null references repositories on delete cascade,
  delivery text not null,
  received_at timestamptz not null default now(),
  primary key (repository_id, delivery)
);

create table mail_routes (
  project_id uuid primary key references projects,
  address text not null unique,
  accept_reports boolean not null default false,
  accept_replies boolean not null default false,
  send boolean not null default false,
  version bigint not null default 1
);

create table mail_confirmations (
  token_hash bytea primary key,
  user_id uuid not null references users on delete cascade,
  email text not null,
  expires_at timestamptz not null
);

create table mail_threads (
  token_hash bytea primary key,
  user_id uuid not null references users on delete cascade,
  issue_id uuid not null references issues on delete cascade,
  message_id text not null unique,
  created_at timestamptz not null default now()
);

create table mail_deliveries (
  event_id bigint not null,
  user_id uuid not null references users on delete cascade,
  state text not null default 'sending' check (state in ('sending', 'sent', 'unknown', 'failed', 'skipped')),
  message_id text not null default '',
  error text not null default '',
  updated_at timestamptz not null default now(),
  primary key (event_id, user_id)
);

create table mail_cursors (
  mailbox text primary key,
  uid_validity bigint not null,
  uid bigint not null
);

create table inbound_messages (
  id uuid primary key default gen_random_uuid(),
  dedup bytea not null unique,
  sender text not null,
  user_id uuid references users on delete cascade,
  project_id uuid references projects,
  issue_id uuid references issues,
  text text not null default '',
  state text not null check (state in ('posted', 'draft', 'held', 'ignored')),
  reason text not null default '',
  expires_at timestamptz,
  created_at timestamptz not null default now()
);
