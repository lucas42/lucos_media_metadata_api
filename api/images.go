package main

import (
	"log/slog"
	"net/http"
	"sync"

	"github.com/jmoiron/sqlx"

	"lucos_media_metadata_api/predicateconfig"
)

// validateImage rejects an image which is neither absent, empty (clear) nor an http(s) URL.
// It writes the error response itself and returns false if the image is invalid.
func validateImage(w http.ResponseWriter, image *string) bool {
	if image != nil && *image != "" && !predicateconfig.IsHTTPURL(*image) {
		writeV3ErrorResponse(w, http.StatusBadRequest, "image must be an http or https URL", "invalid_image")
		return false
	}
	return true
}

// optionalFieldChanged reports whether an update's optional field differs from the stored one.
// A nil update leaves it alone.
func optionalFieldChanged(current, update *string) bool {
	if update == nil {
		return false
	}
	if current == nil {
		return *update != ""
	}
	return *current != *update
}

// addEntityImages sets Image on the album and artist tags of the given tracks,
// using one query per entity type however many tracks there are.
func (store Datastore) addEntityImages(tracks ...*Track) error {
	entities := []struct {
		table   string // also the predicate ID
		parseID func(string) (int, error)
	}{
		{"album", ParseAlbumIDFromURI},
		{"artist", ParseArtistIDFromURI},
	}
	for _, entity := range entities {
		tagsByID := map[int][]*Tag{}
		for _, track := range tracks {
			for i := range track.Tags {
				tag := &track.Tags[i]
				if tag.PredicateID != entity.table {
					continue
				}
				if id, err := entity.parseID(tag.URI); err == nil {
					tagsByID[id] = append(tagsByID[id], tag)
				}
			}
		}
		if len(tagsByID) == 0 {
			continue
		}
		ids := make([]int, 0, len(tagsByID))
		for id := range tagsByID {
			ids = append(ids, id)
		}
		query, args, err := sqlx.In("SELECT id, image FROM "+entity.table+" WHERE image IS NOT NULL AND id IN (?)", ids)
		if err != nil {
			return err
		}
		var rows []struct {
			ID    int    `db:"id"`
			Image string `db:"image"`
		}
		if err := store.DB.Select(&rows, query, args...); err != nil {
			return err
		}
		for _, row := range rows {
			for _, tag := range tagsByID[row.ID] {
				tag.Image = row.Image
			}
		}
	}
	return nil
}

// addEntityImagesToAll is addEntityImages for a slice of tracks.
func (store Datastore) addEntityImagesToAll(tracks []Track) error {
	pointers := make([]*Track, len(tracks))
	for i := range tracks {
		pointers[i] = &tracks[i]
	}
	return store.addEntityImages(pointers...)
}

// backgroundEvents tracks Loganne events still being sent after a response, so tests can wait for them.
var backgroundEvents sync.WaitGroup

// imageLinks holds the IDs of everything which linked to an image.
type imageLinks struct {
	tracks, albums, artists []int
}

// clearImageLinks removes every link to an image, in a single transaction.
func (store Datastore) clearImageLinks(imageURL string) (cleared imageLinks, err error) {
	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()

	if err = tx.Select(&cleared.tracks, "DELETE FROM tag WHERE predicateid = 'img' AND (value = $1 OR uri = $1) RETURNING trackid", imageURL); err != nil {
		return
	}
	if err = tx.Select(&cleared.albums, "UPDATE album SET image = NULL WHERE image = $1 RETURNING id", imageURL); err != nil {
		return
	}
	if err = tx.Select(&cleared.artists, "UPDATE artist SET image = NULL WHERE image = $1 RETURNING id", imageURL); err != nil {
		return
	}
	err = tx.Commit()
	return
}

// postImageChangedEvents sends Loganne an event for everything which lost its link to an image.
func (store Datastore) postImageChangedEvents(cleared imageLinks) {
	for _, id := range cleared.tracks {
		track, err := store.getTrackDataByField("id", id)
		if err != nil {
			slog.Warn("Failed to load track for image change event", slog.Any("error", err), "trackid", id)
			continue
		}
		store.Loganne.post("trackUpdated", "Track "+track.getName()+" image changed", track, Track{}, "detail")
	}
	for _, id := range cleared.albums {
		album, err := store.getAlbumByID(id)
		if err != nil {
			slog.Warn("Failed to load album for image change event", slog.Any("error", err), "albumid", id)
			continue
		}
		store.Loganne.albumPost("albumUpdated", "Album \""+album.Name+"\" image changed", album, true, "detail")
	}
	for _, id := range cleared.artists {
		artist, err := store.getArtistByID(id)
		if err != nil {
			slog.Warn("Failed to load artist for image change event", slog.Any("error", err), "artistid", id)
			continue
		}
		store.Loganne.artistPost("artistUpdated", "Artist \""+artist.Name+"\" image changed", artist, true, "detail")
	}
}
