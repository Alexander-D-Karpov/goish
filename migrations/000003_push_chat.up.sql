create table push_subscriptions (
  endpoint text primary key,
  user_id uuid not null references users on delete cascade,
  p256dh text not null,
  auth text not null,
  agent text not null default '',
  created_at timestamptz not null default now()
);
create index push_user on push_subscriptions (user_id);
alter table users add column push_kinds text[] not null default '{assigned,mention,question,reply,report,decision,due,reminder,unblocked}';
alter table users add column can_chat boolean not null default false;
alter table users add column avatar_url text not null default '';

create table chat_threads (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references users on delete cascade,
  title text not null default '',
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);
create index chat_threads_user on chat_threads (user_id, updated_at desc);

create table chat_messages (
  id uuid primary key default gen_random_uuid(),
  thread_id uuid not null references chat_threads on delete cascade,
  role text not null check (role in ('user', 'codex')),
  text text not null default '',
  actions jsonb not null default '[]',
  state text not null default 'done' check (state in ('waiting', 'done', 'failed')),
  error text not null default '',
  tokens_in integer not null default 0,
  tokens_out integer not null default 0,
  created_at timestamptz not null default now()
);
create index chat_messages_thread on chat_messages (thread_id, created_at);

create table plans (
  issue_id uuid primary key references issues on delete cascade,
  user_id uuid not null references users on delete cascade,
  hint text not null default '',
  state text not null default 'queued' check (state in ('queued', 'ready', 'failed')),
  error text not null default '',
  result jsonb,
  created_at timestamptz not null default now()
);
