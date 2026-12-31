package audiohash

import (
	"context"
	"time"

	"github.com/navidrome/navidrome/core/auth"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
)

// Hash returns the hash of the song's current file. It only reads the file if the stored one is outdated.
func Hash(ctx context.Context, ds model.DataStore, mf model.MediaFile) (*model.SongAudioHash, error) {
	if stored, err := ds.SongAudioHash().Get(ctx, mf.ID); err == nil && stored.IsCurrent(mf) {
		return stored, nil
	}
	s, err := SumFile(mf.AbsolutePath())
	if err != nil {
		return nil, err
	}
	h := &model.SongAudioHash{MediaFileID: mf.ID, Kind: s.Kind, MD5: s.MD5, Size: mf.Size, FileTime: mf.UpdatedAt}
	// Retried, because the scanner takes a song it cannot hash for one that is not there
	return h, ds.WithTxRetry(ctx, func(ctx context.Context, tx model.DataStore) error {
		return tx.SongAudioHash().Put(ctx, h)
	}, "store audio hash")
}

// Keep hashes the songs that users keep, until ctx is done. It looks for them every interval, instead of
// following each change, because stars, playlists and labels are changed from many places.
func Keep(ctx context.Context, ds model.DataStore, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := Update(ctx, ds); err != nil && ctx.Err() == nil {
			log.Error(ctx, "Error hashing the audio of kept songs", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Update hashes the kept songs that have no hash of their current file.
func Update(ctx context.Context, ds model.DataStore) error {
	ctx = auth.WithAdminUser(ctx, ds)
	mfs, err := ds.SongAudioHash().GetOutdated(ctx)
	if err != nil || len(mfs) == 0 {
		return err
	}
	start := time.Now()
	count := 0
	for _, mf := range mfs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := Hash(ctx, ds, mf); err != nil {
			// The next scan notices a file that is gone
			log.Debug(ctx, "Could not hash the audio of a song", "path", mf.AbsolutePath(), err)
			continue
		}
		count++
	}
	log.Info(ctx, "Hashed the audio of kept songs", "count", count, "total", len(mfs), "elapsed", time.Since(start))
	return nil
}
