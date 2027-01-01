package persistence

import (
	"context"
	"fmt"

	. "github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/utils/slice"
)

type playEventRepository struct {
	sqlRepository
}

func newPlayEventRepository(db DBTX) model.PlayEventRepository {
	return &playEventRepository{newRepository[model.PlayEvent](db, "play_event", tableConfig{})}
}

func (r *playEventRepository) Record(ctx context.Context, e *model.PlayEvent) (bool, error) {
	e.UserID = loggedUser(ctx).ID
	n, err := r.executeSQL(ctx, Insert(r.tableName).Model(e).Suffix("on conflict do nothing"))
	return n > 0, err
}

// selectEvents selects the user's events of songs that they can still play.
func (r *playEventRepository) selectEvents(ctx context.Context, filter model.PlayStatsFilter) SelectBuilder {
	sel := Select().From(r.tableName).
		Join("media_file on media_file.id = play_event.media_file_id").
		Where(Eq{"play_event.user_id": loggedUser(ctx).ID, "media_file.missing": false})
	if !filter.From.IsZero() {
		sel = sel.Where(GtOrEq{"play_event.started_at": filter.From})
	}
	if !filter.To.IsZero() {
		sel = sel.Where(Lt{"play_event.started_at": filter.To})
	}
	return r.applyLibraryFilter(ctx, sel, "media_file")
}

const (
	eventPlays       SQL = "count(*)"
	eventCompletions SQL = "coalesce(sum(play_event.completed), 0)"
	eventSkips       SQL = "coalesce(sum(play_event.skipped), 0)"
	eventPlayedMs    SQL = "coalesce(sum(play_event.played_ms), 0)"
)

func (r *playEventRepository) selectSongStats(ctx context.Context, kind model.PlayStatsKind, filter model.PlayStatsFilter) (SelectBuilder, error) {
	sel := r.selectEvents(ctx, filter).
		Columns("play_event.media_file_id", eventPlays+" as plays", eventCompletions+" as completions",
			eventSkips+" as skips", eventPlayedMs+" as played_ms", "max(play_event.started_at) as last_played_at").
		GroupBy("play_event.media_file_id")

	switch kind {
	case model.PlayStatsRepeated:
		sel = sel.Having(Expr(eventCompletions+" >= ?", filter.RepeatMinPlays)).OrderBy("completions desc", "plays desc")
	case model.PlayStatsNeverFinished:
		sel = sel.Having(Expr(eventCompletions + " = 0")).OrderBy("plays desc")
	case model.PlayStatsSkipped:
		sel = sel.Having(Expr(eventSkips+" > 0")).OrderBy("skips desc", "plays desc")
	default:
		return sel, fmt.Errorf("%w: unknown statistics %q", model.ErrValidation, kind)
	}
	return sel.OrderBy("last_played_at desc", "play_event.media_file_id"), nil
}

func (r *playEventRepository) SongStats(ctx context.Context, kind model.PlayStatsKind, filter model.PlayStatsFilter, offset, limit int) ([]model.SongPlayStats, error) {
	sel, err := r.selectSongStats(ctx, kind, filter)
	if err != nil {
		return nil, err
	}
	return r.queryAll[[]model.SongPlayStats](ctx, sel.Offset(uint64(offset)).Limit(uint64(limit)))
}

func (r *playEventRepository) History(ctx context.Context) (*model.PlayHistory, error) {
	sel := r.selectEvents(ctx, model.PlayStatsFilter{})
	events, err := r.queryAll[[]model.PlayEvent](ctx, sel.
		Columns("play_event.media_file_id", "play_event.started_at", "play_event.played_ms", "play_event.completed", "play_event.skipped").
		OrderBy("play_event.started_at", "play_event.id"))
	if err != nil {
		return nil, fmt.Errorf("loading play events: %w", err)
	}
	songs, err := r.queryAll[[]model.PlayedSong](ctx, sel.
		LeftJoin("annotation on annotation.item_id = media_file.id and annotation.item_type = 'media_file' and annotation.user_id = play_event.user_id").
		Columns("play_event.media_file_id", "media_file.duration", "coalesce(annotation.play_count, 0) as play_count",
			"coalesce(annotation.starred, false) as starred", "coalesce(annotation.rating, 0) as rating").
		GroupBy("play_event.media_file_id"))
	if err != nil {
		return nil, fmt.Errorf("loading played songs: %w", err)
	}
	return &model.PlayHistory{
		Events: events,
		Songs:  slice.ToMap(songs, func(s model.PlayedSong) (string, model.PlayedSong) { return s.MediaFileID, s }),
	}, nil
}

const maxTopArtists = 10

func (r *playEventRepository) Summary(ctx context.Context, filter model.PlayStatsFilter) (*model.PlaySummary, error) {
	totals, err := r.queryOne[model.PlayTotals](ctx, r.selectEvents(ctx, filter).
		Columns(eventPlays+" as plays", eventCompletions+" as completions", eventSkips+" as skips",
			eventPlayedMs+" as played_ms", "count(distinct play_event.media_file_id) as songs"))
	if err != nil {
		return nil, fmt.Errorf("adding up play events: %w", err)
	}
	res := &model.PlaySummary{PlayTotals: totals, Counts: map[model.PlayStatsKind]int64{}}

	offsetSecs := int64(filter.UTCOffset.Seconds())
	if res.ByDay, err = r.buckets(ctx, filter, Expr("strftime('%Y-%m-%d', play_event.started_at / 1000 + ?, 'unixepoch')", offsetSecs)); err != nil {
		return nil, fmt.Errorf("adding up play events by day: %w", err)
	}
	if res.ByHour, err = r.buckets(ctx, filter, Expr("strftime('%H', play_event.started_at / 1000 + ?, 'unixepoch')", offsetSecs)); err != nil {
		return nil, fmt.Errorf("adding up play events by hour: %w", err)
	}
	res.TopArtists, err = r.queryAll[[]model.PlayBucket](ctx, r.selectEvents(ctx, filter).
		Columns("media_file.artist as key", eventPlays+" as plays", eventPlayedMs+" as played_ms").
		GroupBy("media_file.artist").OrderBy("played_ms desc", "key").Limit(maxTopArtists))
	if err != nil {
		return nil, fmt.Errorf("adding up play events by artist: %w", err)
	}

	for _, kind := range model.PlayStatsKinds {
		sel, err := r.selectSongStats(ctx, kind, filter)
		if err != nil {
			return nil, err
		}
		if res.Counts[kind], err = r.queryValue[int64](ctx, Expr("select count(*) from (?)", sel)); err != nil {
			return nil, fmt.Errorf("counting %s songs: %w", kind, err)
		}
	}
	return res, nil
}

func (r *playEventRepository) buckets(ctx context.Context, filter model.PlayStatsFilter, key ExprBuilder) ([]model.PlayBucket, error) {
	keySQL, args, err := key.ToSQL()
	if err != nil {
		return nil, err
	}
	return r.queryAll[[]model.PlayBucket](ctx, r.selectEvents(ctx, filter).
		ColumnExpr(keySQL+" as key", args...).
		Columns(eventPlays+" as plays", eventPlayedMs+" as played_ms").
		GroupBy("key").OrderBy("key"))
}
