package model

import (
	"context"
	"time"
)

// PlayEvent is one playback of a song, from start to when the user moved on.
type PlayEvent struct {
	ID          string    `db:"id"`
	UserID      string    `db:"user_id"`
	MediaFileID string    `db:"media_file_id"`
	StartedAt   time.Time `db:"started_at"`
	PlayedMs    int64     `db:"played_ms"`
	Completed   bool      `db:"completed"`
	Skipped     bool      `db:"skipped"`
	Client      string    `db:"client"`
}

type PlayStatsKind string

const (
	PlayStatsDisliked      PlayStatsKind = "disliked"
	PlayStatsRepeated      PlayStatsKind = "repeated"
	PlayStatsNeverFinished PlayStatsKind = "neverFinished"
	PlayStatsSkipped       PlayStatsKind = "skipped"
)

var PlayStatsKinds = []PlayStatsKind{PlayStatsDisliked, PlayStatsRepeated, PlayStatsNeverFinished, PlayStatsSkipped}

type PlayStatsFilter struct {
	From, To time.Time // Zero means no limit
	// UTCOffset places the listening hours and days in the user's time zone
	UTCOffset time.Duration
	// A song is disliked when it was skipped at least this often...
	DislikeMinSkips int
	// ...and in at least this percentage of its plays
	DislikeSkipPercent int
	RepeatMinPlays     int
}

type SongPlayStats struct {
	MediaFileID  string    `db:"media_file_id" json:"songId"`
	Plays        int64     `db:"plays" json:"plays"`
	Completions  int64     `db:"completions" json:"completions"`
	Skips        int64     `db:"skips" json:"skips"`
	PlayedMs     int64     `db:"played_ms" json:"playedMs"`
	LastPlayedAt time.Time `db:"last_played_at" json:"lastPlayedAt"`
}

type PlayTotals struct {
	Plays       int64 `db:"plays" json:"plays"`
	Completions int64 `db:"completions" json:"completions"`
	Skips       int64 `db:"skips" json:"skips"`
	PlayedMs    int64 `db:"played_ms" json:"playedMs"`
	Songs       int64 `db:"songs" json:"songs"`
}

// PlayBucket is the listening in one day, hour of the day, or by one artist.
type PlayBucket struct {
	Key      string `db:"key" json:"key"`
	Plays    int64  `db:"plays" json:"plays"`
	PlayedMs int64  `db:"played_ms" json:"playedMs"`
}

type PlaySummary struct {
	PlayTotals
	ByDay      []PlayBucket            `json:"byDay"`
	ByHour     []PlayBucket            `json:"byHour"`
	TopArtists []PlayBucket            `json:"topArtists"`
	Counts     map[PlayStatsKind]int64 `json:"counts"`
}

// PlayEventRepository only reads and writes the events of the logged-in user.
type PlayEventRepository interface {
	// Record returns false when the event was already recorded
	Record(ctx context.Context, e *PlayEvent) (bool, error)
	Summary(ctx context.Context, filter PlayStatsFilter) (*PlaySummary, error)
	SongStats(ctx context.Context, kind PlayStatsKind, filter PlayStatsFilter, offset, limit int) ([]SongPlayStats, error)
}
