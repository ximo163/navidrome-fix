package nativeapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/core/playstats"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/utils/req"
	"github.com/navidrome/navidrome/utils/slice"
)

type playSummaryResponse struct {
	*model.PlaySummary
	Review int `json:"review"` // Songs to decide about
}

func playSummary(r *http.Request, ds model.DataStore) (*playSummaryResponse, error) {
	summary, err := ds.PlayEvent().Summary(r.Context(), playStatsFilter(r))
	if err != nil {
		return nil, err
	}
	insights, err := review(r, ds)
	if err != nil {
		return nil, err
	}
	return &playSummaryResponse{PlaySummary: summary, Review: len(insights)}, nil
}

func review(r *http.Request, ds model.DataStore) ([]playstats.Insight, error) {
	history, err := ds.PlayEvent().History(r.Context())
	if err != nil {
		return nil, err
	}
	verdicts, err := ds.SongVerdict().GetAll(r.Context())
	if err != nil {
		return nil, err
	}
	options := conf.Server().PlayStats
	return playstats.Review(history, verdicts, playstats.Options{
		DislikeMinSkips:    options.DislikeMinSkips,
		DislikeMinDays:     options.DislikeMinDays,
		DislikeSkipPercent: options.DislikeSkipPercent,
		TiredMinPlays:      options.TiredMinPlays,
		TiredMinSkips:      options.TiredMinSkips,
		SkipRunLength:      options.SkipRunLength,
		RestDays:           options.RestDays,
		ReviewDays:         options.ReviewDays,
		UTCOffset:          time.Duration(req.Params(r).IntOr("utcOffset", 0)) * time.Minute,
		Now:                time.Now(),
	}), nil
}

type reviewEntry struct {
	playstats.Insight
	Song model.MediaFile `json:"song"`
}

func reviewEntries(r *http.Request, ds model.DataStore) ([]reviewEntry, error) {
	insights, err := review(r, ds)
	if err != nil {
		return nil, err
	}
	offset, limit := page(r)
	insights = insights[min(offset, len(insights)):min(offset+limit, len(insights))]
	songs, err := songsByID(r.Context(), ds, slice.Map(insights, func(i playstats.Insight) string { return i.MediaFileID }))
	if err != nil {
		return nil, err
	}
	entries := make([]reviewEntry, 0, len(insights))
	for _, insight := range insights {
		mf := songs[insight.MediaFileID]
		hideLibraryPath(r, &mf)
		entries = append(entries, reviewEntry{Insight: insight, Song: mf})
	}
	return entries, nil
}

type verdictEntry struct {
	Verdict   model.Verdict `json:"verdict"`
	CreatedAt time.Time     `json:"createdAt"`
	// RestUntil is only set for songs that the user is tired of. It may be in the past
	RestUntil *time.Time      `json:"restUntil,omitempty"`
	Song      model.MediaFile `json:"song"`
}

func verdictEntries(r *http.Request, ds model.DataStore) ([]verdictEntry, error) {
	verdicts, err := ds.SongVerdict().GetAll(r.Context())
	if err != nil {
		return nil, err
	}
	songs, err := songsByID(r.Context(), ds, slice.Map(verdicts, func(v model.SongVerdict) string { return v.MediaFileID }))
	if err != nil {
		return nil, err
	}
	entries := make([]verdictEntry, 0, len(verdicts))
	for _, v := range verdicts {
		mf := songs[v.MediaFileID]
		hideLibraryPath(r, &mf)
		entry := verdictEntry{Verdict: v.Verdict, CreatedAt: v.CreatedAt, Song: mf}
		if v.Verdict == model.VerdictTired {
			entry.RestUntil = new(playstats.RestUntil(v, conf.Server().PlayStats.RestDays))
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// setVerdict takes an empty verdict to forget an earlier one.
func setVerdict(ds model.DataStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SongIDs []string      `json:"songIds"`
			Verdict model.Verdict `json:"verdict"`
		}
		if !server.DecodeJSONBody(w, r, maxRESTBody, &body) {
			return
		}
		ids := slice.Unique(body.SongIDs)
		if body.Verdict == "" {
			respondNoContent(w, r, ds.SongVerdict().Delete(r.Context(), ids...))
			return
		}
		if !body.Verdict.IsValid() {
			respondError(w, r, fmt.Errorf("%w: unknown verdict %q", model.ErrValidation, body.Verdict))
			return
		}
		err := checkSongsExist(r, ds, ids)
		if err == nil {
			err = ds.SongVerdict().Set(r.Context(), body.Verdict, ids...)
		}
		respondNoContent(w, r, err)
	}
}
