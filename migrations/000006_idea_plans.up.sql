-- The version remains positive even if a private idea is later purged.
alter table chat_threads
 add column idea_id uuid references ideas(id) on delete set null,
 add column idea_version bigint not null default 0,
 add unique (idea_id, idea_version);
alter table projects add column logo_credit text not null default '';
