package service

import (
	"context"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Clean removes expired service rows and returns storage keys that may leave the disk.
func (s *Service) Clean(ctx context.Context) ([]string, error) {
	var keys []string
	err := s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		for _, purge := range []func(context.Context) error{tx.PurgeOutbox, tx.PurgeIdempotency, tx.PurgeJobs, tx.PurgeInbound, tx.DetachIdeaFiles, tx.StopLostRuns, tx.DropOldSteps} {
			if err := purge(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.PurgeIdeas(ctx); err != nil {
			return err
		}
		for _, sql := range []string{
			`delete from sessions where created_at < now() - interval '60 days' or revoked_at < now() - interval '30 days'`,
			`delete from oauth_sessions where expires_at < now() - interval '1 day'`,
			`delete from confirmations where created_at < now() - interval '30 days'`,
			`delete from mail_confirmations where expires_at < now()`,
			`delete from quarantine where state <> 'held' and decided_at < now() - interval '30 days'`,
			`delete from git_deliveries where received_at < now() - interval '30 days'`,
			`delete from reminders where due_on < now() - interval '400 days'`,
			`delete from notifications where created_at < now() - interval '180 days'`,
		} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}
		stale, err := tx.StaleUploads(ctx)
		if err != nil {
			return err
		}
		for _, f := range stale {
			if err := tx.Queries.DeleteFile(ctx, f.ID); err != nil {
				return err
			}
		}
		old, err := tx.PurgeableFiles(ctx)
		if err != nil {
			return err
		}
		for _, f := range old {
			shared, err := one[struct{ N int64 }](ctx, tx.Tx, `select count(*) as n from files where storage_key = $1 and purged_at is null and id <> $2`, f.StorageKey, f.ID)
			if err != nil {
				return err
			}
			if shared.N == 0 {
				keys = append(keys, storageKeys(f)...)
			}
			if err := tx.MarkPurged(ctx, f.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return keys, err
}

func storageKeys(f db.File) []string {
	if f.PreviewKey != nil {
		return []string{f.StorageKey, *f.PreviewKey}
	}
	return []string{f.StorageKey}
}
