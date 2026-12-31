package songs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/scanner"
)

type FileKind string

const (
	FileKindFolder FileKind = "folder"
	FileKindSong   FileKind = "song"
	FileKindOther  FileKind = "other"
)

// FileEntry is a file or folder of a library, as it is on disk.
type FileEntry struct {
	Name string `json:"name"`
	// Path is relative to the library, with "/" on every OS
	Path       string    `json:"path"`
	Kind       FileKind  `json:"kind"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	CanEdit    bool      `json:"canEdit"` // move and rename
	CanDelete  bool      `json:"canDelete"`
	// Song is nil for audio files that were not scanned yet
	Song *model.MediaFile `json:"song,omitempty"`
}

type Folder struct {
	LibraryID int    `json:"libraryId"`
	Path      string `json:"path"` // Empty for the library itself
	// CanManage means the user may change everything in the library, and create folders
	CanManage bool        `json:"canManage"`
	Entries   []FileEntry `json:"entries"`
}

// libraryFiles is a library seen as a folder tree.
type libraryFiles struct {
	lib       *model.Library
	root      string
	canManage bool
	// reserved are the folders inside the library that belong to the server or to another library
	reserved []string
}

func (s *service) libraryFiles(ctx context.Context, libraryID int) (*libraryFiles, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return nil, model.ErrNotAuthorized
	}
	if !user.HasLibraryAccess(libraryID) {
		return nil, model.ErrNotFound
	}
	lib, err := s.ds.Library().Get(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	root, err := localPath(lib)
	if err != nil {
		return nil, err
	}
	l := &libraryFiles{lib: lib, root: root}
	if l.canManage, err = s.managesLibrary(ctx, libraryID); err != nil {
		return nil, err
	}
	others, err := s.ds.Library().GetAll(s.allLibraries(ctx))
	if err != nil {
		return nil, err
	}
	dirs := []string{conf.Server().DataFolder.String(), conf.Server().Upload.PersonalFolder.String(), conf.Server().Trash.Folder.String()}
	for _, other := range others {
		dirs = append(dirs, other.Path)
	}
	for _, dir := range dirs {
		if rel, ok := pathInside(root, dir); ok {
			l.reserved = append(l.reserved, rel)
		}
	}
	return l, nil
}

// pathInside returns dir relative to root, with slashes, if it is a folder below root.
func pathInside(root, dir string) (string, bool) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func (l *libraryFiles) abs(p string) string {
	return filepath.Join(l.root, filepath.FromSlash(p))
}

// clean checks a path sent by a client. The library itself is ".".
func (l *libraryFiles) clean(p string) (string, error) {
	p = cmp.Or(strings.Trim(p, "/"), ".")
	if !fs.ValidPath(p) || !filepath.IsLocal(filepath.FromSlash(p)) || (filepath.Separator == '\\' && strings.Contains(p, `\`)) {
		return "", fmt.Errorf("%w: invalid path %q", model.ErrValidation, p)
	}
	if p == "." {
		return p, nil
	}
	if slices.ContainsFunc(strings.Split(p, "/"), func(name string) bool { return scanner.IsHidden(name, true) }) {
		return "", model.ErrNotFound
	}
	if slices.ContainsFunc(l.reserved, func(r string) bool { return isInside(p, r) }) {
		return "", model.ErrNotFound
	}
	return p, nil
}

// cleanItem checks the path of something to change, which cannot be the library or hold a reserved folder.
func (l *libraryFiles) cleanItem(p string) (string, error) {
	p, err := l.clean(p)
	if err != nil {
		return "", err
	}
	if p == "." || slices.ContainsFunc(l.reserved, func(r string) bool { return isInside(r, p) }) {
		return "", model.ErrNotAuthorized
	}
	return p, nil
}

// isInside reports whether p is dir or below it.
func isInside(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func (s *service) Browse(ctx context.Context, libraryID int, folder string) (*Folder, error) {
	l, err := s.libraryFiles(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	folder, err = l.clean(folder)
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(l.abs(folder))
	if err != nil {
		return nil, notFound(err)
	}
	songs, err := s.songsIn(ctx, l, folder)
	if err != nil {
		return nil, err
	}

	res := &Folder{LibraryID: libraryID, CanManage: l.canManage, Entries: []FileEntry{}}
	if folder != "." {
		res.Path = folder
	}
	for _, file := range files {
		p := path.Join(folder, file.Name())
		info, err := os.Stat(l.abs(p)) // follows links
		if err != nil {
			log.Debug(ctx, "Skipping unreadable file", "path", p, err)
			continue
		}
		if scanner.IsHidden(file.Name(), info.IsDir()) || slices.Contains(l.reserved, p) {
			continue
		}
		entry := l.entry(p, file.Name(), info)
		if song, ok := songs[p]; ok && entry.Kind == FileKindSong {
			entry.Song = hidePath(ctx, song.MediaFile)
			entry.CanEdit = l.canManage || song.uploaded
		}
		res.Entries = append(res.Entries, entry)
	}
	slices.SortStableFunc(res.Entries, foldersFirst)
	return res, nil
}

func (l *libraryFiles) entry(p, name string, info fs.FileInfo) FileEntry {
	entry := FileEntry{Name: name, Path: p, Kind: FileKindOther, Size: info.Size(), ModifiedAt: info.ModTime(),
		CanEdit: l.canManage, CanDelete: l.canManage}
	if info.IsDir() {
		entry.Kind, entry.Size = FileKindFolder, 0
	} else if model.IsAudioFile(name) {
		entry.Kind = FileKindSong
	}
	return entry
}

func foldersFirst(a, b FileEntry) int {
	if (a.Kind == FileKindFolder) != (b.Kind == FileKindFolder) {
		if a.Kind == FileKindFolder {
			return -1
		}
		return 1
	}
	return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
}

type listedSong struct {
	*model.MediaFile
	uploaded bool // by the logged-in user
}

// songsIn returns the songs of a folder, without its subfolders, by path.
func (s *service) songsIn(ctx context.Context, l *libraryFiles, folder string) (map[string]listedSong, error) {
	inFolder := sqlb.And{sqlb.Eq{
		"media_file.library_id": l.lib.ID, "media_file.folder_id": model.FolderID(*l.lib, folder), "media_file.missing": false,
	}}
	mfs, err := s.ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: inFolder})
	if err != nil {
		return nil, err
	}
	songs := make(map[string]listedSong, len(mfs))
	for i := range mfs {
		songs[mfs[i].Path] = listedSong{MediaFile: &mfs[i]}
	}
	if l.canManage {
		return songs, nil
	}
	user, _ := request.UserFrom(ctx)
	own, err := s.ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: append(inFolder,
		sqlb.Expr("media_file.id in (select media_file_id from song_upload where user_id = ?)", user.ID))})
	if err != nil {
		return nil, err
	}
	for _, mf := range own {
		song := songs[mf.Path]
		song.uploaded = true
		songs[mf.Path] = song
	}
	return songs, nil
}

func notFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errors.Join(model.ErrNotFound, err)
	}
	return err
}
