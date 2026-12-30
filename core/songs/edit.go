package songs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/navidrome/navidrome/core/lyrics"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/scanner"
	"go.senan.xyz/taglib"
)

// Edit holds the changes to a song. A nil field is left as it is, and an empty one is removed from the file.
type Edit struct {
	Title       *string `json:"title"`
	Artist      *string `json:"artist"`
	Album       *string `json:"album"`
	AlbumArtist *string `json:"albumArtist"`
	Genre       *string `json:"genre"`
	Year        *int    `json:"year"`
	TrackNumber *int    `json:"trackNumber"`
	DiscNumber  *int    `json:"discNumber"`
	// FileName renames the file. Its extension is kept
	FileName *string `json:"fileName"`
}

// Edit changes the song in place, so the song keeps its ID, and with it everybody's stars, ratings,
// playlists and play history.
func (s *service) Edit(ctx context.Context, songID string, edit Edit) (*model.MediaFile, error) {
	mf, access, err := s.songAccess(ctx, songID)
	if err != nil {
		return nil, err
	}
	if !access.CanEdit {
		return nil, model.ErrNotAuthorized
	}
	if mf.Missing {
		return nil, model.ErrNotFound
	}
	if edit.Title != nil && strings.TrimSpace(*edit.Title) == "" {
		return nil, fmt.Errorf("%w: a song needs a title", model.ErrValidation)
	}
	lib, root, err := s.songLibrary(ctx, mf)
	if err != nil {
		return nil, err
	}
	if err := s.editFile(ctx, lib, root, mf, edit); err != nil {
		return nil, err
	}

	scanned := s.importer.scan(ctx, model.ScanTarget{LibraryID: lib.ID, FolderPath: path.Dir(mf.Path)}, nil)
	select {
	case <-scanned:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.reload(ctx, songID)
}

func (s *service) editFile(ctx context.Context, lib *model.Library, root string, mf *model.MediaFile, edit Edit) error {
	s.files.Lock()
	defer s.files.Unlock()
	if edit.FileName != nil {
		if err := s.rename(ctx, lib, root, mf, *edit.FileName); err != nil {
			return err
		}
	}
	if tags := edit.tags(); len(tags) > 0 {
		if err := writeTags(filepath.Join(root, filepath.FromSlash(mf.Path)), tags); err != nil {
			return fmt.Errorf("writing tags: %w", err)
		}
	}
	return nil
}

func (s *service) reload(ctx context.Context, songID string) (*model.MediaFile, error) {
	mf, err := s.ds.MediaFile().Get(ctx, songID)
	if err != nil {
		return nil, err
	}
	return hidePath(ctx, mf), nil
}

// rename changes the file name on disk and in the database together. mf.Path is updated.
func (s *service) rename(ctx context.Context, lib *model.Library, root string, mf *model.MediaFile, name string) error {
	ext := path.Ext(mf.Path)
	name = strings.TrimSuffix(strings.TrimSpace(name), ext)
	if name == "" {
		return fmt.Errorf("%w: a file needs a name", model.ErrValidation)
	}
	newPath := path.Join(path.Dir(mf.Path), safeFileName(name+ext))
	if newPath == mf.Path {
		return nil
	}
	// A scan that read the folder before the rename would import the old name as another song
	release, err := pauseScans(ctx)
	if err != nil {
		return err
	}
	defer release()

	oldFile, newFile := filepath.Join(root, filepath.FromSlash(mf.Path)), filepath.Join(root, filepath.FromSlash(newPath))
	if err := checkNameFree(oldFile, newFile); err != nil {
		return err
	}
	if err := os.Rename(oldFile, newFile); err != nil {
		return writeError(err)
	}
	if err := s.moveSong(ctx, lib, mf.ID, newPath); err != nil {
		return errors.Join(err, os.Rename(newFile, oldFile))
	}
	renameLyrics(ctx, strings.TrimSuffix(oldFile, ext), strings.TrimSuffix(newFile, ext))
	mf.Path = newPath
	return nil
}

func checkNameFree(oldFile, newFile string) error {
	target, err := os.Stat(newFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Changing only the case finds the file itself on Windows and macOS
	if current, err := os.Stat(oldFile); err == nil && strings.EqualFold(oldFile, newFile) && os.SameFile(current, target) {
		return nil
	}
	return ErrFileExists
}

// renameLyrics keeps lyrics files next to the song they belong to.
func renameLyrics(ctx context.Context, oldBase, newBase string) {
	for _, suffix := range lyrics.FileSuffixes() {
		err := os.Rename(oldBase+suffix, newBase+suffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Warn(ctx, "Could not rename lyrics file", "path", oldBase+suffix, err)
		}
	}
}

// moveSong records the new path of a song, whose artwork may have been read from the old one.
func (s *service) moveSong(ctx context.Context, lib *model.Library, songID, newPath string) error {
	return s.ds.WithTx(func(tx model.DataStore) error {
		if err := tx.MediaFile().Move(ctx, songID, model.FolderID(*lib, path.Dir(newPath)), newPath); err != nil {
			return err
		}
		if err := tx.Artwork().DeleteForItems(ctx, model.KindMediaFileArtwork, []string{songID}); err != nil {
			return err
		}
		return tx.ArtworkQueue().RestartIfQueued(ctx, model.KindMediaFileArtwork, songID)
	}, "move song")
}

const (
	pauseScansTimeout = 10 * time.Second
	pauseScansRetry   = 100 * time.Millisecond
)

func pauseScans(ctx context.Context) (func(), error) {
	deadline := time.Now().Add(pauseScansTimeout)
	for {
		release, ok := scanner.LockForMaintenance()
		if ok {
			return release, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrScanning
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pauseScansRetry):
		}
	}
}

// tags returns the tags to write. Tags that repeat or identify an old value are removed with it: the
// scanner would prefer them over the new one.
func (e Edit) tags() map[string][]string {
	tags := map[string][]string{}
	set := func(value *string, name string, dependents ...string) {
		if value == nil {
			return
		}
		tags[name] = nil
		if v := strings.TrimSpace(*value); v != "" {
			tags[name] = []string{v}
		}
		for _, d := range dependents {
			tags[d] = nil
		}
	}
	number := func(value *int, name string) {
		if value == nil {
			return
		}
		tags[name] = nil
		if *value > 0 {
			tags[name] = []string{strconv.Itoa(*value)}
		}
	}
	set(e.Title, taglib.Title, taglib.TitleSort)
	set(e.Artist, taglib.Artist, taglib.Artists, taglib.ArtistSort, taglib.MusicBrainzArtistID)
	set(e.Album, taglib.Album, taglib.AlbumSort, taglib.MusicBrainzAlbumID, taglib.MusicBrainzReleaseGroupID)
	set(e.AlbumArtist, taglib.AlbumArtist, "ALBUMARTISTS", taglib.AlbumArtistSort, taglib.MusicBrainzAlbumArtistID)
	set(e.Genre, taglib.Genre)
	number(e.Year, taglib.Date)
	number(e.TrackNumber, taglib.TrackNumber)
	number(e.DiscNumber, taglib.DiscNumber)
	return tags
}

// writeTags changes a copy and swaps it in: the file may be hard linked to one in another user's library,
// and a failed write must not damage the song.
func writeTags(file string, tags map[string][]string) (err error) {
	dir, cleanUp, err := tempDir()
	if err != nil {
		return err
	}
	defer cleanUp()
	edited := filepath.Join(dir, filepath.Base(file))
	if err := copyFile(file, edited); err != nil {
		return err
	}
	// TagLib runs as WASM, which can panic on malformed files
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tag library failed: %v", r)
		}
	}()
	if err := taglib.WriteTags(edited, tags, 0); err != nil {
		return err
	}
	// The scanner only reads files with a new time
	now := time.Now()
	if err := os.Chtimes(edited, now, now); err != nil {
		return err
	}
	return moveFile(edited, file)
}
