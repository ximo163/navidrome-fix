package songs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/navidrome/navidrome/conf"
)

// maxNameBytes leaves room for a " (2)" suffix within the 255 bytes most file systems allow.
const maxNameBytes = 200

// safeName turns text from tags or clients into one file or folder name that is valid on every OS.
func safeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	// The scanner skips names that start with a dot, and Windows drops dots and spaces at the end
	name = strings.TrimLeft(name, ". ")
	name = strings.TrimRight(truncate(name, maxNameBytes), ". ")
	if name == "" {
		return "_"
	}
	return name
}

func safeFileName(name string) string {
	ext := filepath.Ext(name)
	return truncate(safeName(strings.TrimSuffix(name, ext)), maxNameBytes-len(ext)) + ext
}

func truncate(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// freePath returns path, or path with a number added when there is already a file.
func freePath(path string) (string, error) {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for n := 2; ; n++ {
		_, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		path = fmt.Sprintf("%s (%d)%s", base, n, ext)
	}
}

func makeDir(dir string) error {
	return writeError(os.MkdirAll(dir, os.ModePerm))
}

// moveFile moves src to dst, replacing it. It also works when they are on different disks.
func moveFile(src, dst string) error {
	if err := makeDir(filepath.Dir(dst)); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	if err := os.Remove(src); err != nil {
		return errors.Join(writeError(err), os.Remove(dst))
	}
	return nil
}

// copyFile writes to a hidden file first, so a scan never sees half a song.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".navidrome-*.tmp")
	if err != nil {
		return writeError(err)
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		return writeError(err)
	}
	// Temporary files are private, but songs must be as readable as the original
	if err := os.Chmod(out.Name(), info.Mode().Perm()); err != nil {
		return writeError(err)
	}
	if err := os.Chtimes(out.Name(), info.ModTime(), info.ModTime()); err != nil {
		return writeError(err)
	}
	return writeError(os.Rename(out.Name(), dst))
}

func writeError(err error) error {
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return fmt.Errorf("%w: %w", ErrReadOnly, err)
	}
	return err
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// tempDir returns a new folder for a file that is not ready to enter a library, and its clean-up.
func tempDir() (string, func(), error) {
	root, err := conf.Server().DataFolder.Path()
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(root, "incoming-*")
	if err != nil {
		return "", nil, writeError(err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}
