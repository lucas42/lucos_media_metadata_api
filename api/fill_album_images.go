package main

import (
	"fmt"
	"log/slog"
	"slices"
)

// fillAlbumImages gives each album without an image the one which more than
// half of its tracks share, and reports the result to the schedule_tracker.
func (store Datastore) fillAlbumImages(tracker ScheduleTracker) {
	updated, err := store.setAlbumImagesFromTracks()
	// Logged even on failure, as some albums may have been updated before it.
	slog.Info("fillAlbumImages: complete", "albums_given_an_image", updated)
	if err != nil {
		slog.Error("fillAlbumImages: failed", slog.Any("error", err))
		tracker.report("fill_album_images", "error", err.Error())
		return
	}
	tracker.report("fill_album_images", "success", "")
}

// setAlbumImagesFromTracks returns the number of albums which were given an image.
// Each image is only used for one album, and an existing album image is never changed.
func (store Datastore) setAlbumImagesFromTracks() (int, error) {
	images, err := store.findAlbumImages()
	if err != nil {
		return 0, fmt.Errorf("failed to find album images: %w", err)
	}
	ids := make([]int, 0, len(images))
	for id := range images {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	updated := 0
	for _, id := range ids {
		// Things may have changed since the images were found, so both conditions are checked again.
		changed, err := store.setAlbumImage(id, images[id], true, true)
		if err != nil {
			return updated, fmt.Errorf("failed to set the image of album %d: %w", id, err)
		}
		if changed {
			updated++
		}
	}
	return updated, nil
}

// findAlbumImages returns, by album ID, the image each album should be given.
// It's read-only, so the slow query doesn't hold a write lock.
func (store Datastore) findAlbumImages() (map[int]string, error) {
	// The images which more than half of an album's tracks share.
	var shared []struct {
		Album  string `db:"album"`
		Image  string `db:"image"`
		Tracks int    `db:"tracks"`
	}
	err := store.DB.Select(&shared, `
		WITH album_track AS (SELECT DISTINCT uri, trackid FROM tag WHERE predicateid = 'album'),
		     album_size AS (SELECT uri, COUNT(*) AS total FROM album_track GROUP BY uri)
		SELECT album_track.uri AS album, img.uri AS image, COUNT(DISTINCT album_track.trackid) AS tracks
		FROM album_track
		JOIN tag AS img ON img.trackid = album_track.trackid AND img.predicateid = 'img' AND img.uri != ''
		JOIN album_size ON album_size.uri = album_track.uri
		GROUP BY album_track.uri, img.uri
		HAVING COUNT(DISTINCT album_track.trackid) * 2 > MAX(album_size.total)`)
	if err != nil {
		return nil, err
	}

	var albums []struct {
		ID    int     `db:"id"`
		Image *string `db:"image"`
	}
	if err = store.DB.Select(&albums, "SELECT id, image FROM album"); err != nil {
		return nil, err
	}
	withoutImage := make(map[int]bool)
	usedImages := make(map[string]bool)
	for _, album := range albums {
		if album.Image == nil {
			withoutImage[album.ID] = true
		} else {
			usedImages[*album.Image] = true
		}
	}

	// For each unused image, the album with the most tracks that have it.  Album 0 marks a tie.
	type claim struct{ album, tracks int }
	best := make(map[string]claim)
	for _, row := range shared {
		id, err := ParseAlbumIDFromURI(row.Album)
		if err != nil || !withoutImage[id] || usedImages[row.Image] {
			continue
		}
		switch current := best[row.Image]; {
		case row.Tracks > current.tracks:
			best[row.Image] = claim{id, row.Tracks}
		case row.Tracks == current.tracks:
			best[row.Image] = claim{0, row.Tracks}
		}
	}

	images := make(map[int]string)
	for image, winner := range best {
		if winner.album != 0 {
			images[winner.album] = image
		}
	}
	return images, nil
}
