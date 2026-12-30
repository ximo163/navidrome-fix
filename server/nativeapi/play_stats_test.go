package nativeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/navidrome/navidrome/consts"
	"github.com/navidrome/navidrome/core"
	"github.com/navidrome/navidrome/core/auth"
	"github.com/navidrome/navidrome/core/playlists"
	"github.com/navidrome/navidrome/core/scrobbler"
	"github.com/navidrome/navidrome/db"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/persistence"
	"github.com/navidrome/navidrome/persistence/persistencetest"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/server/events"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Labels and play statistics", func() {
	var (
		ctx       context.Context
		ds        model.DataStore
		router    http.Handler
		ana, bob  model.User
		startedAt = time.Date(2026, 12, 30, 23, 30, 0, 0, time.UTC)
	)

	call := func(user model.User, method, path string, body any) *httptest.ResponseRecorder {
		GinkgoHelper()
		data, err := json.Marshal(body)
		Expect(err).ToNot(HaveOccurred())
		r := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(data))
		token, err := auth.CreateToken(&user)
		Expect(err).ToNot(HaveOccurred())
		r.Header.Set(consts.UIAuthorizationHeader, "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	get := func(user model.User, path string, dest any) {
		GinkgoHelper()
		w := call(user, http.MethodGet, path, nil)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		Expect(json.Unmarshal(w.Body.Bytes(), dest)).To(Succeed())
	}

	BeforeEach(func() {
		ctx = GinkgoT().Context()
		ds = persistence.New(db.Db())
		auth.Init(ctx, ds)
		ana = model.User{ID: "ana", UserName: "ana", NewPassword: "x"}
		bob = model.User{ID: "bob", UserName: "bob", NewPassword: "x"}
		putUsers(ctx, ds, &ana, &bob)
		persistencetest.PutMediaFiles(ctx, ds,
			model.MediaFile{ID: "s1", Title: "One", Artist: "Artist A", Duration: 100},
			model.MediaFile{ID: "s2", Title: "Two", Artist: "Artist B", Duration: 100},
			model.MediaFile{ID: "s3", Title: "Three", Artist: "Artist B", Duration: 100},
		)
		router = server.JWTVerifier(New(ds, core.NewShare(ds), playlists.NewPlaylists(ds, nil), nil,
			core.NewLibrary(ds, nil, nil, events.NoopBroker(), noopPluginUnloader{}), core.NewUser(ds, noopPluginUnloader{}),
			nil, nil, nil, nil, nil, nil, scrobbler.NewPlayTracker(ds, events.NoopBroker(), nil), core.NewPlayers(ds)))
	})

	Describe("labels", func() {
		names := func(user model.User) []string {
			GinkgoHelper()
			var labels model.SongLabels
			get(user, "/label", &labels)
			res := []string{}
			for _, l := range labels {
				res = append(res, l.Name)
			}
			return res
		}

		It("groups songs by label, for each user apart", func() {
			w := call(ana, http.MethodPost, "/label", map[string]any{"name": "跑步/晨跑", "add": []string{"s1", "s2"}})
			Expect(w.Code).To(Equal(http.StatusNoContent), w.Body.String())

			var songs []model.MediaFile
			get(ana, "/label/songs?name=%E8%B7%91%E6%AD%A5%2F%E6%99%A8%E8%B7%91", &songs)
			Expect(songs).To(HaveLen(2))
			Expect(names(ana)).To(ConsistOf("跑步/晨跑"))
			Expect(names(bob)).To(BeEmpty())

			Expect(call(ana, http.MethodPost, "/label", map[string]any{"name": "跑步/晨跑", "remove": []string{"s1"}}).Code).To(Equal(http.StatusNoContent))
			var left []string
			get(ana, "/song/s1/labels", &left)
			Expect(left).To(BeEmpty())
		})

		It("merges labels when one is renamed to another", func() {
			call(ana, http.MethodPost, "/label", map[string]any{"name": "a", "add": []string{"s1", "s2"}})
			call(ana, http.MethodPost, "/label", map[string]any{"name": "b", "add": []string{"s2", "s3"}})
			Expect(call(ana, http.MethodPut, "/label", map[string]any{"name": "a", "newName": "b"}).Code).To(Equal(http.StatusNoContent))

			var labels model.SongLabels
			get(ana, "/label", &labels)
			Expect(labels).To(Equal(model.SongLabels{{Name: "b", SongCount: 3}}))
		})

		It("refuses unknown songs", func() {
			w := call(ana, http.MethodPost, "/label", map[string]any{"name": "a", "add": []string{"nope"}})
			Expect(w.Code).To(Equal(http.StatusNotFound))
		})
	})

	Describe("play statistics", func() {
		play := func(id, song string, playedMs int64, flags ...string) map[string]any {
			e := map[string]any{"id": id, "songId": song, "startedAt": startedAt.UnixMilli(), "playedMs": playedMs}
			for _, f := range flags {
				e[f] = true
			}
			return e
		}
		send := func(user model.User, evs ...map[string]any) {
			GinkgoHelper()
			w := call(user, http.MethodPost, "/playevent", map[string]any{"client": "Flint", "events": evs})
			Expect(w.Code).To(Equal(http.StatusNoContent), w.Body.String())
		}
		songIDs := func(user model.User, query string) []string {
			GinkgoHelper()
			var entries []songStatsEntry
			get(user, "/playstats/songs?"+query, &entries)
			ids := []string{}
			for _, e := range entries {
				Expect(e.Song.ID).To(Equal(e.MediaFileID))
				ids = append(ids, e.Song.ID)
			}
			return ids
		}

		BeforeEach(func() {
			send(ana,
				play("1", "s1", 100_000, "ended"), play("2", "s1", 95_000, "skipped"), play("3", "s1", 100_000, "ended"),
				play("4", "s2", 5_000, "skipped"), play("5", "s2", 5_000, "skipped"), play("6", "s2", 5_000, "skipped"),
				play("7", "s3", 60_000),
			)
		})

		It("sorts songs into what the user likes and dislikes", func() {
			Expect(songIDs(ana, "kind=repeated")).To(Equal([]string{"s1"}))
			Expect(songIDs(ana, "kind=disliked")).To(Equal([]string{"s2"}))
			Expect(songIDs(ana, "kind=skipped")).To(Equal([]string{"s2"}), "a skip near the end counts as a full play")
			Expect(songIDs(ana, "kind=neverFinished")).To(Equal([]string{"s2", "s3"}))
			Expect(songIDs(ana, "kind=disliked&minSkips=4")).To(BeEmpty())
			Expect(songIDs(bob, "kind=repeated")).To(BeEmpty())
		})

		It("does not call a starred song disliked", func() {
			Expect(ds.MediaFile().SetStar(request.WithUser(ctx, ana), true, "s2")).To(Succeed())
			Expect(songIDs(ana, "kind=disliked")).To(BeEmpty())
		})

		It("adds up the listening in the user's time zone", func() {
			var sum model.PlaySummary
			get(ana, "/playstats?utcOffset=480", &sum)
			Expect(sum.PlayTotals).To(Equal(model.PlayTotals{Plays: 7, Completions: 3, Skips: 3, PlayedMs: 370_000, Songs: 3}))
			Expect(sum.ByDay).To(Equal([]model.PlayBucket{{Key: "2026-12-31", Plays: 7, PlayedMs: 370_000}}))
			Expect(sum.ByHour).To(Equal([]model.PlayBucket{{Key: "07", Plays: 7, PlayedMs: 370_000}}))
			Expect(sum.TopArtists[0]).To(Equal(model.PlayBucket{Key: "Artist A", Plays: 3, PlayedMs: 295_000}))
			Expect(sum.Counts).To(HaveKeyWithValue(model.PlayStatsNeverFinished, int64(2)))
		})

		It("limits the statistics to a period", func() {
			var sum model.PlaySummary
			get(ana, "/playstats?from="+jsonNumber(startedAt.Add(time.Hour).UnixMilli()), &sum)
			Expect(sum.Plays).To(BeZero())
		})

		It("counts an event once when the client sends it again, also as a regular play", func() {
			send(ana, play("1", "s1", 100_000, "ended"))
			var sum model.PlaySummary
			get(ana, "/playstats", &sum)
			Expect(sum.Plays).To(BeEquivalentTo(7))

			mf, err := ds.MediaFile().Get(request.WithUser(ctx, ana), "s1")
			Expect(err).ToNot(HaveOccurred())
			Expect(mf.PlayCount).To(BeEquivalentTo(3))
		})

		It("accepts the rest of a batch when a song no longer exists", func() {
			send(ana, play("8", "gone", 1_000), play("9", "s3", 100_000, "ended"))
			Expect(songIDs(ana, "kind=neverFinished")).To(Equal([]string{"s2"}))
		})

		It("refuses an unknown kind", func() {
			Expect(call(ana, http.MethodGet, "/playstats/songs?kind=x", nil).Code).To(Equal(http.StatusBadRequest))
		})
	})
})

func jsonNumber(n int64) string {
	data, _ := json.Marshal(n)
	return string(data)
}
