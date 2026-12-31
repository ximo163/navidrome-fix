package scanner

import (
	"path"
	"slices"
	"strings"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/core/audiohash"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
)

// matchByAudio finds the songs that users keep, by the MD5 of their audio, which was computed in advance. It
// runs before the other rules, because those cannot tell similar songs apart: untagged files with the same
// name and size look equal to them. It also finds songs whose tags changed when they were moved, and those
// that were first copied and only later deleted from the old place.
func (p *phaseMissingTracks) matchByAudio() error {
	if !conf.Server().AudioHash.Enabled {
		return nil
	}
	for _, lib := range p.state.libraries {
		hashes, err := p.ds.SongAudioHash().GetMissing(p.ctx, lib.ID)
		if err != nil {
			return err
		}
		for _, hash := range hashes {
			missing, err := p.ds.MediaFile().Get(p.ctx, hash.MediaFileID)
			if err != nil {
				return err
			}
			found, err := p.findSameAudio(lib, *missing, hash)
			if err != nil {
				return err
			}
			if found == nil {
				continue // For the other rules, if they may still look at it
			}
			if err := p.moveToSameAudio(*found, *missing); err != nil {
				return err
			}
			log.Debug(p.ctx, "Scanner: Found missing track by its audio", "missing", missing.Path, "movedTo", found.Path, "lib", lib.Name)
			p.totalMatched.Add(1)
		}
	}
	return nil
}

func (p *phaseMissingTracks) findSameAudio(lib model.Library, missing model.MediaFile, hash model.SongAudioHash) (*model.MediaFile, error) {
	found, complete, err := p.closestSameAudio(missing, hash, true)
	if err != nil || found != nil {
		return found, err
	}
	// The hash of a file that changed later says nothing about the last one
	if complete && hash.Size == missing.Size {
		p.audioNotFound[missing.ID] = true
	}
	// Older songs were already compared when this one went missing
	if missing.UpdatedAt.Before(storedTime(lib.LastScanStartedAt)) {
		return nil, nil
	}
	found, _, err = p.closestSameAudio(missing, hash, false)
	return found, err
}

// hasOtherAudio reports whether a new track is known to be another song than the missing one, however alike
// their tags are. It says no for another format, which may be the same song converted by the user.
func (p *phaseMissingTracks) hasOtherAudio(missing, track model.MediaFile) bool {
	return p.audioNotFound[missing.ID] && strings.EqualFold(missing.Suffix, track.Suffix)
}

func (p *phaseMissingTracks) withoutOtherAudio(missing model.MediaFile, tracks model.MediaFiles) model.MediaFiles {
	return slices.DeleteFunc(tracks, func(track model.MediaFile) bool { return p.hasOtherAudio(missing, track) })
}

// closestSameAudio returns the candidate with the same audio. If there are several, it prefers the one
// whose name and tags are the most alike. It also reports whether it could read all the candidates.
func (p *phaseMissingTracks) closestSameAudio(missing model.MediaFile, hash model.SongAudioHash, newOnly bool) (*model.MediaFile, bool, error) {
	candidates, err := p.ds.SongAudioHash().FindCandidates(p.ctx, missing, hash, newOnly)
	if err != nil {
		return nil, false, err
	}
	var closest *model.MediaFile
	best, complete := -1, true
	for _, candidate := range candidates {
		h, err := audiohash.Hash(p.ctx, p.ds, candidate)
		if err != nil {
			log.Warn(p.ctx, "Scanner: Could not read the audio of a track", "path", candidate.Path, err)
			complete = false
			continue
		}
		if h.Kind != hash.Kind || h.MD5 != hash.MD5 {
			continue
		}
		score := 0
		for _, same := range []bool{
			path.Base(candidate.Path) == path.Base(missing.Path),
			candidate.Title == missing.Title,
			candidate.AlbumID == missing.AlbumID,
		} {
			if same {
				score++
			}
		}
		if score > best {
			closest, best = &candidate, score
		}
	}
	return closest, complete, nil
}

// moveToSameAudio gives the missing song the file of the found one, and merges what users did with both.
func (p *phaseMissingTracks) moveToSameAudio(found, missing model.MediaFile) error {
	// One song that changed albums must not take everybody's star off an album that still exists
	remaining, err := p.ds.MediaFile().CountAll(p.ctx, model.QueryOptions{
		Filters: sqlb.Eq{"media_file.album_id": missing.AlbumID, "media_file.missing": false},
	})
	if err != nil {
		return err
	}
	return p.moveTrack(found, missing, moveOptions{mergeReferences: true, keepAlbumAnnotations: remaining > 0})
}
