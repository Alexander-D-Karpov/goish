drop table inbound_messages, mail_cursors, mail_deliveries, mail_threads, mail_confirmations, mail_routes, git_deliveries, git_events, pull_issues, pulls, issue_commits, saved_views, epic_details, story_criteria, release_items;
drop index issues_release;
alter table issues drop constraint issues_project_id_release_id_fkey;
drop table releases;
