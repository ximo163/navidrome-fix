package model

import (
	"context"
	"time"
)

// SongUpload records who uploaded a file. MediaFileID is empty until a scan imports the file.
type SongUpload struct {
	ID          string    `db:"id" json:"id"`
	MediaFileID string    `db:"media_file_id" json:"songId,omitempty"`
	UserID      string    `db:"user_id" json:"-"`
	LibraryID   int       `db:"library_id" json:"libraryId"`
	Path        string    `db:"path" json:"path"`
	SHA256      string    `db:"sha256" json:"sha256"`
	Size        int64     `db:"size" json:"size"`
	Error       string    `db:"error" json:"error,omitempty"`
	CreatedAt   time.Time `db:"created_at" json:"createdAt"`
}

type SongUploads []SongUpload

type SongUploadRepository interface {
	Add(ctx context.Context, u *SongUpload) error
	Get(ctx context.Context, id string) (*SongUpload, error)
	// GetForUser returns the user's uploads, newest first
	GetForUser(ctx context.Context, userID string, offset, limit int) (SongUploads, error)
	// FindPending returns the uploads with this content that no scan has imported yet
	FindPending(ctx context.Context, sha256 string) (SongUploads, error)
	SetResult(ctx context.Context, id, mediaFileID, errMsg string) error
	IsUploader(ctx context.Context, userID, mediaFileID string) (bool, error)
}
