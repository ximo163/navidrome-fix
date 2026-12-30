package model

import (
	"context"
	"time"
)

// TrashItem is a song whose file was moved to the trash folder. Its media_file row stays, marked as
// missing, so stars, playlists and play history survive until the item is purged.
type TrashItem struct {
	ID          string `db:"id" json:"id"`
	MediaFileID string `db:"media_file_id" json:"songId"`
	LibraryID   int    `db:"library_id" json:"libraryId"`
	Path        string `db:"path" json:"-"` // Relative to the trash folder
	// OriginalPath is relative to the library. The song's own path is changed while it is in the trash,
	// so the scanner does not mistake a new file with the same name for it
	OriginalPath string    `db:"original_path" json:"originalPath"`
	DeletedBy    string    `db:"deleted_by" json:"-"`
	DeletedAt    time.Time `db:"deleted_at" json:"deletedAt"`
}

type TrashItems []TrashItem

type TrashRepository interface {
	Add(ctx context.Context, item *TrashItem) error
	Get(ctx context.Context, id string) (*TrashItem, error)
	// GetAll returns the items of these libraries, newest first. A nil libraryIDs means every library.
	GetAll(ctx context.Context, libraryIDs []int) (TrashItems, error)
	Delete(ctx context.Context, id string) error
}
