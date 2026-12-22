package obsidian

import (
	"context"
	"database/sql"
	"time"
)

// Sync mirrors once immediately, then re-exports whenever PRAGMA data_version
// reports a commit from another connection or when the earliest future
// valid_until among the last rendered memories has passed. Runs until ctx is
// cancelled.
//
// data_version is per-connection, so db must be pinned to a single pooled
// connection (SetMaxOpenConns(1) — memory.OpenDB does this) for polls to
// compare against a stable baseline.
func Sync(ctx context.Context, ex *Exporter, db *sql.DB, vaultDir, projectFilter string, interval time.Duration) error {
	last, err := dataVersion(ctx, db)
	if err != nil {
		return err
	}
	// The initial export takes the same failure path as a tick export: log
	// and keep looping. Returning here would kill auto-sync permanently on a
	// transient startup blip (vault volume not yet mounted, busy disk), and
	// silently — the tick loop is what logs. A failed attempt resets last to
	// -1, a value data_version never takes, so the very next tick sees a
	// difference and retries without needing another commit.
	nextExpiry, err := ex.Export(ctx, vaultDir, projectFilter)
	if err != nil {
		ex.Logger.Warn("obsidian sync: initial export failed, will retry next tick", "error", err)
		last = -1
		nextExpiry = time.Time{}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			v, err := dataVersion(ctx, db)
			if err != nil {
				ex.Logger.Warn("obsidian sync: data_version poll failed", "error", err)
				continue
			}
			expired := !nextExpiry.IsZero() && !time.Now().Before(nextExpiry)
			if v == last && !expired {
				continue
			}
			next, err := ex.Export(ctx, vaultDir, projectFilter)
			if err != nil {
				// Baseline stays put: the version delta persists, so the
				// next tick retries without needing another commit. The
				// expiry boundary stays put too, so the next tick retries it.
				ex.Logger.Warn("obsidian sync: export failed, will retry next tick", "error", err)
				continue
			}
			last = v
			nextExpiry = next
		}
	}
}

func dataVersion(ctx context.Context, db *sql.DB) (int64, error) {
	var v int64
	err := db.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v)
	return v, err
}
