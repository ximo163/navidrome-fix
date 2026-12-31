package songs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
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

// numberTag keeps the total of a current value such as "3/12".
func numberTag(value int, current []string) []string {
	if value <= 0 {
		return nil
	}
	text := strconv.Itoa(value)
	if len(current) == 1 {
		if _, total, ok := strings.Cut(current[0], "/"); ok {
			text += "/" + total
		}
	}
	return []string{text}
}

func (s *service) editFile(ctx context.Context, lib *model.Library, root string, mf *model.MediaFile, edit Edit) error {
	s.files.Lock()
	defer s.files.Unlock()
	dir, cleanUp, err := tempDir()
	if err != nil {
		return err
	}
	defer cleanUp()
	edit.dropUnchanged(mf)
	// Before the rename, so an edit that is refused changes nothing
	retagged, err := retag(filepath.Join(root, filepath.FromSlash(mf.Path)), dir, edit)
	if err != nil {
		return fmt.Errorf("writing tags: %w", err)
	}
	if edit.FileName != nil {
		if err := s.rename(ctx, lib, root, mf, *edit.FileName); err != nil {
			return err
		}
	}
	if retagged == "" {
		return nil
	}
	return moveFile(retagged, filepath.Join(root, filepath.FromSlash(mf.Path)))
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
	moveLyrics(ctx, strings.TrimSuffix(oldFile, ext), strings.TrimSuffix(newFile, ext))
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

// moveLyrics keeps lyrics files next to the song they belong to.
func moveLyrics(ctx context.Context, oldBase, newBase string) {
	for _, suffix := range lyrics.FileSuffixes() {
		if _, err := os.Lstat(oldBase + suffix); err != nil {
			continue
		}
		if _, err := os.Lstat(newBase + suffix); err == nil {
			log.Warn(ctx, "Not replacing another lyrics file", "path", newBase+suffix)
			continue
		}
		if err := moveFile(oldBase+suffix, newBase+suffix); err != nil {
			log.Warn(ctx, "Could not move lyrics file", "path", oldBase+suffix, err)
		}
	}
}

// moveSong records the new path of a song, whose artwork may have been read from the old one.
func (s *service) moveSong(ctx context.Context, lib *model.Library, songID, newPath string) error {
	return s.withTx(ctx, "move song", func(tx model.DataStore) error {
		return moveSongTx(ctx, tx, lib, songID, newPath)
	})
}

func moveSongTx(ctx context.Context, tx model.DataStore, lib *model.Library, songID, newPath string) error {
	if err := tx.MediaFile().Move(ctx, songID, model.FolderID(*lib, path.Dir(newPath)), newPath); err != nil {
		return err
	}
	if err := tx.Artwork().DeleteForItems(ctx, model.KindMediaFileArtwork, []string{songID}); err != nil {
		return err
	}
	return tx.ArtworkQueue().RestartIfQueued(ctx, model.KindMediaFileArtwork, songID)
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

// dropUnchanged clears the fields that repeat what the song already has. Writing them again would lose
// details that they do not show, such as separate artists or the day of a release.
func (e *Edit) dropUnchanged(mf *model.MediaFile) {
	for _, f := range []struct {
		value   **string
		current string
	}{{&e.Artist, mf.Artist}, {&e.Album, mf.Album}, {&e.AlbumArtist, mf.AlbumArtist}, {&e.Genre, mf.Genre}} {
		if *f.value != nil && strings.TrimSpace(**f.value) == f.current {
			*f.value = nil
		}
	}
	for _, f := range []struct {
		value   **int
		current int
	}{{&e.Year, mf.Year}, {&e.TrackNumber, mf.TrackNumber}, {&e.DiscNumber, mf.DiscNumber}} {
		if *f.value != nil && max(**f.value, 0) == f.current {
			*f.value = nil
		}
	}
}

// tags returns the tags to write to a file that has the current ones. Tags that repeat or identify an old
// value are removed with it: the scanner would prefer them over the new one.
func (e Edit) tags(current map[string][]string) map[string][]string {
	tags := map[string][]string{}
	change := func(name string, values []string) bool {
		if slices.Equal(current[name], values) {
			return false
		}
		tags[name] = values
		return true
	}
	set := func(value *string, name string, dependents ...string) {
		if value == nil {
			return
		}
		var values []string
		if v := strings.TrimSpace(*value); v != "" {
			values = []string{v}
		}
		if change(name, values) {
			for _, d := range dependents {
				change(d, nil)
			}
		}
	}
	number := func(value *int, name string) {
		if value == nil {
			return
		}
		change(name, numberTag(*value, current[name]))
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

// retag returns a copy of the file in dir with the new tags, or an empty path if there is nothing to change.
// It never touches the file itself, which may be hard linked to one in another user's library. It returns
// ErrUnsafeEdit if anything else in the copy changed.
func retag(file, dir string, edit Edit) (edited string, err error) {
	if edit == (Edit{FileName: edit.FileName}) {
		return "", nil
	}
	// TagLib runs as WASM, which can panic on malformed files
	defer func() {
		if r := recover(); r != nil {
			edited, err = "", fmt.Errorf("%w: tag library failed: %v", ErrUnsafeEdit, r)
		}
	}()
	before, err := readContents(file)
	if err != nil {
		return "", err
	}
	tags := edit.tags(before.tags)
	if len(tags) == 0 {
		return "", nil
	}
	edited = filepath.Join(dir, filepath.Base(file))
	if err := copyFile(file, edited); err != nil {
		return "", err
	}
	if err := taglib.WriteTags(edited, tags, 0); err != nil {
		return "", errors.Join(ErrUnsafeEdit, err)
	}
	after, err := readContents(edited)
	if err != nil {
		return "", err
	}
	if err := checkEdit(before, after, tags); err != nil {
		return "", err
	}
	// The scanner only reads files with a new time
	now := time.Now()
	return edited, os.Chtimes(edited, now, now)
}
