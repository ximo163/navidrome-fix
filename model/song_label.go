package model

import "context"

// SongLabel is a personal label a user puts on songs. Unlike Tag, it is not read from the files.
type SongLabel struct {
	Name      string `db:"name" json:"name"`
	SongCount int64  `db:"song_count" json:"songCount"`
}

type SongLabels []SongLabel

// SongLabelRepository only reads and writes the labels of the logged-in user.
type SongLabelRepository interface {
	GetAll(ctx context.Context) (SongLabels, error)
	GetSongs(ctx context.Context, name string, options ...QueryOptions) (MediaFiles, error)
	GetForSong(ctx context.Context, mediaFileID string) ([]string, error)
	Add(ctx context.Context, name string, mediaFileIDs ...string) error
	Remove(ctx context.Context, name string, mediaFileIDs ...string) error
	// Rename merges the labels if newName is already in use
	Rename(ctx context.Context, name, newName string) error
	Delete(ctx context.Context, name string) error
}
