package nativeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/navidrome/navidrome/core/songs"
	"github.com/navidrome/navidrome/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeFiles records the calls of the file manager.
type fakeFiles struct {
	songs.Service
	calls []any
	err   error
}

func (f *fakeFiles) record(args ...any) error {
	f.calls = append(f.calls, args...)
	return f.err
}

func (f *fakeFiles) Browse(_ context.Context, libraryID int, folder string) (*songs.Folder, error) {
	return &songs.Folder{LibraryID: libraryID, Path: folder, Entries: []songs.FileEntry{}}, f.record("browse", libraryID, folder)
}

func (f *fakeFiles) Rename(_ context.Context, libraryID int, path, name string) error {
	return f.record("rename", libraryID, path, name)
}

func (f *fakeFiles) CreateFolder(_ context.Context, libraryID int, parent, name string) error {
	return f.record("create", libraryID, parent, name)
}

func (f *fakeFiles) Move(_ context.Context, libraryID int, paths []string, folder string) error {
	return f.record("move", libraryID, paths, folder)
}

func (f *fakeFiles) Delete(_ context.Context, libraryID int, paths []string) error {
	return f.record("delete", libraryID, paths)
}

var _ = Describe("Files API", func() {
	var service *fakeFiles
	call := func(method, path, body string) *httptest.ResponseRecorder {
		api := &Router{songs: service}
		r := chi.NewRouter()
		api.addFilesRoute(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(GinkgoT().Context(), method, path, strings.NewReader(body)))
		return w
	}
	BeforeEach(func() { service = &fakeFiles{} })

	It("lists a folder", func() {
		w := call(http.MethodGet, "/files?libraryId=2&path=a%2Fb", "")
		Expect(w.Code).To(Equal(http.StatusOK))
		Expect(w.Body.String()).To(MatchJSON(`{"libraryId": 2, "path": "a/b", "canManage": false, "entries": []}`))
	})

	DescribeTable("changes files",
		func(method, path, body string, expected ...any) {
			Expect(call(method, path, body).Code).To(Equal(http.StatusNoContent))
			Expect(service.calls).To(Equal(expected))
		},
		Entry("rename", http.MethodPut, "/files", `{"libraryId":1,"path":"a/b.mp3","name":"c"}`, "rename", 1, "a/b.mp3", "c"),
		Entry("new folder", http.MethodPost, "/files/folder", `{"libraryId":1,"path":"a","name":"c"}`, "create", 1, "a", "c"),
		Entry("move", http.MethodPost, "/files/move", `{"libraryId":1,"paths":["a","b"],"to":"c"}`, "move", 1, []string{"a", "b"}, "c"),
		Entry("delete", http.MethodPost, "/files/delete", `{"libraryId":1,"paths":["a"]}`, "delete", 1, []string{"a"}),
	)

	DescribeTable("tells why a change was refused",
		func(err error, status int) {
			service.err = err
			w := call(http.MethodPut, "/files", `{"libraryId":1,"path":"a","name":"c"}`)
			Expect(w.Code).To(Equal(status))
			Expect(w.Body.String()).To(ContainSubstring(err.Error()))
		},
		Entry("name taken", songs.ErrFileExists, http.StatusConflict),
		Entry("not allowed", model.ErrNotAuthorized, http.StatusForbidden),
		Entry("other disk", songs.ErrOtherDisk, http.StatusConflict),
	)
})
