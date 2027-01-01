package main

import (
	"fmt"
	"log/slog"

	loganneclient "github.com/lucas42/lucos_loganne_goclient"
)

type LoganneInterface interface {
    // post emits a track-level loganne event. level is the ADR-0001 prominence
    // level to include in the payload (e.g. "routine", "detail").
    post(string, string, Track, Track, string)
    collectionPost(string, string, Collection, Collection)
    albumPost(string, string, AlbumV3, bool, string)
    albumMergedPost(string, string, AlbumV3, AlbumV3)
    artistPost(string, string, ArtistV3, bool, string)
    artistMergedPost(string, string, ArtistV3, ArtistV3)
}

type Loganne struct {
	client                     *loganneclient.Client
	mediaMetadataManagerOrigin string
}

// buildAndPost sends an event to Loganne.  All entity-specific post methods
// delegate to this helper.
func (loganne Loganne) buildAndPost(data map[string]interface{}) {
	eventType, _ := data["type"].(string)
	humanReadable, _ := data["humanReadable"].(string)
	level, _ := data["level"].(string)
	url, _ := data["url"].(string)
	// The client logs any failure, and a change isn't undone because Loganne missed it.
	// It takes these four fields from the event itself, ignoring them in Extra.
	loganne.client.Send(loganneclient.Event{
		Type:          eventType,
		HumanReadable: humanReadable,
		Level:         loganneclient.Level(level),
		URL:           url,
		Extra:         data,
	})
}

func (loganne Loganne) post(eventType string, humanReadable string, updatedTrack Track, existingTrack Track, level string) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "updatedTrack", updatedTrack, "existingTrack", existingTrack)

	data := map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
		"level":         level,
	}

	// If there's an updated track, include that in the data and link to it in loganne
	if updatedTrack.ID > 0 {
		data["track"] = TrackToV3(updatedTrack)
		data["url"] = fmt.Sprintf("%s/tracks/%d", loganne.mediaMetadataManagerOrigin, updatedTrack.ID)

	// If the was an existing track, but no updated one (ie a delete event)
	// include the old track in the data
	} else if existingTrack.ID > 0 {
		data["track"] = TrackToV3(existingTrack)
		data["url"] = fmt.Sprintf("%s/tracks/%d", loganne.mediaMetadataManagerOrigin, existingTrack.ID)
	}
	loganne.buildAndPost(data)
}

// An empty level leaves the field out of the event.
func (loganne Loganne) albumPost(eventType string, humanReadable string, album AlbumV3, withURL bool, level string) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "album", album)

	data := map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
		"album":         album,
	}
	if level != "" {
		data["level"] = level
	}
	if withURL && album.URI != "" {
		data["url"] = album.URI
	}
	loganne.buildAndPost(data)
}

// albumMergedPost emits an albumMerged Loganne event, matching the entityMerged
// shape: url and targetUri point to the surviving target album; sourceUri identifies
// the album that was merged away. The album field carries the source album data.
func (loganne Loganne) albumMergedPost(eventType string, humanReadable string, sourceAlbum AlbumV3, targetAlbum AlbumV3) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "sourceAlbum", sourceAlbum, "targetAlbum", targetAlbum)

	loganne.buildAndPost(map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
		"album":         sourceAlbum,
		"url":           targetAlbum.URI,
		"sourceUri":     sourceAlbum.URI,
		"targetUri":     targetAlbum.URI,
	})
}

// An empty level leaves the field out of the event.
func (loganne Loganne) artistPost(eventType string, humanReadable string, artist ArtistV3, withURL bool, level string) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "artist", artist)

	data := map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
		"artist":        artist,
	}
	if level != "" {
		data["level"] = level
	}
	if withURL && artist.URI != "" {
		data["url"] = artist.URI
	}
	loganne.buildAndPost(data)
}

func (loganne Loganne) artistMergedPost(eventType string, humanReadable string, sourceArtist ArtistV3, targetArtist ArtistV3) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "sourceArtist", sourceArtist, "targetArtist", targetArtist)

	loganne.buildAndPost(map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
		"artist":        sourceArtist,
		"url":           targetArtist.URI,
		"sourceUri":     sourceArtist.URI,
		"targetUri":     targetArtist.URI,
	})
}

func (loganne Loganne) collectionPost(eventType string, humanReadable string, updatedCollection Collection, existingCollection Collection) {
	slog.Debug("Posting to loganne", "eventType", eventType, "humanReadable", humanReadable, "updatedCollection", updatedCollection, "existingCollection", existingCollection)

	data := map[string]interface{}{
		"type":          eventType,
		"humanReadable": humanReadable,
	}

	// If there's an updated collection, include that in the data and link to it in loganne
	if updatedCollection.Slug != "" {
		data["collection"] = updatedCollection
		data["url"] = fmt.Sprintf("%s/collections/%s", loganne.mediaMetadataManagerOrigin, updatedCollection.Slug)

	// If there was an existing collection, but no updated one (ie a delete event)
	// include the old collection in the data, but don't link to it as the link will 404
	} else if existingCollection.Slug != "" {
		data["collection"] = existingCollection
	}
	loganne.buildAndPost(data)
}
