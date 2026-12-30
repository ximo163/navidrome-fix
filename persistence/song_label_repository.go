package persistence

import (
	"context"
	"slices"
	"time"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
)

type songLabelRepository struct {
	sqlRepository
	mediaFile model.MediaFileRepository
}

func newSongLabelRepository(db DBTX, mediaFile model.MediaFileRepository) model.SongLabelRepository {
	return &songLabelRepository{newRepository[struct{}](db, "song_label", tableConfig{}), mediaFile}
}

func (r *songLabelRepository) GetAll(ctx context.Context) (model.SongLabels, error) {
	sel := Select("min(song_label.name) as name", "count(*) as song_count").From(r.tableName).
		Join("media_file on media_file.id = song_label.media_file_id").
		Where(Eq{"song_label.user_id": loggedUser(ctx).ID, "media_file.missing": false}).
		GroupBy("song_label.name").
		OrderBy("song_label.name")
	return r.queryAll[model.SongLabels](ctx, r.applyLibraryFilter(ctx, sel, "media_file"))
}

func (r *songLabelRepository) GetSongs(ctx context.Context, name string, options ...model.QueryOptions) (model.MediaFiles, error) {
	var opts model.QueryOptions
	if len(options) > 0 {
		opts = options[0]
	}
	opts = opts.Where(And{
		Eq{"media_file.missing": false},
		Expr("media_file.id in (select media_file_id from song_label where user_id = ? and name = ?)", loggedUser(ctx).ID, name),
	})
	return r.mediaFile.GetAll(ctx, opts)
}

func (r *songLabelRepository) GetForSong(ctx context.Context, mediaFileID string) ([]string, error) {
	return Select("name").From(r.tableName).
		Where(Eq{"user_id": loggedUser(ctx).ID, "media_file_id": mediaFileID}).
		OrderBy("name").Column[string](ctx, r.db)
}

func (r *songLabelRepository) Add(ctx context.Context, name string, mediaFileIDs ...string) error {
	for chunk := range slices.Chunk(mediaFileIDs, 200) {
		ins := Insert(r.tableName).Columns("user_id", "name", "media_file_id", "created_at")
		for _, mfID := range chunk {
			ins = ins.Values(loggedUser(ctx).ID, name, mfID, time.Now())
		}
		if _, err := r.executeSQL(ctx, ins.Suffix("on conflict do nothing")); err != nil {
			return err
		}
	}
	return nil
}

func (r *songLabelRepository) Remove(ctx context.Context, name string, mediaFileIDs ...string) error {
	for chunk := range slices.Chunk(mediaFileIDs, 200) {
		if err := r.delete(ctx, Eq{"user_id": loggedUser(ctx).ID, "name": name, "media_file_id": chunk}); err != nil {
			return err
		}
	}
	return nil
}

func (r *songLabelRepository) Rename(ctx context.Context, name, newName string) error {
	userID := loggedUser(ctx).ID
	n, err := r.executeSQL(ctx, Expr("update or replace song_label set name = ? where user_id = ? and name = ?", newName, userID, name))
	if err == nil && n == 0 {
		return model.ErrNotFound
	}
	return err
}

func (r *songLabelRepository) Delete(ctx context.Context, name string) error {
	return r.delete(ctx, Eq{"user_id": loggedUser(ctx).ID, "name": name})
}
