package nativeapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/utils/req"
)

type filesRequest struct {
	LibraryID int      `json:"libraryId"`
	Path      string   `json:"path"`
	Paths     []string `json:"paths"`
	Name      string   `json:"name"`
	To        string   `json:"to"`
}

// addFilesRoute lets users see and organize a library as folders. All paths are relative to the library.
func (api *Router) addFilesRoute(r chi.Router) {
	change := func(action func(r *http.Request, body filesRequest) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body filesRequest
			if !server.DecodeJSONBody(w, r, maxRESTBody, &body) {
				return
			}
			respondNoContent(w, r, action(r, body))
		}
	}
	r.Route("/files", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			p := req.Params(r)
			folder, err := api.songs.Browse(r.Context(), p.IntOr("libraryId", 0), p.StringOr("path", ""))
			respond(w, r, folder, err)
		})
		r.Put("/", change(func(r *http.Request, body filesRequest) error {
			return api.songs.Rename(r.Context(), body.LibraryID, body.Path, body.Name)
		}))
		r.Post("/folder", change(func(r *http.Request, body filesRequest) error {
			return api.songs.CreateFolder(r.Context(), body.LibraryID, body.Path, body.Name)
		}))
		r.Post("/move", change(func(r *http.Request, body filesRequest) error {
			return api.songs.Move(r.Context(), body.LibraryID, body.Paths, body.To)
		}))
		r.Post("/delete", change(func(r *http.Request, body filesRequest) error {
			return api.songs.Delete(r.Context(), body.LibraryID, body.Paths)
		}))
	})
}
