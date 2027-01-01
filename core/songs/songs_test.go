package songs_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/navidrome/navidrome/conf"
	"github.com/navidrome/navidrome/core/artwork"
	"github.com/navidrome/navidrome/core/audiohash"
	"github.com/navidrome/navidrome/core/metrics"
	"github.com/navidrome/navidrome/core/playlists"
	"github.com/navidrome/navidrome/core/songs"
	"github.com/navidrome/navidrome/db"
	"github.com/navidrome/navidrome/db/sqlb"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/model/request"
	"github.com/navidrome/navidrome/persistence"
	"github.com/navidrome/navidrome/persistence/persistencetest"
	"github.com/navidrome/navidrome/scanner"
	"github.com/navidrome/navidrome/server/events"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.senan.xyz/taglib"
)

type noopWatcher struct{}

func (noopWatcher) Watch(context.Context, *model.Library) error { return nil }
func (noopWatcher) StopWatching(context.Context, int) error     { return nil }

var _ = Describe("Service", func() {
	var (
		service           songs.Service
		scan              model.Scanner
		ds                model.DataStore
		admin, ana, bob   context.Context
		publicDir, dataFs string
	)

	// as returns the context of a request by the user, with the libraries the user has at this moment.
	as := func(id string) context.Context {
		GinkgoHelper()
		user, err := ds.User().Get(GinkgoT().Context(), id)
		Expect(err).ToNot(HaveOccurred())
		return request.WithUser(GinkgoT().Context(), *user)
	}
	refreshUsers := func() {
		GinkgoHelper()
		admin, ana, bob = as("admin"), as("ana"), as("bob")
	}

	BeforeEach(func() {
		publicDir, dataFs = GinkgoT().TempDir(), GinkgoT().TempDir()
		conf.Update(func(c *conf.Options) {
			c.DevExternalScanner = false
			c.DataFolder = conf.NewDir(dataFs)
			c.Upload.PersonalFolder = conf.NewDir(filepath.Join(dataFs, "personal"))
			c.Trash.Folder = conf.NewDir(filepath.Join(dataFs, "trash"))
		})
		ds = persistence.New(db.Db())
		root := request.WithUser(GinkgoT().Context(), model.User{ID: "admin", IsAdmin: true})
		for _, u := range []model.User{
			{ID: "admin", UserName: "admin", IsAdmin: true, NewPassword: "x"},
			{ID: "ana", UserName: "ana", NewPassword: "x"},
			{ID: "bob", UserName: "bob", NewPassword: "x"},
		} {
			Expect(ds.User().Put(root, &u)).To(Succeed())
		}
		persistencetest.SetLibraries(root, ds, publicDir)
		refreshUsers()
		scan = scanner.New(root, ds, events.NoopBroker(), playlists.NewPlaylists(ds, artwork.NewUploader(ds)), metrics.NewNoopInstance())
		service = songs.New(ds, scan, noopWatcher{})
	})

	// audio returns an MP3 with these tags. Songs with different titles have different content.
	audio := func(title, artist, album string) []byte {
		GinkgoHelper()
		data, err := os.ReadFile("tests/fixtures/no_replaygain.mp3")
		Expect(err).ToNot(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "song.mp3")
		Expect(os.WriteFile(file, data, 0600)).To(Succeed())
		Expect(taglib.WriteTags(file, map[string][]string{
			taglib.Title: {title}, taglib.Artist: {artist}, taglib.AlbumArtist: {artist}, taglib.Album: {album},
		}, taglib.Clear)).To(Succeed())
		data, err = os.ReadFile(file)
		Expect(err).ToNot(HaveOccurred())
		return data
	}

	upload := func(ctx context.Context, name string, data []byte, personal bool) *songs.UploadResult {
		GinkgoHelper()
		res, err := service.Upload(ctx, songs.UploadRequest{FileName: name, Body: bytes.NewReader(data), Personal: personal})
		Expect(err).ToNot(HaveOccurred())
		return res
	}

	// imported waits for the scan of an upload and returns the song.
	imported := func(res *songs.UploadResult) *model.MediaFile {
		GinkgoHelper()
		Expect(res.Status).To(Equal(songs.UploadProcessing))
		var up *model.SongUpload
		Eventually(func(g Gomega) {
			var err error
			up, err = ds.SongUpload().Get(admin, res.UploadID)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(up.MediaFileID + up.Error).ToNot(BeEmpty())
		}).WithTimeout(30 * time.Second).WithPolling(50 * time.Millisecond).Should(Succeed())
		Expect(up.Error).To(BeEmpty())
		refreshUsers()
		mf, err := ds.MediaFile().Get(admin, up.MediaFileID)
		Expect(err).ToNot(HaveOccurred())
		return mf
	}

	// scanAll waits for the scan that a change started in the background, so it runs after it.
	scanAll := func(full bool) {
		GinkgoHelper()
		Eventually(func() error {
			_, err := scan.ScanAll(admin, full)
			return err
		}).WithTimeout(30 * time.Second).WithPolling(50 * time.Millisecond).Should(Succeed())
	}

	songsOf := func(ctx context.Context, filters ...sqlb.Sqlizer) model.MediaFiles {
		GinkgoHelper()
		cond := append(sqlb.And{sqlb.Eq{"media_file.missing": false}}, filters...)
		mfs, err := ds.MediaFile().GetAll(ctx, model.QueryOptions{Filters: cond, Sort: "title"})
		Expect(err).ToNot(HaveOccurred())
		return mfs
	}

	fileInfo := func(mf *model.MediaFile) os.FileInfo {
		GinkgoHelper()
		info, err := os.Stat(mf.AbsolutePath())
		Expect(err).ToNot(HaveOccurred())
		return info
	}

	Describe("Upload", func() {
		It("stores a personal song by album, where only its owner sees it", func() {
			song := imported(upload(ana, "one.mp3", audio("One", "Artist", "Album"), true))

			Expect(song.Title).To(Equal("One"))
			Expect(song.Path).To(Equal("Artist/Album/one.mp3"))
			Expect(songsOf(ana)).To(HaveLen(1))
			Expect(songsOf(bob)).To(BeEmpty())
			Expect(songsOf(admin)).To(HaveLen(1))
		})

		It("stores the same file once for two users", func() {
			data := audio("Same", "Artist", "Album")
			anas := imported(upload(ana, "a.mp3", data, true))
			bobs := imported(upload(bob, "b.mp3", data, true))

			Expect(bobs.ID).ToNot(Equal(anas.ID))
			Expect(os.SameFile(fileInfo(anas), fileInfo(bobs))).To(BeTrue(), "the files should share their disk space")
			Expect(songsOf(ana)).To(HaveLen(1))
			Expect(songsOf(bob)).To(HaveLen(1))
		})

		It("returns the existing song when the library already has the file", func() {
			data := audio("Same", "Artist", "Album")
			song := imported(upload(ana, "a.mp3", data, false))

			res := upload(bob, "other name.mp3", data, false)
			Expect(res.Status).To(Equal(songs.UploadDuplicate))
			Expect(res.SongID).To(Equal(song.ID))
			Expect(songsOf(bob)).To(HaveLen(1))
		})

		It("keeps different files with the same name", func() {
			imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), true))
			second := imported(upload(ana, "a.mp3", audio("Two", "Artist", "Album"), true))
			Expect(second.Path).To(Equal("Artist/Album/a (2).mp3"))
		})

		It("keeps names from tags and clients inside the library", func() {
			song := imported(upload(ana, "../../evil.mp3", audio("Evil", "../..", "a/b"), true))
			lib, err := ds.Library().Get(admin, song.LibraryID)
			Expect(err).ToNot(HaveOccurred())
			Expect(song.Path).To(HaveSuffix("/evil.mp3"))
			Expect(strings.Split(song.Path, "/")).To(HaveLen(3))
			Expect(filepath.Join(lib.Path, filepath.FromSlash(song.Path))).To(BeAnExistingFile())
		})

		It("refuses files that are not audio, whatever their name", func() {
			for _, name := range []string{"notes.txt", "fake.mp3"} {
				_, err := service.Upload(ana, songs.UploadRequest{FileName: name, Body: strings.NewReader("not a song"), Personal: true})
				Expect(err).To(MatchError(songs.ErrNotAudio), name)
			}
		})

		It("refuses files over the size limit", func() {
			conf.Update(func(c *conf.Options) { c.Upload.MaxFileSize = "1KB" })
			_, err := service.Upload(ana, songs.UploadRequest{FileName: "a.mp3", Body: bytes.NewReader(audio("One", "A", "B")), Personal: true})
			Expect(err).To(MatchError(songs.ErrTooLarge))
			Expect(filepath.Glob(filepath.Join(dataFs, "incoming-*"))).To(BeEmpty(), "the partial file should be removed")
		})

		It("refuses a shared upload into another user's personal library", func() {
			bobs := imported(upload(bob, "a.mp3", audio("One", "Artist", "Album"), true))
			_, err := service.Upload(admin, songs.UploadRequest{FileName: "b.mp3", Body: bytes.NewReader(audio("Two", "A", "B")), LibraryID: bobs.LibraryID})
			Expect(err).To(MatchError(model.ErrNotAuthorized))
		})
	})

	Describe("Access", func() {
		It("lets the uploader edit a shared song, and only admins delete it", func() {
			song := imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), false))
			Expect(service.Access(ana, song.ID)).To(Equal(songs.Access{CanEdit: true}))
			Expect(service.Access(bob, song.ID)).To(Equal(songs.Access{}))
			Expect(service.Access(admin, song.ID)).To(Equal(songs.Access{CanEdit: true, CanDelete: true}))

			Expect(service.MoveToTrash(ana, song.ID)).To(MatchError(model.ErrNotAuthorized))
			_, err := service.Edit(bob, song.ID, songs.Edit{Title: new("Mine")})
			Expect(err).To(MatchError(model.ErrNotAuthorized))
		})

		It("keeps the songs of a deleted user away from the others", func() {
			song := imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), true))
			Expect(ds.User().Delete(admin, "ana")).To(Succeed())
			_, err := service.Access(bob, song.ID)
			Expect(err).To(MatchError(model.ErrNotFound))
			Expect(service.Access(admin, song.ID)).To(Equal(songs.Access{CanEdit: true, CanDelete: true}))
		})

		It("lets users manage their personal songs, and hides them from others", func() {
			song := imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), true))
			Expect(service.Access(ana, song.ID)).To(Equal(songs.Access{CanEdit: true, CanDelete: true}))
			_, err := service.Access(bob, song.ID)
			Expect(err).To(MatchError(model.ErrNotFound))
		})
	})

	Describe("Edit", func() {
		It("keeps everybody's stars and playlists when a song is renamed", func() {
			song := imported(upload(ana, "old.mp3", audio("Old", "Artist", "Album"), false))
			Expect(ds.MediaFile().SetStar(bob, true, song.ID)).To(Succeed())
			playlist := &model.Playlist{Name: "Bob's", OwnerID: "bob"}
			Expect(ds.Playlist().Put(bob, playlist)).To(Succeed())
			Expect(ds.Playlist().Tracks(bob, playlist.ID, false).Add(bob, []string{song.ID})).To(Equal(1))

			edited, err := service.Edit(ana, song.ID, songs.Edit{Title: new("New"), Artist: new("Other"), FileName: new("new")})
			Expect(err).ToNot(HaveOccurred())
			Expect(edited.ID).To(Equal(song.ID))
			Expect(edited.Title).To(Equal("New"))
			Expect(edited.Artist).To(Equal("Other"))
			Expect(edited.Path).To(Equal("Artist/Album/new.mp3"))

			// A full scan would undo a rename that the database does not know about
			scanAll(true)
			mfs := songsOf(bob)
			Expect(mfs).To(HaveLen(1))
			Expect(mfs[0].ID).To(Equal(song.ID))
			Expect(mfs[0].Starred).To(BeTrue())
			tracks, err := ds.Playlist().Tracks(bob, playlist.ID, false).GetAll(bob)
			Expect(err).ToNot(HaveOccurred())
			Expect(tracks).To(HaveLen(1))
			Expect(tracks[0].Title).To(Equal("New"))
		})

		It("leaves the star on an album that keeps other songs", func() {
			one := imported(upload(ana, "1.mp3", audio("One", "Artist", "Album"), false))
			two := imported(upload(ana, "2.mp3", audio("Two", "Artist", "Album"), false))
			Expect(ds.Album().SetStar(bob, true, one.AlbumID)).To(Succeed())

			edited, err := service.Edit(ana, two.ID, songs.Edit{Album: new("Another")})
			Expect(err).ToNot(HaveOccurred())
			Expect(edited.AlbumID).ToNot(Equal(one.AlbumID))

			album, err := ds.Album().Get(bob, one.AlbumID)
			Expect(err).ToNot(HaveOccurred())
			Expect(album.Starred).To(BeTrue())
		})

		It("moves the star with an album that is renamed as a whole", func() {
			one := imported(upload(ana, "1.mp3", audio("One", "Artist", "Album"), false))
			Expect(ds.Album().SetStar(bob, true, one.AlbumID)).To(Succeed())

			edited, err := service.Edit(ana, one.ID, songs.Edit{Album: new("Another")})
			Expect(err).ToNot(HaveOccurred())
			album, err := ds.Album().Get(bob, edited.AlbumID)
			Expect(err).ToNot(HaveOccurred())
			Expect(album.Starred).To(BeTrue())
		})

		It("does not change another user's copy of the same file", func() {
			data := audio("Same", "Artist", "Album")
			anas := imported(upload(ana, "a.mp3", data, true))
			bobs := imported(upload(bob, "a.mp3", data, true))

			_, err := service.Edit(ana, anas.ID, songs.Edit{Title: new("Changed")})
			Expect(err).ToNot(HaveOccurred())
			Expect(os.ReadFile(bobs.AbsolutePath())).To(Equal(data))
		})

		It("refuses a file name that is taken", func() {
			one := imported(upload(ana, "1.mp3", audio("One", "Artist", "Album"), true))
			imported(upload(ana, "2.mp3", audio("Two", "Artist", "Album"), true))
			_, err := service.Edit(ana, one.ID, songs.Edit{FileName: new("2.mp3")})
			Expect(err).To(MatchError(songs.ErrFileExists))
		})
	})

	Describe("Trash", func() {
		var song *model.MediaFile
		BeforeEach(func() {
			song = imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), false))
			Expect(ds.MediaFile().SetStar(bob, true, song.ID)).To(Succeed())
		})

		trashed := func() songs.TrashEntry {
			GinkgoHelper()
			entries, err := service.Trash(admin)
			Expect(err).ToNot(HaveOccurred())
			Expect(entries).To(HaveLen(1))
			return entries[0]
		}

		It("keeps the folder structure in the trash, and the stars after a restore", func() {
			Expect(service.MoveToTrash(admin, song.ID)).To(Succeed())
			Expect(songsOf(bob)).To(BeEmpty())
			Expect(song.AbsolutePath()).ToNot(BeAnExistingFile())
			Expect(filepath.Join(dataFs, "trash", "Music Library", "Artist", "Album", "a.mp3")).To(BeAnExistingFile())

			// Scans must neither forget the song nor confuse it with another
			scanAll(true)

			restored, err := service.Restore(admin, trashed().ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(restored.ID).To(Equal(song.ID))
			Expect(restored.Path).To(Equal("Artist/Album/a.mp3"))
			mfs := songsOf(bob)
			Expect(mfs).To(HaveLen(1))
			Expect(mfs[0].Starred).To(BeTrue())
			Expect(service.Trash(admin)).To(BeEmpty())
		})

		It("does not confuse a new file with a trashed one of the same name", func() {
			Expect(service.MoveToTrash(admin, song.ID)).To(Succeed())
			other := imported(upload(ana, "a.mp3", audio("Two", "Artist", "Album"), false))
			Expect(other.ID).ToNot(Equal(song.ID))

			restored, err := service.Restore(admin, trashed().ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(restored.ID).To(Equal(song.ID))
			Expect(restored.Title).To(Equal("One"))
			Expect(restored.Path).To(Equal("Artist/Album/a (2).mp3"))
			Expect(songsOf(bob)).To(HaveLen(2))
		})

		It("does not hand the stars of a shared song to a user's private copy", func() {
			data, err := os.ReadFile(song.AbsolutePath())
			Expect(err).ToNot(HaveOccurred())
			private := imported(upload(ana, "a.mp3", data, true))

			// Removed behind the server's back, so the scanner looks for where the file went
			Expect(os.Remove(song.AbsolutePath())).To(Succeed())
			scanAll(false)

			mfs := songsOf(ana)
			Expect(mfs).To(HaveLen(1))
			Expect(mfs[0].ID).To(Equal(private.ID))
		})

		It("survives the clean-up of missing files", func() {
			Expect(service.MoveToTrash(admin, song.ID)).To(Succeed())
			Expect(ds.MediaFile().DeleteAllMissing(admin)).To(BeZero())
			Expect(trashed().Song.ID).To(Equal(song.ID))
		})

		It("purges the file and the song", func() {
			Expect(service.MoveToTrash(admin, song.ID)).To(Succeed())
			Expect(service.Purge(admin, trashed().ID)).To(Succeed())

			Expect(filepath.Join(dataFs, "trash", "Music Library", "Artist", "Album", "a.mp3")).ToNot(BeAnExistingFile())
			_, err := ds.MediaFile().Get(admin, song.ID)
			Expect(err).To(MatchError(model.ErrNotFound))
		})

		It("shows users only what they deleted from their own library", func() {
			private := imported(upload(ana, "p.mp3", audio("Private", "Artist", "Album"), true))
			Expect(service.MoveToTrash(admin, song.ID)).To(Succeed())
			shared := trashed().ID
			Expect(service.MoveToTrash(ana, private.ID)).To(Succeed())

			entries, err := service.Trash(ana)
			Expect(err).ToNot(HaveOccurred())
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Song.ID).To(Equal(private.ID))
			Expect(service.Trash(bob)).To(BeEmpty())
			Expect(service.Purge(bob, shared)).To(MatchError(model.ErrNotFound))
		})
	})

	// withAudio returns the MP3 with another recording, but the same tags and size.
	withAudio := func(data []byte, n byte) []byte {
		data = bytes.Clone(data)
		data[len(data)-1000] = n
		return data
	}

	Describe("Songs changed outside the server", func() {
		put := func(name string, data []byte) {
			GinkgoHelper()
			file := filepath.Join(publicDir, filepath.FromSlash(name))
			Expect(os.MkdirAll(filepath.Dir(file), 0755)).To(Succeed())
			Expect(os.WriteFile(file, data, 0600)).To(Succeed())
		}
		remove := func(name string) {
			GinkgoHelper()
			Expect(os.Remove(filepath.Join(publicDir, filepath.FromSlash(name)))).To(Succeed())
		}
		songAt := func(ctx context.Context, name string) model.MediaFile {
			GinkgoHelper()
			mfs := songsOf(ctx, sqlb.Eq{"media_file.path": name})
			Expect(mfs).To(HaveLen(1), name)
			return mfs[0]
		}
		star := func(ctx context.Context, name string) string {
			GinkgoHelper()
			id := songAt(ctx, name).ID
			Expect(ds.MediaFile().SetStar(ctx, true, id)).To(Succeed())
			Expect(audiohash.Update(GinkgoT().Context(), ds)).To(Succeed())
			return id
		}

		It("keeps the star of a song that was moved, renamed and retagged at once", func() {
			put("Old/one.mp3", audio("One", "Artist", "Album"))
			scanAll(false)
			id := star(bob, "Old/one.mp3")

			remove("Old/one.mp3")
			put("New/uno.mp3", audio("Uno", "Someone else", "Another album"))
			scanAll(false)

			song := songAt(bob, "New/uno.mp3")
			Expect(song.ID).To(Equal(id))
			Expect(song.Title).To(Equal("Uno"))
			Expect(song.Starred).To(BeTrue())
			Expect(songsOf(bob)).To(HaveLen(1))
		})

		It("keeps the star of a song that was copied, and only deleted from the old place after a scan", func() {
			data := audio("One", "Artist", "Album")
			put("Old/one.mp3", data)
			scanAll(false)
			id := star(bob, "Old/one.mp3")
			Expect(ds.MediaFile().IncPlayCount(ana, id, time.Now())).To(Succeed())

			put("New/one.mp3", data)
			scanAll(false)
			Expect(songsOf(bob)).To(HaveLen(2))
			star(ana, "New/one.mp3")

			remove("Old/one.mp3")
			scanAll(false)

			Expect(songsOf(bob)).To(HaveLen(1))
			Expect(songAt(bob, "New/one.mp3").ID).To(Equal(id))
			Expect(songAt(bob, "New/one.mp3").Starred).To(BeTrue())
			anas := songAt(ana, "New/one.mp3")
			Expect(anas.Starred).To(BeTrue(), "the star on the copy")
			Expect(anas.PlayCount).To(Equal(int64(1)), "the play of the original")
		})

		It("does not swap songs that have the same name, tags and size", func() {
			data := audio("Track", "Artist", "Album")
			put("a/01.mp3", withAudio(data, 1))
			put("b/01.mp3", withAudio(data, 2))
			scanAll(false)
			id := star(bob, "a/01.mp3")

			remove("a/01.mp3")
			remove("b/01.mp3")
			put("x/01.mp3", withAudio(data, 2))
			put("y/01.mp3", withAudio(data, 1))
			scanAll(false)

			Expect(songAt(bob, "y/01.mp3").ID).To(Equal(id))
			Expect(songAt(bob, "y/01.mp3").Starred).To(BeTrue())
			Expect(songAt(bob, "x/01.mp3").Starred).To(BeFalse())
		})

		It("does not give the star of a deleted song to one that only looks the same", func() {
			data := audio("Track", "Artist", "Album")
			put("a/01.mp3", withAudio(data, 1))
			scanAll(false)
			id := star(bob, "a/01.mp3")

			remove("a/01.mp3")
			put("b/01.mp3", withAudio(data, 2))
			scanAll(false)

			other := songAt(bob, "b/01.mp3")
			Expect(other.ID).ToNot(Equal(id))
			Expect(other.Starred).To(BeFalse())
		})

		It("keeps the star of an album whose songs were all moved and retagged", func() {
			data := audio("One", "Artist", "Album")
			put("Old/1.mp3", withAudio(data, 1))
			put("Old/2.mp3", withAudio(audio("Two", "Artist", "Album"), 2))
			scanAll(false)
			Expect(ds.Album().SetStar(bob, true, songAt(bob, "Old/1.mp3").AlbumID)).To(Succeed())
			Expect(audiohash.Update(GinkgoT().Context(), ds)).To(Succeed())

			remove("Old/1.mp3")
			remove("Old/2.mp3")
			put("New/1.mp3", withAudio(audio("One", "Artist", "Better name"), 1))
			put("New/2.mp3", withAudio(audio("Two", "Artist", "Better name"), 2))
			scanAll(false)

			album, err := ds.Album().Get(bob, songAt(bob, "New/1.mp3").AlbumID)
			Expect(err).ToNot(HaveOccurred())
			Expect(album.Name).To(Equal("Better name"))
			Expect(album.Starred).To(BeTrue())
		})

		It("keeps the play history and the verdict of a song that was only played", func() {
			put("Old/one.mp3", audio("One", "Artist", "Album"))
			scanAll(false)
			id := songAt(bob, "Old/one.mp3").ID
			_, err := ds.PlayEvent().Record(bob, &model.PlayEvent{ID: "e1", MediaFileID: id, StartedAt: time.Now(), PlayedMs: 5000, Skipped: true})
			Expect(err).ToNot(HaveOccurred())
			Expect(audiohash.Update(GinkgoT().Context(), ds)).To(Succeed())

			// Copied first, and judged in the new place before the old one was deleted
			put("New/uno.mp3", audio("Uno", "Someone else", "Another album"))
			scanAll(false)
			Expect(ds.SongVerdict().Set(bob, model.VerdictTired, songAt(bob, "New/uno.mp3").ID)).To(Succeed())
			remove("Old/one.mp3")
			scanAll(false)

			Expect(songAt(bob, "New/uno.mp3").ID).To(Equal(id))
			history, err := ds.PlayEvent().History(bob)
			Expect(err).ToNot(HaveOccurred())
			Expect(history.Events).To(HaveLen(1))
			Expect(history.Events[0].MediaFileID).To(Equal(id))
			verdicts, err := ds.SongVerdict().GetAll(bob)
			Expect(err).ToNot(HaveOccurred())
			Expect(verdicts).To(HaveLen(1))
			Expect(verdicts[0].MediaFileID).To(Equal(id))
		})

		It("only reads the audio of songs that somebody keeps", func() {
			data := audio("One", "Artist", "Album")
			put("a/one.mp3", withAudio(data, 1))
			put("a/two.mp3", withAudio(data, 2))
			scanAll(false)
			kept := star(bob, "a/one.mp3")
			hash, err := ds.SongAudioHash().Get(admin, kept)
			Expect(err).ToNot(HaveOccurred())
			Expect(hash.Kind).To(Equal(model.AudioHashAudio))
			_, err = ds.SongAudioHash().Get(admin, songAt(bob, "a/two.mp3").ID)
			Expect(err).To(MatchError(model.ErrNotFound))
			Expect(ds.SongAudioHash().GetOutdated(admin)).To(BeEmpty())
		})
	})

	Describe("Files", func() {
		var song *model.MediaFile
		BeforeEach(func() {
			song = imported(upload(ana, "a.mp3", audio("One", "Artist", "Album"), false))
			Expect(ds.MediaFile().SetStar(bob, true, song.ID)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(publicDir, "Artist", "Album", "cover.jpg"), []byte("cover"), 0600)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(publicDir, "Artist", "Album", "a.lrc"), []byte("[00:01.00]la"), 0600)).To(Succeed())
		})

		browse := func(ctx context.Context, folder string) *songs.Folder {
			GinkgoHelper()
			res, err := service.Browse(ctx, model.DefaultLibraryID, folder)
			Expect(err).ToNot(HaveOccurred())
			return res
		}
		names := func(folder *songs.Folder) []string {
			res := []string{}
			for _, e := range folder.Entries {
				res = append(res, e.Name)
			}
			return res
		}
		// expectAt checks that the song survived a full scan with its ID and its star.
		expectAt := func(path string) {
			GinkgoHelper()
			scanAll(true)
			mfs := songsOf(bob)
			Expect(mfs).To(HaveLen(1))
			Expect(mfs[0].ID).To(Equal(song.ID))
			Expect(mfs[0].Path).To(Equal(path))
			Expect(mfs[0].Starred).To(BeTrue())
			Expect(filepath.Join(publicDir, filepath.FromSlash(path))).To(BeAnExistingFile())
		}

		It("lists folders and files, with what each user may do", func() {
			Expect(os.WriteFile(filepath.Join(publicDir, ".hidden.mp3"), nil, 0600)).To(Succeed())
			root := browse(admin, "")
			Expect(names(root)).To(Equal([]string{"Artist"}))
			Expect(root.CanManage).To(BeTrue())
			Expect(root.Entries[0].Kind).To(Equal(songs.FileKindFolder))

			album := browse(ana, "Artist/Album")
			Expect(names(album)).To(Equal([]string{"a.lrc", "a.mp3", "cover.jpg"}))
			Expect(album.CanManage).To(BeFalse())
			Expect(album.Entries[1].Song.ID).To(Equal(song.ID))
			Expect(album.Entries[1].CanEdit).To(BeTrue(), "the uploader")
			Expect(album.Entries[1].CanDelete).To(BeFalse())
			Expect(album.Entries[2].CanEdit).To(BeFalse())
			Expect(browse(bob, "Artist/Album").Entries[1].CanEdit).To(BeFalse())
		})

		It("keeps the server's own folders out of sight", func() {
			conf.Update(func(c *conf.Options) { c.Trash.Folder = conf.NewDir(filepath.Join(publicDir, "deleted")) })
			Expect(os.Mkdir(filepath.Join(publicDir, "deleted"), 0755)).To(Succeed())
			Expect(names(browse(admin, ""))).To(Equal([]string{"Artist"}))
			_, err := service.Browse(admin, model.DefaultLibraryID, "deleted")
			Expect(err).To(MatchError(model.ErrNotFound))
			Expect(service.Rename(admin, model.DefaultLibraryID, "deleted", "x")).To(MatchError(model.ErrNotFound))
		})

		It("moves a song with its lyrics, and keeps the stars", func() {
			Expect(service.CreateFolder(admin, model.DefaultLibraryID, "", "Best")).To(Succeed())
			Expect(service.Move(ana, model.DefaultLibraryID, []string{"Artist/Album/a.mp3"}, "Best")).To(Succeed())
			Expect(names(browse(ana, "Best"))).To(Equal([]string{"a.lrc", "a.mp3"}))
			expectAt("Best/a.mp3")
		})

		It("renames a folder with everything in it, and keeps the stars", func() {
			Expect(service.Rename(admin, model.DefaultLibraryID, "Artist", "The Artist")).To(Succeed())
			Expect(names(browse(admin, "The Artist/Album"))).To(Equal([]string{"a.lrc", "a.mp3", "cover.jpg"}))
			expectAt("The Artist/Album/a.mp3")
		})

		It("moves a folder into a new one, and keeps the stars", func() {
			Expect(service.CreateFolder(admin, model.DefaultLibraryID, "", "Best")).To(Succeed())
			Expect(service.CreateFolder(admin, model.DefaultLibraryID, "Best", "2026")).To(Succeed())
			Expect(service.Move(admin, model.DefaultLibraryID, []string{"Artist/Album", "Artist/Album/a.mp3"}, "Best/2026")).To(Succeed())
			expectAt("Best/2026/Album/a.mp3")
		})

		It("keeps the extension of a renamed song", func() {
			Expect(service.Rename(ana, model.DefaultLibraryID, "Artist/Album/a.mp3", "b")).To(Succeed())
			expectAt("Artist/Album/b.mp3")
		})

		It("refuses what would lose files or leave the library", func() {
			other := imported(upload(ana, "b.mp3", audio("Two", "Artist", "Album"), false))
			lib := model.DefaultLibraryID
			Expect(service.Rename(admin, lib, song.Path, "b.mp3")).To(MatchError(songs.ErrFileExists))
			Expect(service.CreateFolder(admin, lib, "Artist", "Album")).To(MatchError(songs.ErrFileExists))
			Expect(service.Move(admin, lib, []string{"Artist"}, "Artist/Album")).To(MatchError(model.ErrValidation))
			Expect(service.Move(admin, lib, []string{other.Path}, "Nowhere")).To(MatchError(model.ErrNotFound))
			Expect(service.Move(admin, lib, []string{"../x"}, "")).To(MatchError(model.ErrValidation))
			_, err := service.Browse(admin, lib, "../")
			Expect(err).To(MatchError(model.ErrValidation))
			Expect(service.Delete(admin, lib, []string{""})).To(MatchError(model.ErrNotAuthorized))
			Expect(songsOf(bob)).To(HaveLen(2))
		})

		It("refuses changes to other people's files", func() {
			lib := model.DefaultLibraryID
			Expect(service.Rename(bob, lib, song.Path, "x")).To(MatchError(model.ErrNotAuthorized))
			Expect(service.Rename(ana, lib, "Artist", "x")).To(MatchError(model.ErrNotAuthorized))
			Expect(service.CreateFolder(ana, lib, "", "x")).To(MatchError(model.ErrNotAuthorized))
			Expect(service.Delete(ana, lib, []string{song.Path})).To(MatchError(model.ErrNotAuthorized))

			private := imported(upload(ana, "p.mp3", audio("Private", "Artist", "Album"), true))
			_, err := service.Browse(bob, private.LibraryID, "")
			Expect(err).To(MatchError(model.ErrNotFound))
			Expect(service.CreateFolder(ana, private.LibraryID, "", "Mine")).To(Succeed())
		})

		It("deletes a folder to the trash, and brings its other files back with the song", func() {
			Expect(service.Delete(admin, model.DefaultLibraryID, []string{"Artist"})).To(Succeed())
			Expect(names(browse(admin, ""))).To(BeEmpty())
			Expect(filepath.Join(dataFs, "trash", "Music Library", "Artist", "Album", "cover.jpg")).To(BeAnExistingFile())

			entries, err := service.Trash(admin)
			Expect(err).ToNot(HaveOccurred())
			Expect(entries).To(HaveLen(1))
			_, err = service.Restore(admin, entries[0].ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(names(browse(admin, "Artist/Album"))).To(Equal([]string{"a.lrc", "a.mp3", "cover.jpg"}))
			expectAt("Artist/Album/a.mp3")
		})

		It("leaves nothing in the trash after a deleted folder is purged", func() {
			Expect(service.Delete(admin, model.DefaultLibraryID, []string{"Artist"})).To(Succeed())
			Expect(service.Purge(admin)).To(Succeed())
			Expect(filepath.Join(dataFs, "trash", "Music Library")).ToNot(BeADirectory())
		})
	})
})
