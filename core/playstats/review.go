// Package playstats guesses from the play history why a user skips a song: because they dislike it, or
// because they heard it too often. Both look the same lately. What differs is the past: a song somebody is
// tired of was once played to the end again and again.
package playstats

import (
	"cmp"
	"slices"
	"time"

	"github.com/navidrome/navidrome/model"
)

type Guess string

const (
	GuessNone     Guess = ""
	GuessDisliked Guess = "disliked"
	GuessTired    Guess = "tired"
	// GuessUnsure means the song is skipped often, but not clearly for either reason
	GuessUnsure Guess = "unsure"
)

type Options struct {
	DislikeMinSkips    int // Skips that make a song disliked...
	DislikeMinDays     int // ...on at least this many days, so one bad mood is not enough...
	DislikeSkipPercent int // ...and in at least this percentage of its plays
	TiredMinPlays      int // Full plays that show the user once liked the song
	TiredMinSkips      int // Skips among the latest plays that show they are tired of it
	SkipRunLength      int // Skips in a row that look like a search for another song
	RestDays           int // How long a song the user is tired of is left alone
	ReviewDays         int // How long any skipped song is offered for review
	UTCOffset          time.Duration
	Now                time.Time
}

// Insight is what the history tells about a song, for the user to decide.
type Insight struct {
	MediaFileID string `json:"songId"`
	Guess       Guess  `json:"guess"`
	Completions int    `json:"completions"`
	// EarlierPlays were counted by the server without details, such as before it recorded play events
	EarlierPlays  int       `json:"earlierPlays"`
	Skips         int       `json:"skips"`
	SkipDays      int       `json:"skipDays"`
	LastSkippedAt time.Time `json:"lastSkippedAt"`
}

// RestUntil returns when a song with this verdict may be suggested and shuffled again.
func RestUntil(v model.SongVerdict, restDays int) time.Time {
	return v.CreatedAt.AddDate(0, 0, restDays)
}

type play struct {
	model.PlayEvent
	// weight is how much a skip says about the song: 1 for a clear one, 0 if it was not skipped
	weight float64
}

// Review returns the songs the user should decide about, those skipped last first. It always looks at the
// whole history: a shorter period would hide that the user once liked a song.
func Review(h *model.PlayHistory, verdicts model.SongVerdicts, opts Options) []Insight {
	judged := make(map[string]model.SongVerdict, len(verdicts))
	for _, v := range verdicts {
		judged[v.MediaFileID] = v
	}
	var insights []Insight
	for id, plays := range playsBySong(h, opts.SkipRunLength) {
		verdict, ok := judged[id]
		if ok && isSettled(verdict, opts) {
			continue
		}
		insight := inspect(h.Songs[id], plays, verdict, opts)
		insight.MediaFileID = id
		isRecent := !ok && insight.Skips > 0 && opts.Now.Sub(insight.LastSkippedAt) < time.Duration(opts.ReviewDays)*24*time.Hour
		if insight.Guess != GuessNone || isRecent {
			insights = append(insights, insight)
		}
	}
	slices.SortFunc(insights, func(a, b Insight) int {
		return cmp.Or(b.LastSkippedAt.Compare(a.LastSkippedAt), cmp.Compare(a.MediaFileID, b.MediaFileID))
	})
	return insights
}

// isSettled reports whether new skips cannot reopen the verdict.
func isSettled(v model.SongVerdict, opts Options) bool {
	switch v.Verdict {
	case model.VerdictDisliked:
		return true
	case model.VerdictTired:
		return opts.Now.Before(RestUntil(v, opts.RestDays))
	case model.VerdictKept:
		return false // The user may still get tired of it
	}
	return true
}

// sameSessionGap is the longest silence between two songs that were skipped one after the other.
const sameSessionGap = time.Minute

func playsBySong(h *model.PlayHistory, runLength int) map[string][]play {
	songs := map[string][]play{}
	for start := 0; start < len(h.Events); {
		end := start + 1
		for end < len(h.Events) && continuesRun(h.Events[end-1], h.Events[end]) {
			end++
		}
		isSearch := runLength > 0 && end-start >= runLength
		for _, e := range h.Events[start:end] {
			songs[e.MediaFileID] = append(songs[e.MediaFileID], play{e, skipWeight(e, h.Songs[e.MediaFileID], isSearch)})
		}
		start = end
	}
	return songs
}

func continuesRun(prev, next model.PlayEvent) bool {
	prevEnd := prev.StartedAt.Add(time.Duration(prev.PlayedMs) * time.Millisecond)
	return prev.Skipped && next.Skipped && next.StartedAt.Sub(prevEnd) < sameSessionGap
}

func skipWeight(e model.PlayEvent, song model.PlayedSong, isSearch bool) float64 {
	if !e.Skipped {
		return 0
	}
	weight := 1.0
	if isSearch {
		weight /= 2
	}
	// Somebody who hates a song does not wait until its second half
	if durationMs := song.DurationMs(); durationMs > 0 && e.PlayedMs*2 >= durationMs {
		weight /= 2
	}
	return weight
}

func inspect(song model.PlayedSong, plays []play, verdict model.SongVerdict, opts Options) Insight {
	insight := summarize(song, plays, opts.UTCOffset)
	// Skips from before a verdict are what the verdict was about
	evidence := slices.DeleteFunc(slices.Clone(plays), func(p play) bool { return p.StartedAt.Before(verdict.CreatedAt) })
	skips := addWeights(evidence)
	latest := evidence[max(0, len(evidence)-opts.TiredMinSkips-2):]
	isSkippedLately := addWeights(latest) >= float64(opts.TiredMinSkips)
	isLiked := verdict.Verdict != "" || song.Starred || song.Rating >= 4 || wasLiked(plays, insight.EarlierPlays, opts.TiredMinPlays)

	switch {
	case isLiked && isSkippedLately:
		insight.Guess = GuessTired
	case isLiked || skips < float64(opts.DislikeMinSkips):
		insight.Guess = GuessNone
	case insight.SkipDays >= opts.DislikeMinDays &&
		skips*100 >= float64(opts.DislikeSkipPercent)*(skips+float64(insight.Completions+insight.EarlierPlays)):
		insight.Guess = GuessDisliked
	default:
		insight.Guess = GuessUnsure
	}
	return insight
}

func summarize(song model.PlayedSong, plays []play, utcOffset time.Duration) Insight {
	var insight Insight
	counted := 0
	days := map[string]bool{}
	for _, p := range plays {
		if p.CountsAsPlay(song.DurationMs()) {
			counted++
		}
		if p.Completed {
			insight.Completions++
		}
		if p.Skipped {
			insight.Skips++
			insight.LastSkippedAt = p.StartedAt
			days[p.StartedAt.UTC().Add(utcOffset).Format(time.DateOnly)] = true
		}
	}
	insight.SkipDays = len(days)
	insight.EarlierPlays = max(0, song.PlayCount-counted)
	return insight
}

// wasLiked reports whether there was a time when the song had enough full plays and few skips. Full plays
// alone prove little: somebody who is driving cannot skip every song they dislike.
func wasLiked(plays []play, earlierPlays, minPlays int) bool {
	completions, skips := earlierPlays, 0
	isLiked := func() bool { return completions >= minPlays && completions >= 2*skips }
	if isLiked() {
		return true
	}
	return slices.ContainsFunc(plays, func(p play) bool {
		if p.Completed {
			completions++
		} else if p.Skipped {
			skips++
		}
		return isLiked()
	})
}

func addWeights(plays []play) float64 {
	sum := 0.0
	for _, p := range plays {
		sum += p.weight
	}
	return sum
}
