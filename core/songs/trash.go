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
	"strings"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/utils/slice"
)

// TrashEntry is an item in the trash and the song it holds.
type TrashEntry struct {
	model.TrashItem
	Song model.MediaFile `json:"song"`
}

func trashFolder() (string, error) {
	dir, err := filepath.Abs(conf.Server().Trash.Folder.String())
	if err != nil {
		return "", err
	}
	if err := makeDir(dir); err != nil {
		return "", err
	}
	// An empty .ndignore keeps the scanner out, in case the trash is inside a library folder
	ignore, err := os.OpenFile(filepath.Join(dir, ".ndignore"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return "", writeError(err)
	}
	return dir, ignore.Close()
}

// MoveToTrash checks every song before it moves the first one.
func (s *service) MoveToTrash(ctx context.Context, songIDs ...string) error {
	songs := make([]*model.MediaFile, 0, len(songIDs))
	for _, id := range slice.Unique(songIDs) {
		mf, access, err := s.songAccess(ctx, id)
		if err != nil {
			return err
		}
		if !access.CanDelete {
			return model.ErrNotAuthorized
		}
		if mf.Missing {
			return model.ErrNotFound
		}
		songs = append(songs, mf)
	}
	for _, mf := range songs {
		if err := s.trashSong(ctx, mf); err != nil {
			return fmt.Errorf("moving %q to the trash: %w", mf.Path, err)
		}
		// The scan updates the album and artist totals
		s.importer.scan(ctx, model.ScanTarget{LibraryID: mf.LibraryID, FolderPath: path.Dir(mf.Path)}, nil)
	}
	return nil
}

func (s *service) trashSong(ctx context.Context, mf *model.MediaFile) error {
	lib, root, err := s.songLibrary(ctx, mf)
	if err != nil {
		return err
	}
	trash, err := trashFolder()
	if err != nil {
		return err
	}
	s.files.Lock()
	defer s.files.Unlock()

	src := filepath.Join(root, filepath.FromSlash(mf.Path))
	dst, err := freePath(filepath.Join(trash, safeName(lib.Name), filepath.FromSlash(mf.Path)))
	if err != nil {
		return err
	}
	if err := moveFile(src, dst); err != nil {
		return err
	}
	relPath, err := filepath.Rel(trash, dst)
	if err != nil {
		return err
	}
	user, _ := request.UserFrom(ctx)
	err = s.withTx(ctx, "move song to trash", func(tx model.DataStore) error {
		if err := tx.Trash().Add(ctx, &model.TrashItem{
			MediaFileID: mf.ID, LibraryID: lib.ID, Path: filepath.ToSlash(relPath), OriginalPath: mf.Path, DeletedBy: user.ID,
		}); err != nil {
			return err
		}
		// Frees the path: the scanner would give this song's ID to a new file with the same name
		if err := tx.MediaFile().Move(ctx, mf.ID, mf.FolderID, path.Join(".trash", mf.ID, mf.Path)); err != nil {
			return err
		}
		return tx.MediaFile().MarkMissing(ctx, true, mf)
	})
	if err != nil {
		return errors.Join(err, moveFile(dst, src))
	}
	moveLyrics(ctx, strings.TrimSuffix(src, filepath.Ext(src)), strings.TrimSuffix(dst, filepath.Ext(dst)))
	log.Info(ctx, "Moved song to the trash", "user", user.UserName, "library", lib.Name, "path", mf.Path, "trashPath", relPath)
	return nil
}

// Trash returns the items of the libraries that the user manages.
func (s *service) Trash(ctx context.Context) ([]TrashEntry, error) {
	items, err := s.visibleTrash(ctx)
	if err != nil {
		return nil, err
	}
	ids := slice.Map(items, func(i model.TrashItem) string { return i.MediaFileID })
	mfs, err := s.ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: sqlb.Eq{"media_file.id": ids}})
	if err != nil {
		return nil, err
	}
	songs := slice.ToMap(mfs, func(mf model.MediaFile) (string, model.MediaFile) { return mf.ID, mf })
	entries := make([]TrashEntry, 0, len(items))
	for _, item := range items {
		if mf, ok := songs[item.MediaFileID]; ok {
			entries = append(entries, TrashEntry{TrashItem: item, Song: *hidePath(ctx, &mf)})
		}
	}
	return entries, nil
}

func (s *service) visibleTrash(ctx context.Context) (model.TrashItems, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return nil, model.ErrNotAuthorized
	}
	if user.IsAdmin {
		return s.ds.Trash().GetAll(ctx, nil)
	}
	libs, err := s.ds.Library().GetAll(ctx, model.QueryOptions{Filters: sqlb.Eq{"owner_id": user.ID}})
	if err != nil || len(libs) == 0 {
		return nil, err
	}
	return s.ds.Trash().GetAll(ctx, libs.IDs())
}

func (s *service) trashItem(ctx context.Context, id string) (*model.TrashItem, error) {
	item, err := s.ds.Trash().Get(ctx, id)
	if err != nil {
		return nil, err
	}
	allowed, err := s.managesLibrary(ctx, item.LibraryID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, model.ErrNotFound // Do not reveal what other users deleted
	}
	return item, nil
}

func (s *service) Restore(ctx context.Context, trashID string) (*model.MediaFile, error) {
	item, err := s.trashItem(ctx, trashID)
	if err != nil {
		return nil, err
	}
	mf, err := s.ds.MediaFile().Get(ctx, item.MediaFileID)
	if err != nil {
		return nil, err
	}
	if err := s.restoreSong(ctx, item, mf); err != nil {
		return nil, fmt.Errorf("restoring %q: %w", item.OriginalPath, err)
	}
	scanned := s.importer.scan(ctx, model.ScanTarget{LibraryID: mf.LibraryID, FolderPath: path.Dir(item.OriginalPath)}, nil)
	select {
	case <-scanned:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.reload(ctx, mf.ID)
}

// restoreSong moves the file back. The song stays marked as missing until the scan finds the file, because
// only then does the scanner count it in its album again.
func (s *service) restoreSong(ctx context.Context, item *model.TrashItem, mf *model.MediaFile) error {
	lib, root, err := s.songLibrary(ctx, mf)
	if err != nil {
		return err
	}
	trash, err := trashFolder()
	if err != nil {
		return err
	}
	s.files.Lock()
	defer s.files.Unlock()

	src := filepath.Join(trash, filepath.FromSlash(item.Path))
	// Another file may have taken the old name since
	dst, err := freePath(filepath.Join(root, filepath.FromSlash(item.OriginalPath)))
	if err != nil {
		return err
	}
	_, err = os.Stat(filepath.Dir(dst))
	folderGone := errors.Is(err, fs.ErrNotExist)
	if err := moveFile(src, dst); err != nil {
		return err
	}
	newPath := path.Join(path.Dir(item.OriginalPath), filepath.Base(dst))
	err = s.withTx(ctx, "restore song from trash", func(tx model.DataStore) error {
		if err := tx.MediaFile().Move(ctx, mf.ID, model.FolderID(*lib, path.Dir(newPath)), newPath); err != nil {
			return err
		}
		return tx.Trash().Delete(ctx, item.ID)
	})
	if err != nil {
		return errors.Join(err, moveFile(dst, src))
	}
	moveLyrics(ctx, strings.TrimSuffix(src, filepath.Ext(src)), strings.TrimSuffix(dst, filepath.Ext(dst)))
	if folderGone {
		restoreOtherFiles(ctx, filepath.Dir(src), filepath.Dir(dst))
	}
	return nil
}

// restoreOtherFiles brings back the covers and other files that were deleted with the song's folder.
func restoreOtherFiles(ctx context.Context, trashDir, dir string) {
	files, err := otherTrashedFiles(trashDir)
	if err != nil {
		log.Warn(ctx, "Could not look for other files in the trash", "path", trashDir, err)
	}
	for _, file := range files {
		dst := filepath.Join(dir, filepath.Base(file))
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := moveFile(file, dst); err != nil {
			log.Warn(ctx, "Could not restore a file from the trash", "path", file, err)
		}
	}
}

// otherTrashedFiles returns the files in this folder of the trash that are not songs. They are not in the
// database: they come and go with the songs of their folder.
func otherTrashedFiles(trashDir string) ([]string, error) {
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && !model.IsAudioFile(entry.Name()) && entry.Name() != ".ndignore" {
			files = append(files, filepath.Join(trashDir, entry.Name()))
		}
	}
	return files, nil
}

// purgeOtherFiles deletes the covers and other files around a purged song, and the folders that are now
// empty, up to the first folder that still holds a song.
func (s *service) purgeOtherFiles(ctx context.Context, trash, songPath string) error {
	items, err := s.ds.Trash().GetAll(ctx, nil)
	if err != nil {
		return err
	}
	for dir := path.Dir(songPath); dir != "."; dir = path.Dir(dir) {
		if slices.ContainsFunc(items, func(i model.TrashItem) bool { return isInside(i.Path, dir) }) {
			return nil
		}
		abs := filepath.Join(trash, filepath.FromSlash(dir))
		files, err := otherTrashedFiles(abs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, file := range files {
			if err := os.Remove(file); err != nil {
				return writeError(err)
			}
		}
		left, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return nil // It holds something that did not come from here
		}
		if err := os.Remove(abs); err != nil {
			return writeError(err)
		}
	}
	return nil
}

func (s *service) Purge(ctx context.Context, trashIDs ...string) error {
	var items model.TrashItems
	if len(trashIDs) == 0 {
		var err error
		if items, err = s.visibleTrash(ctx); err != nil {
			return err
		}
	}
	for _, id := range trashIDs {
		item, err := s.trashItem(ctx, id)
		if err != nil {
			return err
		}
		items = append(items, *item)
	}
	if len(items) == 0 {
		return nil
	}

	trash, err := trashFolder()
	if err != nil {
		return err
	}
	s.files.Lock()
	defer s.files.Unlock()
	for _, item := range items {
		err := os.Remove(filepath.Join(trash, filepath.FromSlash(item.Path)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return writeError(err)
		}
		// This also deletes the trash item, labels and play events of the song
		err = s.withTx(ctx, "purge song", func(tx model.DataStore) error { return tx.MediaFile().Delete(ctx, item.MediaFileID) })
		if err != nil {
			return err
		}
		if err := s.purgeOtherFiles(ctx, trash, item.Path); err != nil {
			return err
		}
	}
	return s.ds.GC(ctx)
}
