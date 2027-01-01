package nativeapi

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/core/scrobbler"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/utils/req"
	"github.com/navidrome/navidrome/utils/slice"
)

func (api *Router) addPlayStatsRoute(r chi.Router) {
	r.Post("/playevent", api.recordPlayEvents)
	r.Get("/playstats", func(w http.ResponseWriter, r *http.Request) {
		summary, err := playSummary(r, api.ds)
		respond(w, r, summary, err)
	})
	r.Get("/playstats/songs", func(w http.ResponseWriter, r *http.Request) {
		stats, err := songPlayStats(r, api.ds)
		respond(w, r, nonNil(stats), err)
	})
	r.Get("/playstats/review", func(w http.ResponseWriter, r *http.Request) {
		entries, err := reviewEntries(r, api.ds)
		respond(w, r, nonNil(entries), err)
	})
	r.Get("/verdict", func(w http.ResponseWriter, r *http.Request) {
		entries, err := verdictEntries(r, api.ds)
		respond(w, r, nonNil(entries), err)
	})
	r.Put("/verdict", setVerdict(api.ds))
}

type playEventRequest struct {
	ID        string `json:"id"`
	SongID    string `json:"songId"`
	StartedAt int64  `json:"startedAt"` // Unix milliseconds
	PlayedMs  int64  `json:"playedMs"`  // Time that was listened to, without pauses and seeks
	Ended     bool   `json:"ended"`     // The song reached its end
	Skipped   bool   `json:"skipped"`   // The user chose another song before the end
}

// recordPlayEvents takes a batch, so clients can send what was played while they were offline.
// It skips songs that no longer exist: the client could never get rid of them otherwise.
func (api *Router) recordPlayEvents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Client string             `json:"client"`
		Events []playEventRequest `json:"events"`
	}
	if !server.DecodeJSONBody(w, r, maxRESTBody, &body) {
		return
	}
	ctx := r.Context()
	for _, e := range body.Events {
		if e.ID == "" || e.StartedAt <= 0 || e.PlayedMs < 0 {
			respondError(w, r, fmt.Errorf("%w: incomplete play event", model.ErrValidation))
			return
		}
	}
	songs, err := songsByID(ctx, api.ds, slice.Map(body.Events, func(e playEventRequest) string { return e.SongID }))
	if err != nil {
		respondError(w, r, err)
		return
	}

	client := cmp.Or(body.Client, "unknown")
	var plays []scrobbler.Submission
	for _, e := range body.Events {
		mf, ok := songs[e.SongID]
		if !ok {
			continue
		}
		durationMs := int64(mf.Duration * 1000)
		completed := e.Ended || (durationMs > 0 && e.PlayedMs*100 >= durationMs*int64(conf.Server().PlayStats.CompletedPercent))
		event := &model.PlayEvent{
			ID: e.ID, MediaFileID: mf.ID, StartedAt: time.UnixMilli(e.StartedAt), PlayedMs: e.PlayedMs,
			Completed: completed, Skipped: e.Skipped && !completed, Client: client,
		}
		isNew, err := api.ds.PlayEvent().Record(ctx, event)
		if err != nil {
			respondError(w, r, err)
			return
		}
		if isNew && event.CountsAsPlay(durationMs) {
			plays = append(plays, scrobbler.Submission{TrackID: mf.ID, Timestamp: event.StartedAt})
		}
	}
	respondNoContent(w, r, api.submitPlays(r, client, plays))
}

// submitPlays also updates the regular play counts and sends the plays to services like Last.fm.
func (api *Router) submitPlays(r *http.Request, client string, plays []scrobbler.Submission) error {
	if len(plays) == 0 {
		return nil
	}
	ctx := r.Context()
	player, _, err := api.players.Register(ctx, "", client, r.UserAgent(), server.ClientIP(r))
	if err != nil {
		return fmt.Errorf("registering player: %w", err)
	}
	return api.playTracker.Submit(request.WithPlayer(ctx, *player), plays)
}

type songStatsEntry struct {
	model.SongPlayStats
	Song model.MediaFile `json:"song"`
}

func songPlayStats(r *http.Request, ds model.DataStore) ([]songStatsEntry, error) {
	ctx := r.Context()
	offset, limit := page(r)
	stats, err := ds.PlayEvent().SongStats(ctx, model.PlayStatsKind(r.URL.Query().Get("kind")), playStatsFilter(r), offset, limit)
	if err != nil {
		return nil, err
	}
	songs, err := songsByID(ctx, ds, slice.Map(stats, func(s model.SongPlayStats) string { return s.MediaFileID }))
	if err != nil {
		return nil, err
	}
	entries := make([]songStatsEntry, 0, len(stats))
	for _, s := range stats {
		if mf, ok := songs[s.MediaFileID]; ok {
			hideLibraryPath(r, &mf)
			entries = append(entries, songStatsEntry{SongPlayStats: s, Song: mf})
		}
	}
	return entries, nil
}

func playStatsFilter(r *http.Request) model.PlayStatsFilter {
	p := req.Params(r)
	options := conf.Server().PlayStats
	filter := model.PlayStatsFilter{
		UTCOffset:      time.Duration(p.IntOr("utcOffset", 0)) * time.Minute,
		RepeatMinPlays: p.IntOr("minPlays", options.RepeatMinPlays),
	}
	if from := p.Int64Or("from", 0); from > 0 {
		filter.From = time.UnixMilli(from)
	}
	if to := p.Int64Or("to", 0); to > 0 {
		filter.To = time.UnixMilli(to)
	}
	return filter
}

func songsByID(ctx context.Context, ds model.DataStore, ids []string) (map[string]model.MediaFile, error) {
	mfs, err := ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: sqlb.Eq{"media_file.id": slice.Unique(ids)}})
	if err != nil {
		return nil, err
	}
	return slice.ToMap(mfs, func(mf model.MediaFile) (string, model.MediaFile) { return mf.ID, mf }), nil
}

func hideLibraryPath(r *http.Request, mf *model.MediaFile) {
	if user, _ := request.UserFrom(r.Context()); !user.IsAdmin {
		mf.LibraryPath = ""
	}
}
