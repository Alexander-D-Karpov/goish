-- schema_migrations stays, the migration tool writes to it right after this file.
do $$
declare name text;
begin
  for name in select tablename from pg_tables where schemaname = 'public' and tablename <> 'schema_migrations' loop
    execute format('drop table %I cascade', name);
  end loop;
  for name in select p.oid::regprocedure::text from pg_proc p where p.pronamespace = 'public'::regnamespace and not exists (select 1 from pg_depend d where d.objid = p.oid and d.deptype = 'e') loop
    execute 'drop function if exists ' || name || ' cascade';
  end loop;
  drop sequence if exists outbox_seq;
end $$;
