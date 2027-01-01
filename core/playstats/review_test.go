package playstats_test

import (
	"time"

	"github.com/navidrome/navidrome/core/playstats"
	"github.com/navidrome/navidrome/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Review", func() {
	const songSeconds = 200
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	var opts playstats.Options
	BeforeEach(func() {
		opts = playstats.Options{
			DislikeMinSkips: 3, DislikeMinDays: 3, DislikeSkipPercent: 60, TiredMinPlays: 5, TiredMinSkips: 3,
			SkipRunLength: 4, RestDays: 30, ReviewDays: 7, Now: start.AddDate(1, 0, 0),
		}
	})

	// event plays a song: "c" to the end, "s" skipped early, "l" skipped late, "p" stopped without a skip.
	event := func(id string, kind rune, at time.Time) model.PlayEvent {
		e := model.PlayEvent{MediaFileID: id, StartedAt: at, Completed: kind == 'c', Skipped: kind == 's' || kind == 'l'}
		e.PlayedMs = map[rune]int64{'c': songSeconds * 1000, 's': 5000, 'l': 150_000, 'p': 5000}[kind]
		return e
	}
	// daily plays the song once a day.
	daily := func(kinds string) *model.PlayHistory {
		h := &model.PlayHistory{Songs: map[string]model.PlayedSong{"song": {MediaFileID: "song", Duration: songSeconds}}}
		for i, kind := range kinds {
			h.Events = append(h.Events, event("song", kind, start.AddDate(0, 0, i)))
		}
		return h
	}
	guess := func(h *model.PlayHistory, verdicts ...model.SongVerdict) playstats.Guess {
		for _, i := range playstats.Review(h, verdicts, opts) {
			if i.MediaFileID == "song" {
				return i.Guess
			}
		}
		return playstats.GuessNone
	}

	DescribeTable("tells dislike from weariness",
		func(kinds string, expected playstats.Guess) { Expect(guess(daily(kinds))).To(Equal(expected)) },
		Entry("skipped from the start", "sss", playstats.GuessDisliked),
		Entry("skipped, except while driving", "scscss", playstats.GuessDisliked),
		Entry("played to the end for long, skipped lately", "ccccccccsss", playstats.GuessTired),
		Entry("the same, and skipped for a long time now", "cccccsssssssssss", playstats.GuessTired),
		Entry("the same, except once while driving", "cccccccscss", playstats.GuessTired),
		Entry("skipped as often as played", "scscscsc", playstats.GuessUnsure),
		Entry("only skipped near the end", "lll", playstats.GuessNone),
		Entry("skipped twice", "ss", playstats.GuessNone),
		Entry("stopped, not skipped", "pppp", playstats.GuessNone),
		Entry("a favourite that is skipped now and then", "cccccccsccccccsccccsccccc", playstats.GuessNone),
	)

	It("does not decide on a single bad day", func() {
		h := daily("")
		for i := range 3 {
			h.Events = append(h.Events, event("song", 's', start.Add(time.Duration(i)*time.Hour)))
		}
		Expect(guess(h)).To(Equal(playstats.GuessUnsure))
	})

	It("counts days in the user's time zone", func() {
		h := daily("")
		for _, hour := range []int{0, 24, 36} { // Noon of two days, and the midnight after
			h.Events = append(h.Events, event("song", 's', start.Add(time.Duration(hour)*time.Hour)))
		}
		Expect(playstats.Review(h, nil, opts)[0].SkipDays).To(Equal(3))
		opts.UTCOffset = -time.Hour
		Expect(playstats.Review(h, nil, opts)[0].SkipDays).To(Equal(2))
	})

	It("counts the plays from before the server recorded details", func() {
		h := daily("sss")
		h.Songs["song"] = model.PlayedSong{Duration: songSeconds, PlayCount: 20}
		Expect(guess(h)).To(Equal(playstats.GuessTired))
		Expect(playstats.Review(h, nil, opts)[0].EarlierPlays).To(Equal(20))
	})

	It("does not count recorded plays twice", func() {
		h := daily("ccsssss")
		h.Songs["song"] = model.PlayedSong{Duration: songSeconds, PlayCount: 2}
		Expect(guess(h)).To(Equal(playstats.GuessDisliked))
		Expect(playstats.Review(h, nil, opts)[0].EarlierPlays).To(BeZero())
	})

	It("never calls a starred song disliked", func() {
		h := daily("sss")
		h.Songs["song"] = model.PlayedSong{Duration: songSeconds, Starred: true}
		Expect(guess(h)).To(Equal(playstats.GuessTired))
	})

	It("takes skips in a row for a search for another song", func() {
		h := daily("")
		for day := range 3 {
			at := start.AddDate(0, 0, day)
			for i, id := range []string{"a", "song", "b", "c"} {
				h.Events = append(h.Events, event(id, 's', at.Add(time.Duration(i)*5*time.Second)))
			}
		}
		Expect(guess(h)).To(Equal(playstats.GuessNone))
		opts.SkipRunLength = 0
		Expect(guess(h)).To(Equal(playstats.GuessDisliked))
	})

	It("offers every song that was skipped lately, the last one first", func() {
		h := daily("ccs")
		h.Events = append(h.Events, event("other", 's', start.AddDate(0, 0, 3)))
		opts.Now = start.AddDate(0, 0, 4)
		insights := playstats.Review(h, nil, opts)
		Expect(insights).To(HaveLen(2))
		Expect(insights[0].MediaFileID).To(Equal("other"))
		Expect(insights[1]).To(Equal(playstats.Insight{
			MediaFileID: "song", Completions: 2, Skips: 1, SkipDays: 1, LastSkippedAt: start.AddDate(0, 0, 2),
		}))
	})

	Describe("after a verdict", func() {
		verdict := func(v model.Verdict, day int) model.SongVerdict {
			return model.SongVerdict{MediaFileID: "song", Verdict: v, CreatedAt: start.AddDate(0, 0, day)}
		}

		It("does not ask again about a disliked song", func() {
			Expect(playstats.Review(daily("ssssss"), model.SongVerdicts{verdict(model.VerdictDisliked, 3)}, opts)).To(BeEmpty())
		})

		It("leaves a song alone while it rests, and looks at new skips afterwards", func() {
			h := daily("sss")
			Expect(guess(h, verdict(model.VerdictTired, 3))).To(Equal(playstats.GuessNone))
			for i := range 3 {
				h.Events = append(h.Events, event("song", 's', start.AddDate(0, 0, 40+i)))
			}
			opts.Now = start.AddDate(0, 0, 32)
			Expect(playstats.Review(h, model.SongVerdicts{verdict(model.VerdictTired, 3)}, opts)).To(BeEmpty())
			opts.Now = start.AddDate(0, 0, 43)
			Expect(guess(h, verdict(model.VerdictTired, 3))).To(Equal(playstats.GuessTired))
		})

		It("never calls a kept song disliked", func() {
			opts.Now = start.AddDate(0, 0, 3)
			Expect(playstats.Review(daily("sss"), model.SongVerdicts{verdict(model.VerdictKept, 3)}, opts)).To(BeEmpty())
			Expect(guess(daily("ssssss"), verdict(model.VerdictKept, 3))).To(Equal(playstats.GuessTired))
		})
	})
})
