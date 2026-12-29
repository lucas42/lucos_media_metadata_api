package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"lucos_media_metadata_api/predicateconfig"
)

var errNoAlbumMatch = errors.New("No album matches these tracks")

// setAlbumImageByTracks sets the image of the album which the tracks are from.
// An album matches if more than half of the tracks are on it, and they are more than half of its tracks.
// With onlyMissing, an album which already has an image is left alone.
func (store Datastore) setAlbumImageByTracks(image string, fingerprints []string, onlyMissing bool) (album AlbumV3, changed bool, err error) {
	// Passed as JSON, so that the length isn't limited by the number of query parameters.
	fingerprintsJSON, err := json.Marshal(fingerprints)
	if err != nil {
		return
	}
	// Only one album can match, as a track is on at most one.
	// The CAST lets the index on tag.trackid, a text column, be used.
	var uri string
	err = store.DB.Get(&uri, `
		WITH listed AS (SELECT CAST(id AS TEXT) AS id FROM track WHERE fingerprint IN (SELECT value FROM json_each($1)))
		SELECT uri FROM listed JOIN tag ON tag.trackid = listed.id AND tag.predicateid = 'album'
		GROUP BY uri
		HAVING COUNT(DISTINCT trackid) * 2 > (SELECT COUNT(*) FROM listed)
		   AND COUNT(DISTINCT trackid) * 2 > (SELECT COUNT(DISTINCT trackid) FROM tag AS album_tag WHERE album_tag.predicateid = 'album' AND album_tag.uri = tag.uri)`,
		string(fingerprintsJSON))
	if errors.Is(err, sql.ErrNoRows) {
		err = errNoAlbumMatch
	}
	if err != nil {
		return
	}
	id, err := ParseAlbumIDFromURI(uri)
	if err != nil {
		return
	}
	if changed, err = store.setAlbumImage(id, image, onlyMissing, false); err != nil {
		return
	}
	album, err = store.getAlbumByID(id)
	return
}

// albumImageController handles PUT /v3/albums/image.
func (store Datastore) albumImageController(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		MethodNotAllowed(w, []string{"PUT"})
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeV3Error(w, err)
		return
	}
	var input struct {
		Image             string   `json:"image"`
		TrackFingerprints []string `json:"trackFingerprints"`
	}
	if err = json.Unmarshal(body, &input); err != nil {
		writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must be valid JSON", "bad_request")
		return
	}
	if len(input.TrackFingerprints) == 0 {
		writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must include a non-empty \"trackFingerprints\" array", "bad_request")
		return
	}
	if !predicateconfig.IsHTTPURL(input.Image) {
		writeV3ErrorResponse(w, http.StatusBadRequest, "image must be an http or https URL", "invalid_image")
		return
	}
	album, changed, err := store.setAlbumImageByTracks(input.Image, input.TrackFingerprints, r.Header.Get("If-None-Match") == "*")
	if errors.Is(err, errNoAlbumMatch) {
		writeV3ErrorResponse(w, http.StatusNotFound, err.Error(), "no_match")
		return
	}
	if err != nil {
		writeV3Error(w, err)
		return
	}
	action := "noChange"
	if changed {
		action = "albumUpdated"
	}
	w.Header().Set("Album-Action", action)
	writeJSONResponse(w, album, nil)
}
