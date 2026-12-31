create extension if not exists pg_trgm;

create table users (
  id uuid primary key default gen_random_uuid(),
  login text not null,
  name text not null,
  email text,
  email_verified boolean not null default false,
  tz text not null default 'UTC',
  lang text not null default '',
  theme text not null default 'system',
  shortcuts boolean not null default true,
  is_admin boolean not null default false,
  can_create boolean not null default false,
  muted_kinds text[] not null default '{}',
  mail_kinds text[] not null default '{}',
  digest boolean not null default false,
  blocked_at timestamptz,
  created_at timestamptz not null default now()
);
create index users_login on users (lower(login));

create table identities (
  provider text not null,
  subject text not null,
  user_id uuid not null references users on delete cascade,
  login text not null,
  created_at timestamptz not null default now(),
  last_used_at timestamptz not null default now(),
  primary key (provider, subject)
);
create index identities_user on identities (user_id);

create table sessions (
  id uuid primary key default gen_random_uuid(),
  token_hash bytea not null unique,
  csrf text not null,
  user_id uuid not null references users on delete cascade,
  agent text not null default '',
  created_at timestamptz not null default now(),
  last_seen_at timestamptz not null default now(),
  auth_at timestamptz not null default now(),
  revoked_at timestamptz
);
create index sessions_user on sessions (user_id) where revoked_at is null;

create table projects (
  id uuid primary key default gen_random_uuid(),
  key text not null unique check (key ~ '^[A-Z][A-Z0-9]{1,11}$'),
  name text not null check (char_length(name) between 1 and 100),
  description text not null default '' check (char_length(description) <= 10000),
  hue text not null default 'blue',
  visibility text not null default 'private' check (visibility in ('private', 'public')),
  public_reports boolean not null default false,
  public_comments boolean not null default false,
  security_contact text not null default '',
  tz text not null default 'UTC',
  template text not null default 'development-v1',
  pull_opened_status uuid,
  pull_merged_status uuid,
  owner_id uuid not null references users,
  transfer_to uuid references users,
  next_number integer not null default 0,
  version bigint not null default 1,
  archived_at timestamptz,
  created_at timestamptz not null default now()
);

create table members (
  project_id uuid not null references projects,
  user_id uuid not null references users on delete cascade,
  role text not null check (role in ('reporter', 'member', 'maintainer')),
  created_at timestamptz not null default now(),
  primary key (project_id, user_id)
);
create index members_user on members (user_id);

create table project_bans (
  project_id uuid not null references projects,
  user_id uuid not null references users on delete cascade,
  reason text not null,
  created_at timestamptz not null default now(),
  primary key (project_id, user_id)
);

create table invitations (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  role text not null check (role in ('reporter', 'member', 'maintainer')),
  secret_hash bytea not null unique,
  user_id uuid references users,
  provider text not null default '',
  subject text not null default '',
  created_by uuid not null references users,
  expires_at timestamptz not null,
  used_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz not null default now(),
  check (user_id is not null or (provider <> '' and subject <> ''))
);

create table project_statuses (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  name text not null,
  grp text not null check (grp in ('backlog', 'todo', 'in_progress', 'review', 'testing', 'done')),
  hue text not null default 'gray',
  position integer not null,
  is_default boolean not null default false,
  wip_limit integer check (wip_limit > 0),
  wip_mode text not null default 'off' check (wip_mode in ('off', 'warn', 'block')),
  version bigint not null default 1,
  unique (project_id, id)
);
create unique index statuses_name on project_statuses (project_id, lower(name));
create unique index statuses_default on project_statuses (project_id, grp) where is_default;

create table labels (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  name text not null,
  hue text not null default 'gray',
  unique (project_id, id)
);
create unique index labels_name on labels (project_id, lower(name));

create table report_templates (
  project_id uuid not null references projects,
  kind text not null check (kind in ('bug', 'feature', 'improvement')),
  version integer not null default 1,
  fields jsonb not null,
  primary key (project_id, kind)
);

create table issues (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  number integer not null check (number > 0),
  type text not null check (type in ('task', 'bug', 'feature', 'improvement', 'epic', 'story', 'subtask')),
  type_guess boolean not null default false,
  title text not null check (char_length(title) between 1 and 200),
  body text not null default '',
  source_text text not null default '',
  report jsonb,
  intake text not null default 'accepted' check (intake in ('pending', 'accepted', 'rejected')),
  needs_reply boolean not null default false,
  replied_at timestamptz,
  risk boolean not null default false,
  status_id uuid,
  resolution text check (resolution in ('completed', 'fixed', 'duplicate', 'declined', 'cannot_reproduce')),
  resolution_note text not null default '',
  duplicate_of uuid references issues,
  priority text not null default 'none' check (priority in ('urgent', 'high', 'normal', 'low', 'none')),
  severity text check (severity in ('minor', 'major', 'critical', 'blocker')),
  est_scope text check (est_scope in ('delivery', 'investigation')),
  est_min integer,
  est_likely integer,
  est_max integer,
  est_confidence text check (est_confidence in ('low', 'medium', 'high')),
  est_reason text not null default '',
  author_id uuid not null references users,
  assignee_id uuid references users,
  due_on date,
  rank bigint not null default 0,
  parent_id uuid,
  release_id uuid,
  version bigint not null default 1,
  channel text not null default 'web',
  analysis_state text not null default 'skipped' check (analysis_state in ('queued', 'running', 'ready', 'needs_review', 'retry_wait', 'paused', 'failed', 'skipped')),
  hidden_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  last_activity_at timestamptz not null default now(),
  closed_at timestamptz,
  search tsvector generated always as (
    setweight(to_tsvector('russian', title), 'A') || setweight(to_tsvector('english', title), 'A') || setweight(to_tsvector('simple', title), 'A') ||
    setweight(to_tsvector('russian', left(body, 60000)), 'B') || setweight(to_tsvector('english', left(body, 60000)), 'B') || setweight(to_tsvector('simple', left(source_text, 60000)), 'C') ||
    setweight(to_tsvector('simple', translate(title || ' ' || left(body, 60000), './:_\()', '       ')), 'C')
  ) stored,
  unique (project_id, number),
  unique (project_id, id),
  foreign key (project_id, status_id) references project_statuses (project_id, id),
  foreign key (project_id, parent_id) references issues (project_id, id),
  check ((intake = 'pending') = (status_id is null)),
  check ((resolution is null) = (closed_at is null)),
  check ((resolution = 'duplicate') = (duplicate_of is not null) or resolution is null),
  check ((est_min is null) = (est_likely is null) and (est_min is null) = (est_max is null)),
  check (est_min is null or (est_min > 0 and est_min <= est_likely and est_likely <= est_max))
);
create index issues_board on issues (project_id, status_id, rank, id) include (est_likely, closed_at) where hidden_at is null and intake = 'accepted';
create index issues_place on issues (status_id, rank, id);
create index issues_mine on issues (assignee_id) where hidden_at is null;
create index issues_inbox on issues (project_id, created_at) where intake = 'pending' and hidden_at is null;
create index issues_due on issues (due_on) where closed_at is null and due_on is not null;
create index issues_recent on issues (project_id, updated_at desc, id) where hidden_at is null;
create index issues_author on issues (author_id, created_at desc);
create index issues_number on issues (number);
create index issues_parent on issues (project_id, parent_id) where parent_id is not null;
create index issues_text on issues using gin (search);
create index issues_title on issues using gin (title gin_trgm_ops);
create index issues_active on issues (last_activity_at desc, id desc) where hidden_at is null;

create table issue_labels (
  project_id uuid not null,
  issue_id uuid not null,
  label_id uuid not null,
  primary key (issue_id, label_id),
  foreign key (project_id, issue_id) references issues (project_id, id) on delete cascade,
  foreign key (project_id, label_id) references labels (project_id, id) on delete cascade
);
create index issue_labels_label on issue_labels (label_id);

create table field_provenance (
  issue_id uuid not null references issues on delete cascade,
  field text not null,
  source text not null check (source in ('human', 'api', 'mcp', 'codex')),
  locked boolean not null default false,
  reason text not null default '',
  previous text not null default '',
  user_id uuid references users,
  updated_at timestamptz not null default now(),
  primary key (issue_id, field)
);

create table comments (
  id uuid primary key default gen_random_uuid(),
  issue_id uuid not null references issues on delete cascade,
  author_id uuid not null references users,
  body text not null,
  kind text not null default 'comment' check (kind in ('comment', 'question')),
  client text not null default '',
  version bigint not null default 1,
  hidden_at timestamptz,
  created_at timestamptz not null default now(),
  edited_at timestamptz,
  search tsvector generated always as (to_tsvector('russian', left(body, 16000)) || to_tsvector('english', left(body, 16000)) || to_tsvector('simple', left(body, 16000)) || to_tsvector('simple', translate(left(body, 16000), './:_\()', '       '))) stored
);
create index comments_issue on comments (issue_id, created_at);
create index comments_text on comments using gin (search);

create table text_revisions (
  id bigserial primary key,
  issue_id uuid references issues on delete cascade,
  comment_id uuid references comments on delete cascade,
  editor_id uuid references users,
  title text not null default '',
  body text not null,
  created_at timestamptz not null default now()
);
create index text_revisions_issue on text_revisions (issue_id);

create table activity (
  id bigserial primary key,
  issue_id uuid references issues on delete cascade,
  project_id uuid references projects,
  actor_id uuid references users,
  source text not null,
  client text not null default '',
  kind text not null,
  data jsonb not null default '{}',
  created_at timestamptz not null default now()
);
create index activity_issue on activity (issue_id, id desc);
create index activity_project on activity (project_id, id desc);

create table issue_links (
  id uuid primary key default gen_random_uuid(),
  kind text not null check (kind in ('related', 'blocks')),
  from_id uuid not null references issues on delete cascade,
  to_id uuid not null references issues on delete cascade,
  source text not null default 'human',
  reason text not null default '',
  created_by uuid references users,
  created_at timestamptz not null default now(),
  check (from_id <> to_id),
  unique (kind, from_id, to_id)
);
create index issue_links_to on issue_links (to_id, kind);

create table mentions (
  source_issue uuid not null references issues on delete cascade,
  comment_id uuid references comments on delete cascade,
  target_issue uuid not null references issues on delete cascade
);
create unique index mentions_one on mentions (source_issue, coalesce(comment_id, '00000000-0000-0000-0000-000000000000'), target_issue);
create index mentions_target on mentions (target_issue);

create table checklist_items (
  id uuid primary key default gen_random_uuid(),
  issue_id uuid not null references issues on delete cascade,
  text text not null check (char_length(text) between 1 and 500),
  position bigint not null,
  done boolean not null default false,
  done_by uuid references users,
  done_at timestamptz,
  child_id uuid references issues,
  source text not null default 'human',
  author_id uuid references users,
  version bigint not null default 1,
  deleted_at timestamptz,
  created_at timestamptz not null default now(),
  search tsvector generated always as (to_tsvector('russian', text) || to_tsvector('english', text) || to_tsvector('simple', text)) stored
);
create index checklist_issue on checklist_items (issue_id, position) where deleted_at is null;
create index checklist_text on checklist_items using gin (search);

create table plan_items (
  user_id uuid not null references users on delete cascade,
  issue_id uuid not null references issues on delete cascade,
  created_at timestamptz not null default now(),
  primary key (user_id, issue_id)
);

create table personal_ranks (
  user_id uuid not null references users on delete cascade,
  grp text not null,
  issue_id uuid not null references issues on delete cascade,
  rank bigint not null,
  primary key (user_id, issue_id)
);

create table personal_versions (
  user_id uuid primary key references users on delete cascade,
  version bigint not null default 1
);

create table board_projects (
  user_id uuid not null references users on delete cascade,
  project_id uuid not null references projects on delete cascade,
  primary key (user_id, project_id)
);

create table favorites (
  user_id uuid not null references users on delete cascade,
  kind text not null check (kind in ('project', 'issue')),
  target_id uuid not null,
  created_at timestamptz not null default now(),
  primary key (user_id, kind, target_id)
);

create table subscriptions (
  user_id uuid not null references users on delete cascade,
  issue_id uuid not null references issues on delete cascade,
  muted boolean not null default false,
  primary key (issue_id, user_id)
);

create table ideas (
  id uuid primary key default gen_random_uuid(),
  owner_id uuid not null references users on delete cascade,
  project_id uuid references projects,
  title text not null check (char_length(title) between 1 and 200),
  body text not null default '',
  links text[] not null default '{}',
  tags text[] not null default '{}',
  state text not null default 'new' check (state in ('new', 'considering', 'later', 'done', 'archived')),
  collection text not null default '',
  value integer check (value between 1 and 5),
  effort integer check (effort between 1 and 5),
  merged_into uuid references ideas,
  pinned boolean not null default false,
  remind_on date,
  reminded_on date,
  version bigint not null default 1,
  deleted_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  search tsvector generated always as (to_tsvector('russian', title || ' ' || left(body, 60000)) || to_tsvector('english', title || ' ' || left(body, 60000)) || to_tsvector('simple', title || ' ' || left(body, 60000))) stored
);
create index ideas_owner on ideas (owner_id, pinned desc, created_at desc) where deleted_at is null;
create index ideas_text on ideas using gin (search);

create table idea_conversions (
  idea_id uuid primary key references ideas on delete cascade,
  kind text not null,
  issue_id uuid references issues,
  project_id uuid references projects,
  created_at timestamptz not null default now()
);

create table files (
  id uuid primary key default gen_random_uuid(),
  owner_id uuid not null references users,
  name text not null,
  mime text not null,
  size bigint not null,
  sha256 bytea not null,
  storage_key text not null,
  preview_key text,
  issue_id uuid references issues,
  comment_id uuid references comments,
  idea_id uuid references ideas,
  created_at timestamptz not null default now(),
  deleted_at timestamptz,
  purged_at timestamptz,
  check (num_nonnulls(issue_id, comment_id, idea_id) <= 1)
);
create index files_issue on files (issue_id) where deleted_at is null;
create index files_comment on files (comment_id) where deleted_at is null;
create index files_idea on files (idea_id) where deleted_at is null;

create table notifications (
  id bigserial primary key,
  user_id uuid not null references users on delete cascade,
  event_id bigint not null,
  kind text not null,
  issue_id uuid references issues on delete cascade,
  idea_id uuid references ideas on delete cascade,
  actor_id uuid references users,
  data jsonb not null default '{}',
  read_at timestamptz,
  created_at timestamptz not null default now(),
  unique (user_id, event_id)
);
create index notifications_unread on notifications (user_id, id desc) where read_at is null;

create table reminders (
  user_id uuid not null references users on delete cascade,
  kind text not null,
  target_id uuid not null,
  due_on date not null,
  primary key (user_id, kind, target_id, due_on)
);

create table api_tokens (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references users on delete cascade,
  name text not null,
  kind text not null check (kind in ('api', 'mcp')),
  description text not null default '',
  scopes text[] not null,
  all_projects boolean not null default false,
  projects uuid[] not null default '{}',
  project_scopes jsonb not null default '{}',
  networks text[] not null default '{}',
  secret_hash bytea not null unique,
  expires_at timestamptz not null,
  last_used_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz not null default now()
);
create index api_tokens_user on api_tokens (user_id);

create table oauth_clients (
  id text primary key,
  name text not null,
  redirect_uris text[] not null,
  created_at timestamptz not null default now()
);

create table oauth_grants (
  id text primary key,
  user_id uuid not null references users on delete cascade,
  client_id text not null references oauth_clients on delete cascade,
  scopes text[] not null,
  projects uuid[] not null,
  expires_at timestamptz not null,
  last_used_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz not null default now()
);

create table oauth_sessions (
  kind text not null check (kind in ('code', 'access', 'refresh', 'pkce')),
  signature text not null,
  request_id text not null,
  data jsonb not null,
  active boolean not null default true,
  expires_at timestamptz not null,
  primary key (kind, signature)
);
create index oauth_sessions_request on oauth_sessions (request_id);

create table confirmations (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references users on delete cascade,
  client text not null,
  operation text not null,
  params jsonb not null,
  preview jsonb not null,
  expires_at timestamptz not null,
  confirmed_at timestamptz,
  used_at timestamptz,
  result jsonb,
  created_at timestamptz not null default now()
);

create table outbox (
  id bigserial primary key,
  seq bigint unique,
  kind text not null,
  project_id uuid references projects,
  user_id uuid references users on delete cascade,
  issue_id uuid references issues on delete cascade,
  idea_id uuid references ideas on delete cascade,
  actor_id uuid references users on delete set null,
  version bigint not null default 0,
  data jsonb not null default '{}',
  created_at timestamptz not null default now(),
  delivered_at timestamptz,
  attempts integer not null default 0,
  next_try_at timestamptz not null default now(),
  last_error text not null default ''
);
create index outbox_unsequenced on outbox (id) where seq is null;
create index outbox_ready on outbox (next_try_at, id) where delivered_at is null;
create sequence outbox_seq;

create table jobs (
  id bigserial primary key,
  kind text not null,
  key text not null,
  payload jsonb not null default '{}',
  state text not null default 'ready' check (state in ('ready', 'running', 'done', 'failed')),
  run_at timestamptz not null default now(),
  attempts integer not null default 0,
  max_attempts integer not null default 5,
  locked_until timestamptz,
  last_error text not null default '',
  created_at timestamptz not null default now(),
  finished_at timestamptz
);
create unique index jobs_key on jobs (kind, key) where state in ('ready', 'running');
create index jobs_ready on jobs (run_at) where state = 'ready';

create table idempotency_keys (
  subject text not null,
  key uuid not null,
  operation text not null,
  fingerprint bytea not null,
  project_id uuid,
  response jsonb,
  created_at timestamptz not null default now(),
  primary key (subject, key)
);

create table audit_log (
  id bigserial primary key,
  actor_id uuid,
  client text not null default '',
  action text not null,
  object text not null default '',
  project_id uuid,
  data jsonb not null default '{}',
  request_id text not null default '',
  created_at timestamptz not null default now()
);

create table quarantine (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  user_id uuid not null references users on delete cascade,
  text text not null,
  payload jsonb not null default '{}',
  channel text not null,
  reason text not null,
  state text not null default 'held' check (state in ('held', 'approved', 'rejected')),
  issue_id uuid references issues,
  decided_by uuid references users,
  decided_at timestamptz,
  created_at timestamptz not null default now()
);
create index quarantine_held on quarantine (project_id, created_at) where state = 'held';

create table complaints (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  issue_id uuid not null references issues on delete cascade,
  comment_id uuid references comments on delete cascade,
  reporter_id uuid not null references users on delete cascade,
  reason text not null,
  resolved_at timestamptz,
  created_at timestamptz not null default now()
);

create table instance_settings (
  key text primary key,
  value jsonb not null,
  updated_at timestamptz not null default now()
);

create table analysis_policies (
  project_id uuid primary key references projects,
  mode text not null default 'off' check (mode in ('off', 'suggest', 'auto')),
  read_code boolean not null default false,
  read_projects boolean not null default false,
  ask_author boolean not null default false,
  branch text not null default '',
  directories text[] not null default '{}',
  daily_runs integer not null default 60,
  daily_tokens integer not null default 2000000,
  version bigint not null default 1
);

create table analyses (
  id uuid primary key default gen_random_uuid(),
  issue_id uuid not null references issues on delete cascade,
  project_id uuid not null references projects,
  revision integer not null,
  source_hash bytea not null,
  generation bigint not null default 0,
  sha text not null default '',
  state text not null default 'queued',
  error text not null default '',
  result jsonb,
  private_note jsonb,
  applied text[] not null default '{}',
  tokens_in integer not null default 0,
  tokens_out integer not null default 0,
  created_at timestamptz not null default now(),
  started_at timestamptz,
  finished_at timestamptz,
  unique (issue_id, revision)
);
create index analyses_day on analyses (project_id, started_at);

create table dismissed_links (
  issue_id uuid not null references issues on delete cascade,
  target_id uuid not null references issues on delete cascade,
  relation text not null,
  primary key (issue_id, target_id, relation)
);

create table repositories (
  id uuid primary key default gen_random_uuid(),
  project_id uuid not null references projects,
  provider text not null check (provider in ('gitea', 'github')),
  owner text not null,
  name text not null,
  remote_id bigint not null default 0,
  private boolean not null default true,
  branch text not null default '',
  is_main boolean not null default false,
  audience uuid[] not null default '{}',
  hook_secret bytea,
  history_gap boolean not null default false,
  last_event text not null default '',
  last_event_at timestamptz,
  version bigint not null default 1,
  created_at timestamptz not null default now()
);
create unique index repositories_one on repositories (project_id, provider, lower(owner), lower(name));
create unique index repositories_main on repositories (project_id) where is_main;

create function visible_projects(viewer uuid, scope uuid[]) returns setof uuid language sql stable as $$
  select p.id from projects p
  where (scope is null or p.id = any (scope))
    and (p.visibility = 'public' or p.owner_id = viewer
      or exists (select 1 from members m where m.project_id = p.id and m.user_id = viewer))
$$;

create function wake() returns trigger language plpgsql as $$
begin
  perform pg_notify(tg_argv[0], '');
  return null;
end
$$;
create trigger outbox_wake after insert on outbox for each statement execute function wake('goish_outbox');
create trigger jobs_wake after insert on jobs for each statement execute function wake('goish_jobs');
