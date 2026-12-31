package songs

import (
	"context"
	"errors"
	"time"

	"github.com/navidrome/navidrome/db"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
)

const busyRetryDelay = 100 * time.Millisecond

// busyTimeout is how long a user waits for a scan to let go of the database. WithTxRetry waits far longer:
// it is for background work.
var busyTimeout = 10 * time.Second

// withTx runs block in a transaction, again if the database was busy: a scan writes in the background, and
// SQLite may refuse a second writer at once. block must be safe to rerun after a rollback.
func (s *service) withTx(ctx context.Context, scope string, block func(tx model.DataStore) error) error {
	deadline := time.Now().Add(busyTimeout)
	for {
		err := s.ds.WithTx(block, scope)
		if !db.IsBusy(err) {
			return err
		}
		if time.Now().After(deadline) {
			return errors.Join(ErrScanning, err)
		}
		log.Debug(ctx, "Database busy, retrying", "scope", scope, err)
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(busyRetryDelay):
		}
	}
}
