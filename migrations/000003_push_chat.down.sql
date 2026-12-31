drop table plans;
drop table chat_messages, chat_threads, push_subscriptions;
alter table users drop column push_kinds, drop column can_chat, drop column avatar_url;
