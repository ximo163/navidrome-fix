package persistence

import (
	"context"
	"slices"
	"time"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
)

type songVerdictRepository struct {
	sqlRepository
}

func newSongVerdictRepository(db DBTX) model.SongVerdictRepository {
	return &songVerdictRepository{newRepository[model.SongVerdict](db, "song_verdict", tableConfig{})}
}

func (r *songVerdictRepository) GetAll(ctx context.Context) (model.SongVerdicts, error) {
	sel := Select("song_verdict.*").From(r.tableName).
		Join("media_file on media_file.id = song_verdict.media_file_id").
		Where(Eq{"song_verdict.user_id": loggedUser(ctx).ID, "media_file.missing": false}).
		OrderBy("song_verdict.created_at desc", "song_verdict.media_file_id")
	return r.queryAll[model.SongVerdicts](ctx, r.applyLibraryFilter(ctx, sel, "media_file"))
}

func (r *songVerdictRepository) Set(ctx context.Context, verdict model.Verdict, mediaFileIDs ...string) error {
	for chunk := range slices.Chunk(mediaFileIDs, 200) {
		ins := Insert(r.tableName).Columns("user_id", "media_file_id", "verdict", "created_at")
		for _, id := range chunk {
			ins = ins.Values(loggedUser(ctx).ID, id, verdict, time.Now())
		}
		_, err := r.executeSQL(ctx, ins.Suffix("on conflict(user_id, media_file_id) do update set"+
			" verdict = excluded.verdict, created_at = excluded.created_at"))
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *songVerdictRepository) Delete(ctx context.Context, mediaFileIDs ...string) error {
	for chunk := range slices.Chunk(mediaFileIDs, 200) {
		if err := r.delete(ctx, Eq{"user_id": loggedUser(ctx).ID, "media_file_id": chunk}); err != nil {
			return err
		}
	}
	return nil
}
