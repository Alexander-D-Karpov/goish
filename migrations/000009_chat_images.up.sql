create table chat_images (
 message_id uuid not null references chat_messages on delete cascade,
 position smallint not null check(position between 0 and 4),
 mime text not null check(mime in ('image/png','image/jpeg','image/webp')),
 data bytea not null,
 primary key(message_id,position)
);
