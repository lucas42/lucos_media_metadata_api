package main

import (
	"github.com/jmoiron/sqlx"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"lucos_media_metadata_api/predicateconfig"
	"lucos_media_metadata_api/rdfgen"
)

/**
 * A struct for holding data about a given track
 */
type Track struct {
	Fingerprint string            `json:"fingerprint"`
	Duration    int               `json:"duration"`
	URL         string            `json:"url"`
	ID          int               `json:"trackid"`
	Tags        TagList           `json:"tags"`
	Weighting   float64           `json:"weighting"`
	RandWeight  float64           `json:"_random_weighting,omitempty"` // Only for debug purposes
	Cumweight   float64           `json:"_cum_weighting,omitempty"`    // Only for debug purposes
	Collections *[]Collection     `json:"collections,omitempty"`
}

func (track Track) getName() (string) {
	if track.Tags.GetValue("title") != "" {
		return "\""+track.Tags.GetValue("title")+"\""
	}
	return "#"+strconv.Itoa(track.ID)
}
func (original Track) updateNeeded(changeSet TrackV3, onlyMissing bool) bool {
	if changeSet.Fingerprint != "" && changeSet.Fingerprint != original.Fingerprint {
		slog.Debug("updateNeeded: fingerprint changed", "trackID", original.ID, "url", original.URL, "old", fmt.Sprintf("%#v", original.Fingerprint), "new", fmt.Sprintf("%#v", changeSet.Fingerprint))
		return true
	}
	if changeSet.Duration != 0 && changeSet.Duration != original.Duration {
		slog.Debug("updateNeeded: duration changed", "trackID", original.ID, "url", original.URL, "old", original.Duration, "new", changeSet.Duration)
		return true
	}
	if changeSet.URL != "" && changeSet.URL != original.URL {
		slog.Debug("updateNeeded: url changed", "trackID", original.ID, "url", original.URL, "old", fmt.Sprintf("%#v", original.URL), "new", fmt.Sprintf("%#v", changeSet.URL))
		return true
	}
	if changeSet.Weighting != 0 && changeSet.Weighting != original.Weighting {
		slog.Debug("updateNeeded: weighting changed", "trackID", original.ID, "url", original.URL, "old", fmt.Sprintf("%#v", original.Weighting), "new", fmt.Sprintf("%#v", changeSet.Weighting))
		return true
	}
	// Compare v3 tags per predicate against existing tag values (by name).
	for pred, values := range changeSet.Tags {
		if onlyMissing && original.Tags.GetValue(pred) != "" {
			continue
		}
		newNames := make([]string, 0, len(values))
		for _, v := range values {
			if v.Name != "" || v.URI != "" {
				newNames = append(newNames, v.Name)
			}
		}
		if predicateconfig.IsMultiValue(pred) {
			origVals := original.Tags.GetValues(pred)
			if !stringSlicesEqual(origVals, newNames) {
				slog.Debug("updateNeeded: tag values changed",
					"trackID", original.ID, "url", original.URL,
					"predicate", pred,
					"oldValues", fmt.Sprintf("%#v", origVals),
					"newValues", fmt.Sprintf("%#v", newNames),
				)
				return true
			}
		} else {
			// Single-value predicate: compare scalar. The wire boundary has already
			// rejected len(newNames) > 1; defensively take the first entry if present.
			var newVal string
			if len(newNames) > 0 {
				newVal = newNames[0]
			}
			origVal := original.Tags.GetValue(pred)
			if origVal != newVal {
				slog.Debug("updateNeeded: tag value changed",
					"trackID", original.ID, "url", original.URL,
					"predicate", pred,
					"oldValue", fmt.Sprintf("%#v", origVal),
					"newValue", fmt.Sprintf("%#v", newVal),
				)
				return true
			}
		}
	}
	if changeSet.Collections != nil {
		if original.Collections == nil {
			slog.Debug("updateNeeded: collections changed (original nil)", "trackID", original.ID, "url", original.URL)
			return true
		}
		for _, existingCollection := range *original.Collections {
			remove := true
			for _, newCollection := range *changeSet.Collections {
				if existingCollection.Slug == newCollection.Slug {
					remove = false
				}
			}
			if remove {
				slog.Debug("updateNeeded: collection removed", "trackID", original.ID, "url", original.URL, "collection", existingCollection.Slug)
				return true
			}
		}
		for _, newCollection := range *changeSet.Collections {
			add := true
			for _, existingCollection := range *original.Collections {
				if existingCollection.Slug == newCollection.Slug {
					add = false
				}
			}
			if add {
				slog.Debug("updateNeeded: collection added", "trackID", original.ID, "url", original.URL, "collection", newCollection.Slug)
				return true
			}
		}
	}
	return false
}

// stringSlicesEqual compares two string slices for equality (order-insensitive).
func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aSorted := make([]string, len(a))
	bSorted := make([]string, len(b))
	copy(aSorted, a)
	copy(bSorted, b)
	sort.Strings(aSorted)
	sort.Strings(bSorted)
	for i := range aSorted {
		if aSorted[i] != bSorted[i] {
			return false
		}
	}
	return true
}

// getBespokeLoganneMessage returns a bespoke humanReadable Loganne message and the
// ADR-0001 level to use when the changeset contains exactly one non-silent tag
// predicate with a LoganneHumanReadable function and no scalar track fields
// (fingerprint, URL, duration, weighting) are actually changing, and no collection
// membership changes are present.
// Predicates marked LoganneSilent (e.g. lastErrorMessage) are ignored when counting
// and do not suppress the bespoke message, allowing a primary predicate (e.g. lastError)
// to be paired with a silent companion in a single PATCH without losing its bespoke message.
// Returns ("", "") when the generic "Track X updated" message should be used.
// The returned level is the predicate's LoganneLevel when set, or "routine" otherwise.
//
// existingTrack is used to distinguish "field is set to current value" (no scalar
// change) from "field is genuinely changing" — the request handler populates filter
// fields (e.g. URL) on the changeset even for tag-only PATCHes.
func getBespokeLoganneMessage(changeSet TrackV3, existingTrack Track, trackName string) (string, string) {
	if changeSet.Fingerprint != "" && changeSet.Fingerprint != existingTrack.Fingerprint {
		return "", ""
	}
	if changeSet.URL != "" && changeSet.URL != existingTrack.URL {
		return "", ""
	}
	if changeSet.Duration != 0 && changeSet.Duration != existingTrack.Duration {
		return "", ""
	}
	if changeSet.Weighting != 0 && changeSet.Weighting != existingTrack.Weighting {
		return "", ""
	}
	if changeSet.Collections != nil {
		return "", ""
	}
	var bespokeMsg string
	var bespokeLevel string
	for predicateID := range changeSet.Tags {
		config := predicateconfig.GetConfig(predicateID)
		if config.LoganneSilent {
			continue
		}
		if config.LoganneHumanReadable != nil {
			if bespokeMsg != "" {
				// More than one non-silent predicate with a bespoke message: fall back to generic.
				return "", ""
			}
			bespokeMsg = config.LoganneHumanReadable(trackName)
			if config.LoganneLevel != "" {
				bespokeLevel = config.LoganneLevel
			} else {
				bespokeLevel = "routine"
			}
		} else {
			// Non-silent predicate with no bespoke message: fall back to generic.
			return "", ""
		}
	}
	return bespokeMsg, bespokeLevel
}

/**
 * Updates or Creates fields about a track based on a given field
 *
 */
// updateCreateTrackDataByField updates or creates a track from the given TrackV3.
// It handles both scalar field writes and v3 tag writes, detecting actual changes
// and firing Loganne events.
// Returns the updated track, the action taken ("noChange", "trackUpdated", "trackAdded"),
// and any error.
func (store Datastore) updateCreateTrackDataByField(filterField string, value interface{}, track TrackV3, existingTrack Track, onlyMissing bool) (storedTrack Track, action string, err error) {
	// Return early if nothing has changed (scalars, tags, or collections).
	if !existingTrack.updateNeeded(track, onlyMissing) {
		slog.Debug("Update track not needed", "filterField", filterField, "value", value, "onlyMissing", onlyMissing)
		return existingTrack, "noChange", nil
	}

	slog.Info("update/create track", "filterField", filterField, "value", value)
	storedTrack = existingTrack

	// Apply scalar field updates.
	updateFields := []string{}
	if track.Duration != 0 {
		updateFields = append(updateFields, "duration = :duration")
	}
	if track.URL != "" {
		err = store.checkForDuplicateTrack("url", track.URL, filterField, value)
		if err != nil {
			return
		}
		updateFields = append(updateFields, "url = :url")
	}
	if track.Fingerprint != "" {
		err = store.checkForDuplicateTrack("fingerprint", track.Fingerprint, filterField, value)
		if err != nil {
			return
		}
		updateFields = append(updateFields, "fingerprint = :fingerprint")
	}
	if existingTrack.ID > 0 {
		if len(updateFields) > 0 {
			_, err = store.DB.NamedExec("UPDATE TRACK SET "+strings.Join(updateFields, ", ")+" WHERE "+filterField+" = :"+filterField, track)
		}
	} else {
		_, err = store.DB.NamedExec("INSERT INTO track(duration, url, fingerprint) values(:duration, :url, :fingerprint)", track)
	}
	if err != nil {
		return
	}
	// Fetch storedTrack to get the ID (needed for new inserts and subsequent writes).
	storedTrack, err = store.getTrackDataByField(filterField, value)
	if err != nil {
		return
	}

	// Set "added" tag for new tracks if neither the existing track nor the client provides it.
	if existingTrack.Tags.GetValue("added") == "" && (track.Tags == nil || len(track.Tags["added"]) == 0) {
		err = store.updateTagIfMissing(storedTrack.ID, "added", time.Now().Format(time.RFC3339))
		if err != nil {
			return
		}
	}

	// Sync collection membership to match the requested list.
	if track.Collections != nil {
		if existingTrack.Collections != nil {
			for _, existingCollection := range *existingTrack.Collections {
				remove := true
				for _, newCollection := range *track.Collections {
					if existingCollection.Slug == newCollection.Slug {
						remove = false
					}
				}
				if remove {
					err = store.removeTrackFromCollection(existingCollection.Slug, storedTrack.ID)
					if err != nil {
						return
					}
				}
			}
			for _, newCollection := range *track.Collections {
				add := true
				for _, existingCollection := range *existingTrack.Collections {
					if existingCollection.Slug == newCollection.Slug {
						add = false
					}
				}
				if add {
					err = store.addTrackToCollection(newCollection.Slug, storedTrack.ID)
					if err != nil {
						return
					}
				}
			}
		} else {
			for _, newCollection := range *track.Collections {
				err = store.addTrackToCollection(newCollection.Slug, storedTrack.ID)
				if err != nil {
					return
				}
			}
		}
	}

	// Apply v3 tags if provided.
	if track.Tags != nil {
		if onlyMissing {
			_, err = store.updateTagsV3IfMissing(storedTrack.ID, track.Tags)
		} else {
			_, err = store.updateTagsV3(storedTrack.ID, track.Tags)
		}
		if err != nil {
			return
		}
	}

	// Re-fetch after all writes so Loganne receives the complete updated state.
	storedTrack, err = store.getTrackDataByField(filterField, value)
	if err != nil {
		return
	}
	if existingTrack.ID > 0 {
		action = "trackUpdated"
		humanReadable, level := getBespokeLoganneMessage(track, existingTrack, storedTrack.getName())
		if humanReadable == "" {
			humanReadable = "Track " + storedTrack.getName() + " updated"
			level = "routine"
		}
		store.Loganne.post(action, humanReadable, storedTrack, existingTrack, level)
	} else {
		action = "trackAdded"
		store.Loganne.post(action, "New Track "+storedTrack.getName()+" added", storedTrack, existingTrack, "routine")
	}
	return
}

/**
 * Gets data about a track for a given value of a given field
 *
 */
func (store Datastore) getTrackDataByField(field string, value interface{}) (track Track, err error) {
	track = Track{}
	err = store.DB.Get(&track, "SELECT id, url, fingerprint, duration, weighting FROM track WHERE "+field+"=$1", value)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			err = errors.New("Track Not Found")
		}
		return
	}
	track.Tags, err = store.getAllTagsForTrack(track.ID)
	if err != nil {
		return
	}
	collections, err := store.getCollectionsByTrack(track.ID)
	track.Collections = &collections
	return
}

/**
 * Checks whether a track exists based on a given field
 *
 */
func (store Datastore) trackExists(field string, value interface{}) (found bool, err error) {
	err = store.DB.Get(&found, "SELECT 1 FROM track WHERE "+field+"=$1", value)
	if err != nil && err.Error() == "sql: no rows in result set" {
		err = nil
	}
	return
}
/**
 * Checks whether any other tracks are duplicating a given field
 *
 */
func (store Datastore) checkForDuplicateTrack(compareField string, compareValue interface{}, filterField string, filterValue interface{}) (err error) {
	var trackid int
	err = store.DB.Get(&trackid, "SELECT id FROM track WHERE "+compareField+" = $1 AND "+filterField+" != $2", compareValue, filterValue)
	if err != nil && err.Error() == "sql: no rows in result set" {
		err = nil
	}
	if (trackid != 0) {
		err = errors.New("Duplicate: track "+strconv.Itoa(trackid)+" has same "+compareField)
	}
	return
}


/**
 * Sets the weighting for a given track
 *
 */
func (store Datastore) setTrackWeighting(trackid int, newWeighting float64) (err error) {
	existingTrack, err := store.getTrackDataByField("id", trackid)
	if err != nil {
		return
	}
	oldWeighting := existingTrack.Weighting

	// No need to do anything if old and new values are the same
	if newWeighting == oldWeighting {
		return
	}
	slog.Info("Set Track Weighting", "trackid", trackid, "oldWeighting", oldWeighting, "newWeighting", newWeighting)

	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}

	// Any tracks currently with a higher cumulative weighting than this one should be shmooshed down to remove this one.
	// Read this track's weighting inside the UPDATE (under the same write lock) rather than
	// using the value read before the transaction began: if a concurrent update to this same
	// track commits in between, the stale value would subtract the wrong amount from
	// cum_weighting and leave a permanent gap between MAX(cum_weighting) and SUM(weighting).
	_, err = tx.Exec("UPDATE track SET cum_weighting = cum_weighting - (SELECT weighting FROM track WHERE id = $1) WHERE cum_weighting >= (SELECT cum_weighting FROM track WHERE id = $1)", trackid)
	if err != nil {
		slog.Warn("Can't bulk update cum_weightings; rolling back")
		_ = tx.Rollback()
		return
	}
	var newCumulativeWeighting float64

	// If there's a non zero weighting, then stick this track to the end of the cumulative weighting list
	if newWeighting > 0 {
		var max float64
		max, err = store.getMaxCumWeighting(tx)
		if err != nil {
			slog.Warn("Can't get max cum_weighting; rolling back")
			_ = tx.Rollback()
			return
		}
		newCumulativeWeighting = max + newWeighting

	// If the weighting is zero, then set the cumulative weighting to zero too, to avoid 2 tracks with the same weighting
	} else {
		newCumulativeWeighting = 0
	}
	_, err = tx.Exec("UPDATE track SET weighting = $1, cum_weighting = $2 WHERE id = $3", newWeighting, newCumulativeWeighting, trackid)
	if err != nil {
		slog.Warn("Can't update this track's weighting; rolling back")
		_ = tx.Rollback()
		return
	}
	err = tx.Commit();
	if err != nil {
		return
	}

	updatedTrack := existingTrack
	updatedTrack.Weighting = newWeighting
	humanReadableMessage := "Weighting for track "+updatedTrack.getName()+" updated from "+strconv.FormatFloat(oldWeighting, 'f', 2, 64)+" to "+strconv.FormatFloat(newWeighting, 'f', 2, 64)
	store.Loganne.post("trackWeightingUpdated", humanReadableMessage, updatedTrack, existingTrack, "detail")
	return
}

/**
 * Gets the weighting of a given track
 *
 */
func (store Datastore) getTrackWeighting(trackid int) (weighting float64, err error) {
	err = store.DB.Get(&weighting, "SELECT weighting FROM track WHERE id=$1", trackid)
	if err != nil && err.Error() == "sql: no rows in result set" {
		err = errors.New("Track Not Found")
	}
	return
}

/**
 * Gets the highest cumulative weighting value (defaults to 0)
 *
 */
func (store Datastore) getMaxCumWeighting(tx *sqlx.Tx) (maxcumweighting float64, err error) {
	err = tx.Get(&maxcumweighting, "SELECT IFNULL(MAX(cum_weighting), 0) FROM track")
	if maxcumweighting < 0 {
		err = errors.New("cum_weightings are negative, max: " + strconv.FormatFloat(maxcumweighting, 'f', -1, 64))
	}
	return
}


/**
 * Gets data about a random set of tracks from the database
 *
 */
func (store Datastore) getRandomTracks(count int) (tracks []Track, err error) {
	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	max, err := store.getMaxCumWeighting(tx)
	if err != nil {
		_ = tx.Rollback()
		return
	}

	tracks = []Track{}
	if max == 0 {
		_ = tx.Rollback()
		return
	}

	for i := 0; i < count; i++ {
		track := Track{}
		weighting := rand.Float64() * max
		err = tx.Get(&track, "SELECT id, url, fingerprint, duration, weighting, cum_weighting AS cumweight FROM track WHERE cum_weighting > $1 ORDER BY cum_weighting ASC LIMIT 1", weighting)
		track.RandWeight = weighting
		if err != nil {
			_ = tx.Rollback()
			return
		}
		track.Tags, err = store.getAllTagsForTrack(track.ID)
		if err != nil {
			_ = tx.Rollback()
			return
		}
		tracks = append(tracks, track)
	}
	err = tx.Commit();
	return
}

/**
 * Deletes a given track and all its tags
 *
 */
func (store Datastore) deleteTrack(trackid int) (err error) {
	slog.Info("Delete Track", "trackid", trackid)

	// Set the track's weighting to zero before deletion
	// So that the cumulative weighting of higher tracks get updated appropriately
	err = store.setTrackWeighting(trackid, 0)
	if (err != nil) {
		return
	}
	existingTrack, err := store.getTrackDataByField("id", trackid)
	if (err != nil) {
		return
	}
	_, err = store.DB.Exec("DELETE FROM tag WHERE trackid=$1", trackid)
	if (err != nil) {
		return
	}

	// Loop through each collection and remove separately, so that cum_weightings get updated appropriately
	collections, err := store.getCollectionsByTrack(trackid)
	if (err != nil) {
		return
	}
	for _, collection := range collections {
		err = store.removeTrackFromCollection(collection.Slug, trackid)
		if (err != nil) {
			return
		}
	}

	_, err = store.DB.Exec("DELETE FROM track WHERE id=$1", trackid)
	if (err != nil) {
		return
	}
	store.Loganne.post("trackDeleted", "Track "+existingTrack.getName()+" deleted", Track{}, existingTrack, "routine")
	return
}

/**
 * Writes a http response with a RDF representation of a given track
 */
func writeTrackRDFByField(store Datastore, w http.ResponseWriter, field string, value interface{}, rdfType string) {
	// Check existence first so we can return 404 for unknown tracks.
	// DB.Query returns empty rows (no error) when the track doesn't exist,
	// so we can't rely on the JOIN query alone to detect missing tracks.
	found, err := store.trackExists(field, value)
	if err != nil {
		writeRDFResponse(w, nil, rdfType, err)
		return
	}
	if !found {
		writeRDFResponse(w, nil, rdfType, errors.New("Track Not Found"))
		return
	}
	rows, err := store.DB.Query(`
		SELECT t.id, t.url, t.duration, tg.predicateid, tg.value, tg.uri
		FROM track t
		LEFT JOIN tag tg ON tg.trackid = t.id WHERE `+field+"=$1", value)
	if err != nil {
		writeRDFResponse(w, nil, rdfType, err)
		return
	}
	defer rows.Close()
	graph, _, err := rdfgen.TrackToRdf(rows)
	if err != nil {
		writeRDFResponse(w, nil, rdfType, err)
		return
	}
	writeRDFResponse(w, graph, rdfType, err)
}

/**
 * Writes a http response with the weighting of a given track
 */
func writeWeighting(store Datastore, w http.ResponseWriter, trackid int) {
	weighting, err := store.getTrackWeighting(trackid)
	weightingval := strconv.FormatFloat(weighting, 'f', -1, 64)
	writePlainResponse(w, weightingval, err)
}

/**
 * Deletes a given track and writes a response with no content
 */
func deleteTrackHandler(store Datastore, w http.ResponseWriter, trackid int) {
	err := store.deleteTrack(trackid)
	w.Header().Set("Track-Action", "trackDeleted")
	writeContentlessResponse(w, err)
}

