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

// scrobbleAfterMs is when a long song counts as played, if that is before half its length, as in ReportPlayback.
const scrobbleAfterMs = 240_000

// CountsAsPlay reports whether the event also adds to the regular play count.
func (e PlayEvent) CountsAsPlay(durationMs int64) bool {
	return e.PlayedMs >= min(durationMs/2, scrobbleAfterMs)
}

// PlayedSong is what the server knows about a song in the history, apart from its events.
type PlayedSong struct {
	MediaFileID string  `db:"media_file_id"`
	Duration    float64 `db:"duration"`
	PlayCount   int     `db:"play_count"`
	Starred     bool    `db:"starred"`
	Rating      int     `db:"rating"`
}

func (s PlayedSong) DurationMs() int64 {
	return int64(s.Duration * 1000)
}

// PlayHistory is everything a user played, from the first event on.
type PlayHistory struct {
	Events []PlayEvent           // Oldest first, without ID, UserID and Client
	Songs  map[string]PlayedSong // By MediaFileID
}

type PlayStatsKind string

const (
	PlayStatsRepeated      PlayStatsKind = "repeated"
	PlayStatsNeverFinished PlayStatsKind = "neverFinished"
	PlayStatsSkipped       PlayStatsKind = "skipped"
)

var PlayStatsKinds = []PlayStatsKind{PlayStatsRepeated, PlayStatsNeverFinished, PlayStatsSkipped}

type PlayStatsFilter struct {
	From, To time.Time // Zero means no limit
	// UTCOffset places the listening hours and days in the user's time zone
	UTCOffset      time.Duration
	RepeatMinPlays int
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
	// History returns what the user played, except for songs that they can no longer play
	History(ctx context.Context) (*PlayHistory, error)
	Summary(ctx context.Context, filter PlayStatsFilter) (*PlaySummary, error)
	SongStats(ctx context.Context, kind PlayStatsKind, filter PlayStatsFilter, offset, limit int) ([]SongPlayStats, error)
}
