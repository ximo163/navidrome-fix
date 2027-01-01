package model

import (
	"context"
	"time"
)

type AudioHashKind string

const (
	// AudioHashAudio means only the audio was read
	AudioHashAudio AudioHashKind = "audio"
	// AudioHashFile means the whole file was read, because the tags could not be told from the audio
	AudioHashFile AudioHashKind = "file"
)

// SongAudioHash identifies a song by its audio, so it can be found again after its file was moved and
// its tags were changed. It is computed in advance: once the file is gone it is too late.
type SongAudioHash struct {
	MediaFileID string        `db:"media_file_id"`
	Kind        AudioHashKind `db:"kind"`
	MD5         string        `db:"md5"`
	// Size and FileTime are those of the file that was read
	Size     int64     `db:"size"`
	FileTime time.Time `db:"file_time"`
}

// IsCurrent reports whether the file did not change since it was read.
func (h SongAudioHash) IsCurrent(mf MediaFile) bool {
	return h.Size == mf.Size && h.FileTime.UnixMilli() == mf.UpdatedAt.UnixMilli()
}

type SongAudioHashes []SongAudioHash

type SongAudioHashRepository interface {
	Get(ctx context.Context, mediaFileID string) (*SongAudioHash, error)
	Put(ctx context.Context, h *SongAudioHash) error
	// GetOutdated returns the songs that users keep and that have no hash of their current file. A song is
	// kept when it, or its album, is starred or rated, or when it was played, is in a playlist, labeled,
	// judged, or uploaded.
	GetOutdated(ctx context.Context) (MediaFiles, error)
	// GetMissing returns the hashes of the library's songs that lost their file, except those in the trash
	GetMissing(ctx context.Context, libraryID int) (SongAudioHashes, error)
	// FindCandidates returns the songs that may be the missing one in another place, by format and by
	// duration, or by size if the hash is of the whole file. Only songs added after the missing one are
	// returned, and with newOnly, only those that the current scan added.
	FindCandidates(ctx context.Context, missing MediaFile, hash SongAudioHash, newOnly bool) (MediaFiles, error)
}
