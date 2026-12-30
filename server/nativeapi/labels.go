package nativeapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/server"
	"github.com/navidrome/navidrome/utils/slice"
)

const maxLabelLength = 100

// addLabelRoute takes label names as parameters, not in the path, because they can hold any character.
func (api *Router) addLabelRoute(r chi.Router) {
	r.Route("/label", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			labels, err := api.ds.SongLabel().GetAll(r.Context())
			respond(w, r, nonNil(labels), err)
		})
		r.Get("/songs", func(w http.ResponseWriter, r *http.Request) {
			offset, limit := page(r)
			mfs, err := api.ds.SongLabel().GetSongs(r.Context(), r.URL.Query().Get("name"),
				model.QueryOptions{Sort: "title", Offset: offset, Max: limit})
			for i := range mfs {
				hideLibraryPath(r, &mfs[i])
			}
			respond(w, r, nonNil(mfs), err)
		})
		r.Post("/", changeLabel(api.ds))
		r.Put("/", renameLabel(api.ds))
		r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
			respondNoContent(w, r, api.ds.SongLabel().Delete(r.Context(), r.URL.Query().Get("name")))
		})
	})
	r.Get("/song/{id}/labels", func(w http.ResponseWriter, r *http.Request) {
		names, err := api.ds.SongLabel().GetForSong(r.Context(), chi.URLParam(r, "id"))
		respond(w, r, nonNil(names), err)
	})
}

// changeLabel puts a label on some songs and takes it off others.
func changeLabel(ds model.DataStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name   string   `json:"name"`
			Add    []string `json:"add"`
			Remove []string `json:"remove"`
		}
		if !server.DecodeJSONBody(w, r, maxRESTBody, &body) {
			return
		}
		ctx := r.Context()
		name, err := labelName(body.Name)
		if err == nil {
			err = checkSongsExist(r, ds, body.Add)
		}
		if err == nil {
			err = ds.WithTx(func(tx model.DataStore) error {
				if err := tx.SongLabel().Remove(ctx, name, body.Remove...); err != nil {
					return err
				}
				return tx.SongLabel().Add(ctx, name, body.Add...)
			}, "change label")
		}
		respondNoContent(w, r, err)
	}
}

// checkSongsExist also refuses songs in libraries that the user cannot see.
func checkSongsExist(r *http.Request, ds model.DataStore, ids []string) error {
	for _, id := range slice.Unique(ids) {
		ok, err := ds.MediaFile().Exists(r.Context(), id)
		if err != nil {
			return err
		}
		if !ok {
			return model.ErrNotFound
		}
	}
	return nil
}

func renameLabel(ds model.DataStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name    string `json:"name"`
			NewName string `json:"newName"`
		}
		if !server.DecodeJSONBody(w, r, maxSmallJSONBody, &body) {
			return
		}
		newName, err := labelName(body.NewName)
		if err == nil {
			err = ds.SongLabel().Rename(r.Context(), body.Name, newName)
		}
		respondNoContent(w, r, err)
	}
}

func labelName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > maxLabelLength {
		return "", fmt.Errorf("%w: a label needs a name of at most %d characters", model.ErrValidation, maxLabelLength)
	}
	return name, nil
}
