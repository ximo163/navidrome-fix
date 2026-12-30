package persistence

import (
	"context"
	"time"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/id"
)

type songUploadRepository struct {
	sqlRepository
}

func newSongUploadRepository(db DBTX) model.SongUploadRepository {
	return &songUploadRepository{newRepository[model.SongUpload](db, "song_upload", tableConfig{})}
}

func (r *songUploadRepository) selectUploads(ctx context.Context) SelectBuilder {
	return r.newSelect(ctx).Columns("id", "coalesce(media_file_id, '') as media_file_id",
		"user_id", "library_id", "path", "sha256", "size", "error", "created_at")
}

func (r *songUploadRepository) Add(ctx context.Context, u *model.SongUpload) error {
	u.ID = id.NewRandom()
	u.CreatedAt = time.Now()
	_, err := r.executeSQL(ctx, Insert(r.tableName).SetMap(map[SQL]any{
		"id":            u.ID,
		"media_file_id": nullIfEmpty(u.MediaFileID),
		"user_id":       u.UserID,
		"library_id":    u.LibraryID,
		"path":          u.Path,
		"sha256":        u.SHA256,
		"size":          u.Size,
		"created_at":    u.CreatedAt,
	}))
	return err
}

func (r *songUploadRepository) Get(ctx context.Context, id string) (*model.SongUpload, error) {
	u, err := r.queryOne[model.SongUpload](ctx, r.selectUploads(ctx).Where(Eq{"id": id}))
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *songUploadRepository) GetForUser(ctx context.Context, userID string, offset, limit int) (model.SongUploads, error) {
	return r.queryAll[model.SongUploads](ctx, r.selectUploads(ctx).Where(Eq{"user_id": userID}).
		OrderBy("created_at desc", "id").Offset(uint64(offset)).Limit(uint64(limit)))
}

func (r *songUploadRepository) FindPending(ctx context.Context, sha256 string) (model.SongUploads, error) {
	return r.queryAll[model.SongUploads](ctx, r.selectUploads(ctx).
		Where(Eq{"sha256": sha256, "media_file_id": nil, "error": ""}))
}

func (r *songUploadRepository) SetResult(ctx context.Context, id, mediaFileID, errMsg string) error {
	_, err := r.executeSQL(ctx, Update(r.tableName).
		Set("media_file_id", nullIfEmpty(mediaFileID)).
		Set("error", errMsg).
		Where(Eq{"id": id}))
	return err
}

func (r *songUploadRepository) IsUploader(ctx context.Context, userID, mediaFileID string) (bool, error) {
	return r.exists(ctx, Eq{"user_id": userID, "media_file_id": mediaFileID})
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
