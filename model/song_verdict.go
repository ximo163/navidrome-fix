package model

import (
	"context"
	"time"
)

// Verdict is what a user decided about a song that they skip.
type Verdict string

const (
	VerdictDisliked Verdict = "disliked"
	// VerdictTired means the user likes the song, but heard it too often lately
	VerdictTired Verdict = "tired"
	// VerdictKept means the user likes the song, whatever the skips suggest
	VerdictKept Verdict = "kept"
)

func (v Verdict) IsValid() bool {
	return v == VerdictDisliked || v == VerdictTired || v == VerdictKept
}

type SongVerdict struct {
	UserID      string    `db:"user_id"`
	MediaFileID string    `db:"media_file_id"`
	Verdict     Verdict   `db:"verdict"`
	CreatedAt   time.Time `db:"created_at"`
}

type SongVerdicts []SongVerdict

// SongVerdictRepository only reads and writes the verdicts of the logged-in user.
type SongVerdictRepository interface {
	// GetAll returns the verdicts on songs that can be played, newest first
	GetAll(ctx context.Context) (SongVerdicts, error)
	// Set replaces any earlier verdict on the songs
	Set(ctx context.Context, verdict Verdict, mediaFileIDs ...string) error
	Delete(ctx context.Context, mediaFileIDs ...string) error
}
