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
	"syscall"

	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/utils/slice"
)

// relocation is a file or folder that gets another path in the same library.
type relocation struct {
	from, to string
	isDir    bool
	song     *model.MediaFile // nil for folders, and files that are not a known song
}

func (s *service) CreateFolder(ctx context.Context, libraryID int, parent, name string) error {
	l, err := s.libraryFiles(ctx, libraryID)
	if err != nil {
		return err
	}
	if parent, err = l.clean(parent); err != nil {
		return err
	}
	if !l.canManage {
		return model.ErrNotAuthorized
	}
	name, err = newName(name, "")
	if err != nil {
		return err
	}
	s.files.Lock()
	defer s.files.Unlock()
	err = os.Mkdir(l.abs(path.Join(parent, name)), os.ModePerm)
	if errors.Is(err, fs.ErrExist) {
		return ErrFileExists
	}
	return writeError(notFound(err))
}

// Rename gives a file or folder another name. A file keeps its extension.
func (s *service) Rename(ctx context.Context, libraryID int, p, name string) error {
	l, err := s.libraryFiles(ctx, libraryID)
	if err != nil {
		return err
	}
	item, err := s.item(ctx, l, p)
	if err != nil {
		return err
	}
	ext := ""
	if !item.isDir {
		ext = path.Ext(item.from)
	}
	if name, err = newName(name, ext); err != nil {
		return err
	}
	item.to = path.Join(path.Dir(item.from), name)
	return s.relocate(ctx, l, []relocation{*item})
}

// Move puts files and folders into another folder of the same library. It checks all of them before it
// moves the first one.
func (s *service) Move(ctx context.Context, libraryID int, paths []string, folder string) error {
	l, err := s.libraryFiles(ctx, libraryID)
	if err != nil {
		return err
	}
	if folder, err = l.clean(folder); err != nil {
		return err
	}
	if info, err := os.Stat(l.abs(folder)); err != nil {
		return notFound(err)
	} else if !info.IsDir() {
		return fmt.Errorf("%w: %q is not a folder", model.ErrValidation, folder)
	}
	items := make([]relocation, 0, len(paths))
	for _, p := range slice.Unique(paths) {
		item, err := s.item(ctx, l, p)
		if err != nil {
			return err
		}
		if item.isDir && isInside(folder, item.from) {
			return fmt.Errorf("%w: cannot move %q into itself", model.ErrValidation, item.from)
		}
		item.to = path.Join(folder, path.Base(item.from))
		items = append(items, *item)
	}
	return s.relocate(ctx, l, topmost(items))
}

// topmost leaves out what is inside another item, and goes with it.
func topmost(items []relocation) []relocation {
	return slices.DeleteFunc(slices.Clone(items), func(i relocation) bool {
		return slices.ContainsFunc(items, func(other relocation) bool {
			return other.isDir && i.from != other.from && isInside(i.from, other.from)
		})
	})
}

// newName cleans the name a user typed, and adds the extension if it is not there.
func newName(name, ext string) (string, error) {
	name = strings.TrimSpace(name)
	if ext != "" && strings.EqualFold(path.Ext(name), ext) {
		name = strings.TrimSpace(name[:len(name)-len(ext)])
	}
	if name == "" {
		return "", fmt.Errorf("%w: a name is needed", model.ErrValidation)
	}
	if ext == "" {
		return safeName(name), nil
	}
	return safeFileName(name + ext), nil
}

// item looks up something the user wants to move or rename, and checks that they may.
func (s *service) item(ctx context.Context, l *libraryFiles, p string) (*relocation, error) {
	p, err := l.cleanItem(p)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(l.abs(p))
	if err != nil {
		return nil, notFound(err)
	}
	item := &relocation{from: p, isDir: info.IsDir()}
	if !item.isDir {
		if item.song, err = s.songByPath(ctx, l.lib.ID, p); err != nil {
			return nil, err
		}
	}
	if l.canManage {
		return item, nil
	}
	// Folders and other files are shared by everybody's songs
	if item.song == nil {
		return nil, model.ErrNotAuthorized
	}
	user, _ := request.UserFrom(ctx)
	uploader, err := s.ds.SongUpload().IsUploader(ctx, user.ID, item.song.ID)
	if err == nil && !uploader {
		err = model.ErrNotAuthorized
	}
	return item, err
}

func (s *service) songByPath(ctx context.Context, libraryID int, p string) (*model.MediaFile, error) {
	mfs, err := s.ds.MediaFile().GetAll(ctx, model.QueryOptions{
		Filters: sqlb.Eq{"media_file.library_id": libraryID, "media_file.path": p, "media_file.missing": false},
	})
	if err != nil || len(mfs) == 0 {
		return nil, err
	}
	return &mfs[0], nil
}

// relocate changes the disk and the database together, so every song keeps its ID.
func (s *service) relocate(ctx context.Context, l *libraryFiles, items []relocation) error {
	items = slices.DeleteFunc(items, func(i relocation) bool { return i.from == i.to })
	if len(items) == 0 {
		return nil
	}
	s.files.Lock()
	defer s.files.Unlock()
	// A scan that read the folders before the change would import the songs again, as new ones
	release, err := pauseScans(ctx)
	if err != nil {
		return err
	}
	defer release()

	targets := map[string]bool{}
	for _, item := range items {
		if targets[item.to] {
			return ErrFileExists
		}
		targets[item.to] = true
		if err := checkNameFree(l.abs(item.from), l.abs(item.to)); err != nil {
			return err
		}
	}
	for _, item := range items {
		if err := s.relocateItem(ctx, l, item); err != nil {
			return fmt.Errorf("moving %q to %q: %w", item.from, item.to, err)
		}
		// Queued, so it starts when this function lets scans run again
		for _, folder := range item.scanFolders() {
			s.importer.scan(ctx, model.ScanTarget{LibraryID: l.lib.ID, FolderPath: s.knownFolder(ctx, l.lib, folder)}, nil)
		}
	}
	return nil
}

func (i relocation) scanFolders() []string {
	if i.isDir {
		return []string{i.from, i.to}
	}
	return slice.Unique([]string{path.Dir(i.from), path.Dir(i.to)})
}

// knownFolder returns the folder, or its closest parent that was scanned before if its own parents were not.
// Scanning from there imports those parents too, which artwork needs.
func (s *service) knownFolder(ctx context.Context, lib *model.Library, folder string) string {
	for folder != "." {
		parent := path.Dir(folder)
		if parent == "." {
			return folder
		}
		if known, err := s.ds.Folder().GetByPath(ctx, *lib, parent); err == nil && !known.Missing {
			return folder
		}
		folder = parent
	}
	return folder
}

func (s *service) relocateItem(ctx context.Context, l *libraryFiles, item relocation) error {
	from, to := l.abs(item.from), l.abs(item.to)
	// Again, because an item moved before this one may have taken the name in another case
	if err := checkNameFree(from, to); err != nil {
		return err
	}
	move := moveFile
	if item.isDir {
		move = moveFolder
	}
	if err := move(from, to); err != nil {
		return err
	}
	if err := s.recordRelocation(ctx, l.lib, item); err != nil {
		return errors.Join(err, move(to, from))
	}
	if item.song != nil {
		moveLyrics(ctx, strings.TrimSuffix(from, path.Ext(item.from)), strings.TrimSuffix(to, path.Ext(item.to)))
	}
	user, _ := request.UserFrom(ctx)
	log.Info(ctx, "Moved file", "user", user.UserName, "library", l.lib.Name, "from", item.from, "to", item.to)
	return nil
}

func moveFolder(from, to string) error {
	err := os.Rename(from, to)
	if errors.Is(err, syscall.EXDEV) {
		return ErrOtherDisk
	}
	return writeError(err)
}

func (s *service) recordRelocation(ctx context.Context, lib *model.Library, item relocation) error {
	if !item.isDir {
		if item.song == nil {
			return nil
		}
		return s.moveSong(ctx, lib, item.song.ID, item.to)
	}
	songs, err := s.songsBelow(ctx, lib.ID, item.from)
	if err != nil {
		return err
	}
	return s.withTx(ctx, "move folder", func(tx model.DataStore) error {
		for _, mf := range songs {
			if err := moveSongTx(ctx, tx, lib, mf.ID, item.to+strings.TrimPrefix(mf.Path, item.from)); err != nil {
				return err
			}
		}
		return nil
	})
}

// songsBelow returns every song in the folder and its subfolders, including those that lost their file.
func (s *service) songsBelow(ctx context.Context, libraryID int, folder string) (model.MediaFiles, error) {
	return s.ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: sqlb.And{
		sqlb.Eq{"media_file.library_id": libraryID},
		sqlb.Expr("instr(media_file.path, ?) = 1", folder+"/"),
	}})
}

// Delete moves files and folders to the trash. The songs in a folder can be restored one by one.
func (s *service) Delete(ctx context.Context, libraryID int, paths []string) error {
	l, err := s.libraryFiles(ctx, libraryID)
	if err != nil {
		return err
	}
	if !l.canManage {
		return model.ErrNotAuthorized
	}
	items := make([]relocation, 0, len(paths))
	for _, p := range slice.Unique(paths) {
		item, err := s.item(ctx, l, p)
		if err != nil {
			return err
		}
		info, err := os.Lstat(l.abs(item.from))
		if err != nil {
			return notFound(err)
		}
		if item.isDir && !info.IsDir() {
			return fmt.Errorf("%w: %q is a link to another folder", model.ErrValidation, item.from)
		}
		items = append(items, *item)
	}
	for _, item := range topmost(items) {
		if err := s.deleteItem(ctx, l, item); err != nil {
			return fmt.Errorf("moving %q to the trash: %w", item.from, err)
		}
	}
	return nil
}

func (s *service) deleteItem(ctx context.Context, l *libraryFiles, item relocation) error {
	if item.song != nil {
		return s.MoveToTrash(ctx, item.song.ID)
	}
	if !item.isDir {
		return s.trashOtherFiles(l, item.from)
	}
	songs, err := s.songsBelow(ctx, l.lib.ID, item.from)
	if err != nil {
		return err
	}
	songs = slices.DeleteFunc(songs, func(mf model.MediaFile) bool { return mf.Missing })
	if err := s.MoveToTrash(ctx, slice.Map(songs, func(mf model.MediaFile) string { return mf.ID })...); err != nil {
		return err
	}
	if err := s.trashOtherFiles(l, item.from); err != nil {
		return err
	}
	s.importer.scan(ctx, model.ScanTarget{LibraryID: l.lib.ID, FolderPath: item.from}, nil)
	return nil
}

// trashOtherFiles moves what is left of a file or folder after its songs are gone, such as covers.
func (s *service) trashOtherFiles(l *libraryFiles, p string) error {
	trash, err := trashFolder()
	if err != nil {
		return err
	}
	s.files.Lock()
	defer s.files.Unlock()
	var folders []string
	err = filepath.WalkDir(l.abs(p), func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			folders = append(folders, file)
			return nil
		}
		rel, err := filepath.Rel(l.root, file)
		if err != nil {
			return err
		}
		dst, err := freePath(filepath.Join(trash, safeName(l.lib.Name), rel))
		if err != nil {
			return err
		}
		return moveFile(file, dst)
	})
	if err != nil {
		return writeError(err)
	}
	// Subfolders first. This fails, as it should, if a file appeared in the meantime
	for _, folder := range slices.Backward(folders) {
		if err := os.Remove(folder); err != nil {
			return writeError(err)
		}
	}
	return nil
}
