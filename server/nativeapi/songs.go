package nativeapi

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/deluan/rest"
	"github.com/go-chi/chi/v5"
	"github.com/navidrome/navidrome/core/songs"
	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/utils/req"
)

const (
	defaultPageSize = 100
	maxPageSize     = 500
	// multipartOverhead leaves room for the form fields around the uploaded file
	multipartOverhead = 1 << 20
)

func (api *Router) addSongFilesRoute(r chi.Router) {
	r.Get("/mylibrary", func(w http.ResponseWriter, r *http.Request) {
		libs, err := api.songs.Libraries(r.Context())
		respond(w, r, libs, err)
	})
	r.Get("/song/{id}/access", func(w http.ResponseWriter, r *http.Request) {
		access, err := api.songs.Access(r.Context(), chi.URLParam(r, "id"))
		respond(w, r, access, err)
	})
	r.Put("/song/{id}/tags", editSong(api.songs))

	r.Route("/upload", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			offset, limit := page(r)
			uploads, err := api.songs.Uploads(r.Context(), offset, limit)
			respond(w, r, nonNil(uploads), err)
		})
		r.Post("/", uploadSong(api.songs))
	})

	api.addFilesRoute(r)

	r.Route("/trash", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			items, err := api.songs.Trash(r.Context())
			respond(w, r, nonNil(items), err)
		})
		r.Post("/", moveToTrash(api.songs))
		r.Post("/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
			mf, err := api.songs.Restore(r.Context(), chi.URLParam(r, "id"))
			respond(w, r, mf, err)
		})
		r.Delete("/{id}", func(w http.ResponseWriter, r *http.Request) {
			respondNoContent(w, r, api.songs.Purge(r.Context(), chi.URLParam(r, "id")))
		})
		r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
			respondNoContent(w, r, api.songs.Purge(r.Context()))
		})
	})
}

func uploadSong(service songs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, songs.MaxUploadSize()+multipartOverhead)
		form, err := r.MultipartReader()
		if err != nil {
			_ = rest.RespondWithError(w, http.StatusBadRequest, "send the song as multipart/form-data")
			return
		}
		p := req.Params(r)
		for {
			part, err := form.NextPart()
			if errors.Is(err, io.EOF) {
				_ = rest.RespondWithError(w, http.StatusBadRequest, `missing the "file" part`)
				return
			}
			if err != nil {
				_ = rest.RespondWithError(w, http.StatusBadRequest, "could not read the form")
				return
			}
			if part.FormName() != "file" {
				continue
			}
			res, err := service.Upload(r.Context(), songs.UploadRequest{
				FileName:  part.FileName(),
				Body:      part,
				Personal:  p.StringOr("target", "personal") == "personal",
				LibraryID: p.IntOr("libraryId", 0),
			})
			respond(w, r, res, err)
			return
		}
	}
}

func editSong(service songs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var edit songs.Edit
		if !server.DecodeJSONBody(w, r, maxSmallJSONBody, &edit) {
			return
		}
		mf, err := service.Edit(r.Context(), chi.URLParam(r, "id"), edit)
		respond(w, r, mf, err)
	}
}

func moveToTrash(service songs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SongIDs []string `json:"songIds"`
		}
		if !server.DecodeJSONBody(w, r, maxRESTBody, &body) {
			return
		}
		respondNoContent(w, r, service.MoveToTrash(r.Context(), body.SongIDs...))
	}
}

func page(r *http.Request) (offset, limit int) {
	p := req.Params(r)
	return max(p.IntOr("offset", 0), 0), min(max(p.IntOr("limit", defaultPageSize), 1), maxPageSize)
}

// nonNil makes an empty list encode as [] instead of null.
func nonNil[S ~[]E, E any](s S) S {
	if s == nil {
		return S{}
	}
	return s
}

func respond(w http.ResponseWriter, r *http.Request, payload any, err error) {
	if err != nil {
		respondError(w, r, err)
		return
	}
	if err := rest.RespondWithJSON(w, http.StatusOK, payload); err != nil {
		log.Error(r.Context(), "Error writing response", err)
	}
}

func respondNoContent(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errorStatus = []struct {
	err    error
	status int
}{
	{model.ErrNotFound, http.StatusNotFound},
	{model.ErrNotAuthorized, http.StatusForbidden},
	{model.ErrValidation, http.StatusBadRequest},
	{songs.ErrUploadDisabled, http.StatusForbidden},
	{songs.ErrTooLarge, http.StatusRequestEntityTooLarge},
	{songs.ErrNotAudio, http.StatusUnsupportedMediaType},
	{songs.ErrReadOnly, http.StatusConflict},
	{songs.ErrFileExists, http.StatusConflict},
	{songs.ErrScanning, http.StatusServiceUnavailable},
	{songs.ErrOtherDisk, http.StatusConflict},
	{songs.ErrUnsafeEdit, http.StatusUnprocessableEntity},
}

// respondError sends the message of known errors only: others can hold server paths.
func respondError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.As(err, new(*http.MaxBytesError)) {
		err = errors.Join(songs.ErrTooLarge, err)
	}
	for _, e := range errorStatus {
		if errors.Is(err, e.err) {
			log.Warn(r.Context(), "Request refused", "path", r.URL.Path, err)
			_ = rest.RespondWithError(w, e.status, e.err.Error())
			return
		}
	}
	log.Error(r.Context(), "Request failed", "path", r.URL.Path, err)
	_ = rest.RespondWithError(w, http.StatusInternalServerError, "internal server error")
}
