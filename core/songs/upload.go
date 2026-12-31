package songs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/dustin/go-humanize"
	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/consts"
	"github.com/navidrome/navidrome/core/storage"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/metadata"
	"github.com/navidrome/navidrome/model/request"
)

type UploadRequest struct {
	FileName string
	Body     io.Reader
	Personal bool
	// LibraryID chooses the shared library. Zero means Upload.PublicLibraryID
	LibraryID int
}

type UploadStatus string

const (
	// UploadProcessing means the file is stored and waits for a scan. Uploads reports the result
	UploadProcessing UploadStatus = "processing"
	// UploadDuplicate means the library already has this file, so nothing was stored
	UploadDuplicate UploadStatus = "duplicate"
)

type UploadResult struct {
	Status    UploadStatus `json:"status"`
	UploadID  string       `json:"uploadId,omitempty"`
	SongID    string       `json:"songId,omitempty"`
	LibraryID int          `json:"libraryId"`
}

func MaxUploadSize() int64 {
	size, err := humanize.ParseBytes(conf.Server().Upload.MaxFileSize)
	if err != nil || size == 0 {
		size, _ = humanize.ParseBytes(consts.DefaultMaxSongUploadSize)
	}
	return int64(size)
}

// incomingFile is an uploaded file that is not in a library yet.
type incomingFile struct {
	path   string
	name   string
	sha256 string
	size   int64
}

func (s *service) Upload(ctx context.Context, req UploadRequest) (*UploadResult, error) {
	if !conf.Server().Upload.Enabled {
		return nil, ErrUploadDisabled
	}
	name := safeFileName(filepath.Base(filepath.ToSlash(req.FileName)))
	if !model.IsAudioFile(name) {
		return nil, fmt.Errorf("%w: %q", ErrNotAudio, name)
	}
	lib, err := s.uploadLibrary(ctx, req)
	if err != nil {
		return nil, err
	}

	dir, cleanUp, err := tempDir()
	if err != nil {
		return nil, err
	}
	defer cleanUp()
	file, err := receive(req.Body, filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	folder, err := albumFolder(ctx, lib, file)
	if err != nil {
		return nil, err
	}
	return s.store(ctx, lib, folder, file)
}

func (s *service) uploadLibrary(ctx context.Context, req UploadRequest) (*model.Library, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return nil, model.ErrNotAuthorized
	}
	if req.Personal {
		return s.personalLibrary(ctx, user)
	}
	libraryID := req.LibraryID
	if libraryID == 0 {
		libraryID = conf.Server().Upload.PublicLibraryID
	}
	if !user.HasLibraryAccess(libraryID) {
		return nil, model.ErrNotAuthorized
	}
	lib, err := s.ds.Library().Get(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	if lib.IsPersonal() {
		return nil, model.ErrNotAuthorized
	}
	return lib, nil
}

func receive(body io.Reader, dst string) (*incomingFile, error) {
	out, err := os.Create(dst)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	limit := MaxUploadSize()
	size, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(body, limit+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return nil, fmt.Errorf("receiving file: %w", err)
	}
	if size > limit {
		return nil, ErrTooLarge
	}
	return &incomingFile{path: dst, name: filepath.Base(dst), sha256: hex.EncodeToString(hash.Sum(nil)), size: size}, nil
}

// albumFolder returns where the file belongs in the library, from its tags: "Album Artist/Album".
// It also proves that the scanner will be able to read the file.
func albumFolder(ctx context.Context, lib *model.Library, file *incomingFile) (string, error) {
	store, err := storage.For(filepath.Dir(file.path))
	if err != nil {
		return "", err
	}
	fsys, err := store.FS()
	if err != nil {
		return "", err
	}
	infos, err := fsys.ReadTags(file.name)
	if err != nil {
		return "", err
	}
	info, ok := infos[file.name]
	if !ok || info.AudioProperties.Duration <= 0 {
		return "", fmt.Errorf("%w: %q", ErrNotAudio, file.name)
	}
	mf := metadata.New(file.name, info).ToMediaFile(ctx, *lib, "")
	return path.Join(safeName(mf.AlbumArtist), safeName(mf.Album)), nil
}

func (s *service) store(ctx context.Context, lib *model.Library, folder string, file *incomingFile) (*UploadResult, error) {
	root, err := localPath(lib)
	if err != nil {
		return nil, err
	}
	s.files.Lock()
	defer s.files.Unlock()

	copies, err := s.findCopies(ctx, file)
	if err != nil {
		return nil, fmt.Errorf("looking for copies of the file: %w", err)
	}
	for _, c := range copies {
		if c.libraryID == lib.ID {
			return &UploadResult{Status: UploadDuplicate, UploadID: c.uploadID, SongID: c.songID, LibraryID: lib.ID}, nil
		}
	}

	dst, err := freePath(filepath.Join(root, filepath.FromSlash(folder), file.name))
	if err != nil {
		return nil, err
	}
	scanFolder := newestFolder(root, folder)
	if lib.LastScanAt.IsZero() {
		scanFolder = "" // The first scan of a library must start at its root
	}
	if err := place(ctx, file, copies, dst); err != nil {
		return nil, fmt.Errorf("storing file: %w", err)
	}

	user, _ := request.UserFrom(ctx)
	upload := &model.SongUpload{UserID: user.ID, LibraryID: lib.ID, Path: path.Join(folder, filepath.Base(dst)), SHA256: file.sha256, Size: file.size}
	err = s.withTx(ctx, "record upload", func(tx model.DataStore) error { return tx.SongUpload().Add(ctx, upload) })
	if err != nil {
		_ = os.Remove(dst)
		return nil, fmt.Errorf("recording upload: %w", err)
	}
	log.Info(ctx, "Stored uploaded song", "user", user.UserName, "library", lib.Name, "path", upload.Path)
	s.importer.scan(ctx, model.ScanTarget{LibraryID: lib.ID, FolderPath: scanFolder}, func(ctx context.Context, err error) {
		s.finishUpload(ctx, upload, err)
	})
	return &UploadResult{Status: UploadProcessing, UploadID: upload.ID, LibraryID: lib.ID}, nil
}

// newestFolder returns the topmost part of folder that does not exist yet, or folder itself. Scanning from
// there also imports the parent folders, which artwork needs.
func newestFolder(root, folder string) string {
	parent := path.Dir(folder)
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(parent))); err != nil {
		return parent
	}
	return folder
}

// place moves the file to dst, or shares the disk space of a copy that another library already has.
func place(ctx context.Context, file *incomingFile, copies []fileCopy, dst string) error {
	if err := makeDir(filepath.Dir(dst)); err != nil {
		return err
	}
	for _, c := range copies {
		err := os.Link(c.path, dst)
		if err == nil {
			return nil
		}
		// Expected when the libraries are on different disks
		log.Debug(ctx, "Could not hard link the uploaded file to its copy", "copy", c.path, "path", dst, err)
	}
	return moveFile(file.path, dst)
}

type fileCopy struct {
	libraryID int
	path      string
	songID    string
	uploadID  string
}

// findCopies returns the files with the same content, in every library. Only files of the same size are read.
func (s *service) findCopies(ctx context.Context, file *incomingFile) ([]fileCopy, error) {
	ctx = s.allLibraries(ctx)
	pending, err := s.ds.SongUpload().FindPending(ctx, file.sha256)
	if err != nil {
		return nil, err
	}
	var copies []fileCopy
	for _, u := range pending {
		root, err := s.ds.Library().GetPath(ctx, u.LibraryID)
		if err != nil {
			return nil, err
		}
		copies = append(copies, fileCopy{libraryID: u.LibraryID, path: filepath.Join(root, filepath.FromSlash(u.Path)), uploadID: u.ID})
	}
	sameSize, err := s.ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: sqlb.Eq{"media_file.size": file.size, "media_file.missing": false}})
	if err != nil {
		return nil, err
	}
	for _, mf := range sameSize {
		// Linking to a symlink would share the link, not the file
		realPath, err := filepath.EvalSymlinks(mf.AbsolutePath())
		if err != nil {
			continue
		}
		if hash, err := hashFile(realPath); err == nil && hash == file.sha256 {
			copies = append(copies, fileCopy{libraryID: mf.LibraryID, path: realPath, songID: mf.ID})
		}
	}
	return copies, nil
}

func (s *service) finishUpload(ctx context.Context, upload *model.SongUpload, scanErr error) {
	songID, err := s.songAt(ctx, upload.LibraryID, upload.Path)
	msg := ""
	if songID == "" {
		msg = "The file was stored, but the scanner did not import it"
		log.Error(ctx, "Uploaded song was not imported", "libraryID", upload.LibraryID, "path", upload.Path, errors.Join(err, scanErr))
	}
	err = s.withTx(ctx, "save upload result", func(tx model.DataStore) error {
		return tx.SongUpload().SetResult(ctx, upload.ID, songID, msg)
	})
	if err != nil {
		log.Error(ctx, "Could not save the result of an upload", "id", upload.ID, err)
	}
}

func (s *service) songAt(ctx context.Context, libraryID int, path string) (string, error) {
	mfs, err := s.ds.MediaFile().GetAll(s.allLibraries(ctx), model.QueryOptions{
		Filters: sqlb.Eq{"media_file.library_id": libraryID, "media_file.path": path, "media_file.missing": false},
	})
	if err != nil || len(mfs) == 0 {
		return "", err
	}
	return mfs[0].ID, nil
}

func (s *service) Uploads(ctx context.Context, offset, limit int) (model.SongUploads, error) {
	user, ok := request.UserFrom(ctx)
	if !ok {
		return nil, model.ErrNotAuthorized
	}
	uploads, err := s.ds.SongUpload().GetForUser(ctx, user.ID, offset, limit)
	if err != nil {
		return nil, err
	}
	for i := range uploads {
		u := &uploads[i]
		if u.MediaFileID != "" || u.Error != "" {
			continue
		}
		// The server may have stopped before the scan ended. A later scan imports the file anyway
		songID, err := s.songAt(ctx, u.LibraryID, u.Path)
		if err != nil {
			return nil, err
		}
		if songID != "" {
			err := s.withTx(ctx, "save upload result", func(tx model.DataStore) error { return tx.SongUpload().SetResult(ctx, u.ID, songID, "") })
			if err != nil {
				return nil, err
			}
			u.MediaFileID = songID
		}
	}
	return uploads, nil
}
