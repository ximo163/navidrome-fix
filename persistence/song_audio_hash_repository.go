package persistence

import (
	"context"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
)

type songAudioHashRepository struct {
	sqlRepository
	mediaFile model.MediaFileRepository
}

func newSongAudioHashRepository(db DBTX, mediaFile model.MediaFileRepository) model.SongAudioHashRepository {
	return &songAudioHashRepository{newRepository[model.SongAudioHash](db, "song_audio_hash", tableConfig{}), mediaFile}
}

func (r *songAudioHashRepository) Get(ctx context.Context, mediaFileID string) (*model.SongAudioHash, error) {
	h, err := r.queryOne[model.SongAudioHash](ctx, r.newSelect(ctx).Columns("*").Where(Eq{"media_file_id": mediaFileID}))
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (r *songAudioHashRepository) Put(ctx context.Context, h *model.SongAudioHash) error {
	_, err := r.executeSQL(ctx, Insert(r.tableName).Model(h).Suffix("on conflict(media_file_id) do update set"+
		" kind = excluded.kind, md5 = excluded.md5, size = excluded.size, file_time = excluded.file_time"))
	return err
}

// keptSongs leaves out smart playlists: they are filled from rules, not chosen by hand.
const keptSongs SQL = `media_file.id in (
	select item_id from annotation where item_type = 'media_file' and (starred or rating > 0 or play_count > 0)
	union select media_file_id from play_event
	union select media_file_id from song_verdict
	union select pt.media_file_id from playlist_tracks pt join playlist p on p.id = pt.playlist_id where coalesce(p.rules, '') = ''
	union select media_file_id from song_label
	union select media_file_id from song_upload where media_file_id is not null
	union select mf.id from media_file mf join annotation a on a.item_id = mf.album_id where a.item_type = 'album' and (a.starred or a.rating > 0)
)`

func (r *songAudioHashRepository) GetOutdated(ctx context.Context) (model.MediaFiles, error) {
	return r.mediaFile.GetAll(ctx, model.QueryOptions{Filters: And{
		Eq{"media_file.missing": false},
		Expr(keptSongs),
		Expr("not exists (select 1 from song_audio_hash h where h.media_file_id = media_file.id" +
			" and h.size = media_file.size and h.file_time = media_file.updated_at)"),
	}})
}

func (r *songAudioHashRepository) GetMissing(ctx context.Context, libraryID int) (model.SongAudioHashes, error) {
	return r.queryAll[model.SongAudioHashes](ctx, r.newSelect(ctx).Columns("song_audio_hash.*").
		Join("media_file on media_file.id = song_audio_hash.media_file_id").
		Where(And{Eq{"media_file.library_id": libraryID, "media_file.missing": true}, notInTrash()}).
		OrderBy("media_file.path"))
}

// durationTolerance is in seconds. Some formats only estimate the duration, from the size of the file.
const durationTolerance = 1

func (r *songAudioHashRepository) FindCandidates(ctx context.Context, missing model.MediaFile, hash model.SongAudioHash, newOnly bool) (model.MediaFiles, error) {
	filter := And{
		Eq{"media_file.missing": false, "media_file.suffix": missing.Suffix},
		GtOrEq{"media_file.created_at": missing.CreatedAt},
		Or{Eq{"media_file.library_id": missing.LibraryID}, betweenSharedLibraries(missing.LibraryID)},
	}
	if hash.Kind == model.AudioHashFile {
		filter = append(filter, Eq{"media_file.size": hash.Size})
	} else {
		filter = append(filter,
			GtOrEq{"media_file.duration": missing.Duration - durationTolerance},
			LtOrEq{"media_file.duration": missing.Duration + durationTolerance})
	}
	if newOnly {
		filter = append(filter, Expr("media_file.created_at >= library.last_scan_started_at"))
	}
	return r.mediaFile.GetAll(ctx, model.QueryOptions{Filters: filter})
}

var _ model.SongAudioHashRepository = (*songAudioHashRepository)(nil)
