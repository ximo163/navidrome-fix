// Package songs lets users manage the music files behind their songs: upload, edit, and move to the trash.
package songs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/core"
	"github.com/navidrome/navidrome/core/auth"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
)

var (
	ErrUploadDisabled = errors.New("uploads are disabled")
	ErrTooLarge       = errors.New("file is too large")
	ErrNotAudio       = errors.New("not a supported audio file")
	ErrReadOnly       = errors.New("the server cannot write to this library folder")
	ErrFileExists     = errors.New("a file with this name already exists")
	ErrScanning       = errors.New("a library scan is running, try again later")
	ErrOtherDisk      = errors.New("folders cannot be moved to another disk, move their files instead")
	ErrUnsafeEdit     = errors.New("this file cannot be changed without losing other information in it")
)

// LibraryInfo tells a client which libraries hold its own songs and which are shared.
type LibraryInfo struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Personal bool   `json:"personal"`
	Mine     bool   `json:"mine"`
}

// Access is what the logged-in user may do with a song.
type Access struct {
	CanEdit   bool `json:"canEdit"`
	CanDelete bool `json:"canDelete"`
}

type Service interface {
	Libraries(ctx context.Context) ([]LibraryInfo, error)
	Access(ctx context.Context, songID string) (Access, error)

	Upload(ctx context.Context, req UploadRequest) (*UploadResult, error)
	Uploads(ctx context.Context, offset, limit int) (model.SongUploads, error)
	Edit(ctx context.Context, songID string, edit Edit) (*model.MediaFile, error)

	Browse(ctx context.Context, libraryID int, folder string) (*Folder, error)
	CreateFolder(ctx context.Context, libraryID int, parent, name string) error
	Rename(ctx context.Context, libraryID int, path, name string) error
	Move(ctx context.Context, libraryID int, paths []string, folder string) error
	Delete(ctx context.Context, libraryID int, paths []string) error

	MoveToTrash(ctx context.Context, songIDs ...string) error
	Trash(ctx context.Context) ([]TrashEntry, error)
	Restore(ctx context.Context, trashID string) (*model.MediaFile, error)
	// Purge deletes these items for good, or everything the user can see in the trash if there are none
	Purge(ctx context.Context, trashIDs ...string) error
}

type service struct {
	ds       model.DataStore
	watcher  core.Watcher
	importer *importer
	// files serializes the changes this service makes to the library folders
	files sync.Mutex
}

func New(ds model.DataStore, scanner model.Scanner, watcher core.Watcher) Service {
	return &service{ds: ds, watcher: watcher, importer: &importer{scanner: scanner}}
}

func (s *service) Libraries(ctx context.Context) ([]LibraryInfo, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return nil, model.ErrNotAuthorized
	}
	libs, err := s.ds.User().GetUserLibraries(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	infos := make([]LibraryInfo, 0, len(libs))
	for _, lib := range libs {
		infos = append(infos, LibraryInfo{ID: lib.ID, Name: lib.Name, Personal: lib.IsPersonal(), Mine: lib.OwnerID == user.ID})
	}
	return infos, nil
}

func (s *service) Access(ctx context.Context, songID string) (Access, error) {
	_, access, err := s.songAccess(ctx, songID)
	return access, err
}

// songAccess returns ErrNotFound for songs in libraries the user cannot see.
func (s *service) songAccess(ctx context.Context, songID string) (*model.MediaFile, Access, error) {
	mf, err := s.ds.MediaFile().Get(ctx, songID)
	if err != nil {
		return nil, Access{}, err
	}
	canDelete, err := s.managesLibrary(ctx, mf.LibraryID)
	if err != nil {
		return nil, Access{}, err
	}
	access := Access{CanEdit: canDelete, CanDelete: canDelete}
	if !access.CanEdit {
		user, _ := request.UserFrom(ctx)
		access.CanEdit, err = s.ds.SongUpload().IsUploader(ctx, user.ID, mf.ID)
	}
	return mf, access, err
}

// managesLibrary reports whether the user may delete songs from the library: users manage their
// personal library, and only admins manage shared ones.
func (s *service) managesLibrary(ctx context.Context, libraryID int) (bool, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return false, model.ErrNotAuthorized
	}
	if user.IsAdmin {
		return true, nil
	}
	lib, err := s.ds.Library().Get(ctx, libraryID)
	if err != nil {
		return false, err
	}
	return lib.OwnerID == user.ID, nil
}

// personalLibrary returns the user's own library, creating it on first use.
func (s *service) personalLibrary(ctx context.Context, user model.User) (*model.Library, error) {
	s.files.Lock()
	defer s.files.Unlock()

	libs, err := s.ds.Library().GetAll(ctx, model.QueryOptions{Filters: sqlb.Eq{"owner_id": user.ID}})
	if err != nil {
		return nil, err
	}
	if len(libs) > 0 {
		return &libs[0], nil
	}

	root, err := filepath.Abs(conf.Server().Upload.PersonalFolder.String())
	if err != nil {
		return nil, fmt.Errorf("resolving personal library folder: %w", err)
	}
	// The id keeps names that sanitize to the same text apart
	dir := filepath.Join(root, safeName(user.UserName)+"-"+user.ID)
	if err := makeDir(dir); err != nil {
		return nil, err
	}
	lib := &model.Library{Name: user.UserName + " (personal)", Path: dir, OwnerID: user.ID}
	err = s.withTx(ctx, "create personal library", func(tx model.DataStore) error {
		lib.ID = 0 // Set by an attempt that was rolled back
		if err := tx.Library().Put(ctx, lib); err != nil {
			return err
		}
		if user.IsAdmin {
			return nil // Put gives an admin access
		}
		current, err := tx.User().GetUserLibraries(ctx, user.ID)
		if err != nil {
			return err
		}
		return tx.User().SetUserLibraries(ctx, user.ID, append(current.IDs(), lib.ID))
	})
	if err != nil {
		return nil, fmt.Errorf("creating personal library: %w", err)
	}
	log.Info(ctx, "Created personal library", "user", user.UserName, "libraryID", lib.ID, "path", lib.Path)
	if err := s.watcher.Watch(ctx, lib); err != nil {
		log.Warn(ctx, "Could not watch new personal library", "libraryID", lib.ID, "path", lib.Path, err)
	}
	return lib, nil
}

// localPath returns the folder of a library, which must be a plain folder for this service to change it.
func localPath(lib *model.Library) (string, error) {
	if strings.Contains(lib.Path, "://") {
		return "", fmt.Errorf("%w: library %s", ErrReadOnly, strconv.Itoa(lib.ID))
	}
	return lib.Path, nil
}

// songLibrary returns the song's library and its folder.
func (s *service) songLibrary(ctx context.Context, mf *model.MediaFile) (*model.Library, string, error) {
	lib, err := s.ds.Library().Get(ctx, mf.LibraryID)
	if err != nil {
		return nil, "", err
	}
	root, err := localPath(lib)
	return lib, root, err
}

// allLibraries lets a lookup see files the user cannot. Its results must not reach the user.
func (s *service) allLibraries(ctx context.Context) context.Context {
	return auth.WithAdminUser(ctx, s.ds)
}

// hidePath blanks the server path, as the REST repositories do for users who are not admins.
func hidePath(ctx context.Context, mf *model.MediaFile) *model.MediaFile {
	if user, _ := request.UserFrom(ctx); !user.IsAdmin {
		mf.LibraryPath = ""
	}
	return mf
}
