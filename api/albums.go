package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"

	"lucos_media_metadata_api/rdfgen"
)

// AlbumV3 is the v3 wire representation of an album.
type AlbumV3 struct {
	ID    int     `json:"id"`
	Name  string  `json:"name"`
	URI   string  `json:"uri"`
	Image *string `json:"image,omitempty"`
}

// AlbumListV3 wraps a paginated list of albums.
type AlbumListV3 struct {
	Albums     []AlbumV3 `json:"albums"`
	TotalPages int       `json:"totalPages"`
	Page       int       `json:"page"`
	TotalItems int       `json:"totalItems"`
}

// albumURI builds the canonical URI for an album using the manager origin.
// The URI uses the manager's path (/albums/{id}) rather than the API's v3 routing
// so that content negotiation can serve an HTML page via the manager.
func (store Datastore) albumURI(id int) string {
	return store.ManagerOrigin + "/albums/" + strconv.Itoa(id)
}

// ParseAlbumIDFromURI extracts the numeric album ID from a URI whose path ends
// with /albums/{id}. Returns an error if the path doesn't match or the id
// is not a positive integer.
func ParseAlbumIDFromURI(uri string) (int, error) {
	// Strip any trailing slash, then take the last path segment.
	trimmed := strings.TrimSuffix(uri, "/")
	idx := strings.LastIndex(trimmed, "/")
	if idx < 0 {
		return 0, errors.New("album URI has no path separator")
	}
	segment := trimmed[idx+1:]
	id, err := strconv.Atoi(segment)
	if err != nil || id <= 0 {
		return 0, errors.New("album URI does not end with a valid album id")
	}
	// Also verify the preceding segment is "albums".
	before := trimmed[:idx]
	if !strings.HasSuffix(before, "/albums") {
		return 0, errors.New("album URI path does not match /albums/{id}")
	}
	return id, nil
}

// getAllAlbums returns a paginated list of albums, optionally filtered by a
// case-insensitive substring match on name via the q parameter.
func (store Datastore) getAllAlbums(rawpage, q string) (list AlbumListV3, err error) {
	const standardLimit = 20

	offset, limit := parsePageParam(rawpage, standardLimit)

	page, parseErr := strconv.Atoi(rawpage)
	if parseErr != nil || page < 1 {
		page = 1
	}

	type albumRow struct {
		ID    int            `db:"id"`
		Name  string         `db:"name"`
		Image sql.NullString `db:"image"`
	}

	var total int
	var rows []albumRow
	if q != "" {
		like := "%" + q + "%"
		err = store.DB.Get(&total, "SELECT COUNT(*) FROM album WHERE name LIKE $1", like)
		if err != nil {
			return
		}
		err = store.DB.Select(&rows, "SELECT id, name, image FROM album WHERE name LIKE $1 ORDER BY name LIMIT $2 OFFSET $3", like, limit, offset)
	} else {
		err = store.DB.Get(&total, "SELECT COUNT(*) FROM album")
		if err != nil {
			return
		}
		err = store.DB.Select(&rows, "SELECT id, name, image FROM album ORDER BY name LIMIT $1 OFFSET $2", limit, offset)
	}
	if err != nil {
		return
	}

	albums := make([]AlbumV3, len(rows))
	for i, row := range rows {
		albums[i] = AlbumV3{
			ID:    row.ID,
			Name:  row.Name,
			URI:   store.albumURI(row.ID),
			Image: nullStringToPtr(row.Image),
		}
	}

	list = AlbumListV3{
		Albums:     albums,
		TotalPages: int(math.Ceil(float64(total) / float64(standardLimit))),
		Page:       page,
		TotalItems: total,
	}
	return
}

// getAlbumByID returns a single album by its integer ID.
func (store Datastore) getAlbumByID(id int) (album AlbumV3, err error) {
	type albumRow struct {
		ID    int            `db:"id"`
		Name  string         `db:"name"`
		Image sql.NullString `db:"image"`
	}
	var row albumRow
	err = store.DB.Get(&row, "SELECT id, name, image FROM album WHERE id = $1", id)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			err = errors.New("Album Not Found")
		}
		return
	}
	album = AlbumV3{
		ID:    row.ID,
		Name:  row.Name,
		URI:   store.albumURI(row.ID),
		Image: nullStringToPtr(row.Image),
	}
	return
}

// setAlbumImage sets an album's image and tells Loganne, returning whether it changed.
// With onlyMissing, an existing image is kept.  With onlyUnused, an image which
// any album already has isn't used.  The update checks these itself, so it's safe
// against changes made since the caller last looked.
func (store Datastore) setAlbumImage(id int, image string, onlyMissing bool, onlyUnused bool) (changed bool, err error) {
	result, err := store.DB.Exec(`UPDATE album SET image = $1 WHERE id = $2 AND image IS NOT $1
		AND (NOT $3 OR image IS NULL)
		AND (NOT $4 OR NOT EXISTS (SELECT 1 FROM album WHERE image = $1))`, image, id, onlyMissing, onlyUnused)
	if err != nil {
		return
	}
	rows, err := result.RowsAffected()
	if err != nil || rows == 0 {
		return
	}
	album, err := store.getAlbumByID(id)
	if err != nil {
		return
	}
	store.Loganne.albumPost("albumUpdated", "Album \""+album.Name+"\" image changed", album, true, "detail")
	return true, nil
}

// createAlbum inserts a new album with the given name and returns the created AlbumV3.
// Returns a "duplicate_name" error if the name already exists.
func (store Datastore) createAlbum(name string, image *string) (album AlbumV3, err error) {
	slog.Info("Create Album", "name", name)
	if image != nil && *image == "" {
		image = nil
	}
	result, err := store.DB.Exec("INSERT INTO album(name, image) VALUES($1, $2)", name, image)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			err = errors.New("album_duplicate_name")
		}
		return
	}
	id64, err := result.LastInsertId()
	if err != nil {
		return
	}
	album = AlbumV3{
		ID:    int(id64),
		Name:  name,
		URI:   store.albumURI(int(id64)),
		Image: image,
	}
	store.Loganne.albumPost("albumCreated", "Album \""+name+"\" created", album, true, "")
	return
}

// updateAlbum renames an existing album and optionally sets (or, with "", clears) its image.
// Nothing is written or sent to Loganne if neither would change.
// Returns "Album Not Found" if the id doesn't exist.
func (store Datastore) updateAlbum(id int, name string, image *string) (album AlbumV3, err error) {
	current, err := store.getAlbumByID(id)
	if err != nil {
		return
	}
	if current.Name == name && !optionalFieldChanged(current.Image, image) {
		return current, nil
	}
	slog.Info("Update Album", "id", id, "name", name)

	// Wrap both operations in a transaction to ensure atomicity.
	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.Exec("UPDATE album SET name = $1 WHERE id = $2", name, id)
	if err != nil {
		_ = tx.Rollback()
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			err = errors.New("album_duplicate_name")
		}
		return
	}
	rows, err := result.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return
	}
	if rows == 0 {
		_ = tx.Rollback()
		err = errors.New("Album Not Found")
		return
	}

	if image != nil {
		if _, err = tx.Exec("UPDATE album SET image = NULLIF($1, '') WHERE id = $2", *image, id); err != nil {
			return
		}
	}

	// Cascade the name change to all tag rows referencing this album.
	albumURI := store.albumURI(id)
	_, err = tx.Exec(
		"UPDATE tag SET value = $1 WHERE predicateid = 'album' AND uri = $2",
		name, albumURI,
	)
	if err != nil {
		_ = tx.Rollback()
		return
	}

	// Commit both operations atomically.
	err = tx.Commit()
	if err != nil {
		return
	}

	album, err = store.getAlbumByID(id)
	if err != nil {
		return
	}
	store.Loganne.albumPost("albumUpdated", "Album \""+name+"\" updated", album, true, "")
	return
}

// deleteAlbum removes an album by id.
// Returns an error if any tracks reference it.
func (store Datastore) deleteAlbum(id int) error {
	slog.Info("Delete Album", "id", id)
	// First check the album exists.
	album, err := store.getAlbumByID(id)
	if err != nil {
		return err
	}
	// Check no tag rows reference this album URI.
	var count int
	err = store.DB.Get(&count, "SELECT COUNT(*) FROM tag WHERE predicateid = 'album' AND uri = $1", album.URI)
	if err != nil {
		return err
	}
	if count > 0 {
		return errors.New("album_in_use")
	}
	_, err = store.DB.Exec("DELETE FROM album WHERE id = $1", id)
	if err != nil {
		return err
	}
	store.Loganne.albumPost("albumDeleted", "Album \""+album.Name+"\" deleted", album, false, "")
	return nil
}

// mergeAlbums merges one or more source albums into the target album.
// In a single transaction it repoints all tag rows referencing source album
// URIs to the target album URI, then deletes the source album records.
// An albumMerged Loganne event is emitted for each source deleted.
// Returns the updated target album on success.
func (store Datastore) mergeAlbums(targetID int, sourceIDs []int) (album AlbumV3, err error) {
	slog.Info("Merge Albums", "targetID", targetID, "sourceIDs", sourceIDs)

	// Validate: target must not be listed as a source.
	for _, id := range sourceIDs {
		if id == targetID {
			err = errors.New("merge_target_in_sources")
			return
		}
	}

	// Verify target exists.
	target, err := store.getAlbumByID(targetID)
	if err != nil {
		return
	}

	// Verify all source albums exist upfront.
	sources := make([]AlbumV3, len(sourceIDs))
	for i, id := range sourceIDs {
		var src AlbumV3
		src, err = store.getAlbumByID(id)
		if err != nil {
			return
		}
		sources[i] = src
	}

	targetURI := store.albumURI(targetID)

	tx, err := store.DB.Beginx()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()

	for _, src := range sources {
		// Repoint all tag rows that reference this source album URI.
		_, err = tx.Exec(
			"UPDATE tag SET uri = $1, value = $2 WHERE predicateid = 'album' AND uri = $3",
			targetURI, target.Name, src.URI,
		)
		if err != nil {
			_ = tx.Rollback()
			return
		}
		// Delete the source album record.
		_, err = tx.Exec("DELETE FROM album WHERE id = $1", src.ID)
		if err != nil {
			_ = tx.Rollback()
			return
		}
	}

	// The target keeps its image; without one it takes the first from the sources.
	if target.Image == nil {
		for _, src := range sources {
			if src.Image != nil {
				if _, err = tx.Exec("UPDATE album SET image = $1 WHERE id = $2", *src.Image, targetID); err != nil {
					return
				}
				target.Image = src.Image
				break
			}
		}
	}

	err = tx.Commit()
	if err != nil {
		return
	}

	// Emit albumMerged event for each deleted source album.
	for _, src := range sources {
		store.Loganne.albumMergedPost("albumMerged", "Album \""+src.Name+"\" merged into \""+target.Name+"\"", src, target)
	}

	album = target
	return
}

// ResolveOrCreateAlbumByName satisfies the predicateconfig.NameURIResolver interface.
// It looks up an album by name (creating it if absent) and returns its URI.
func (store Datastore) ResolveOrCreateAlbumByName(name string) (string, error) {
	album, err := store.resolveOrCreateAlbumByName(name)
	if err != nil {
		return "", err
	}
	return album.URI, nil
}

// ResolveAlbumNameFromURI satisfies the predicateconfig.NameURIResolver interface.
// It extracts the album id from a URI and returns the album's name.
func (store Datastore) ResolveAlbumNameFromURI(uri string) (string, error) {
	return store.resolveAlbumNameFromURI(uri)
}

// resolveOrCreateAlbumByName looks up an album by name. If no album with that
// name exists, one is created. Wired up via ResolveOrCreateAlbumByName as the
// ResolveNameToURI function for the album predicate in the predicateconfig registry.
func (store Datastore) resolveOrCreateAlbumByName(name string) (album AlbumV3, err error) {
	type albumRow struct {
		ID    int            `db:"id"`
		Name  string         `db:"name"`
		Image sql.NullString `db:"image"`
	}
	var row albumRow
	err = store.DB.Get(&row, "SELECT id, name, image FROM album WHERE name = $1", name)
	if err == nil {
		album = AlbumV3{ID: row.ID, Name: row.Name, URI: store.albumURI(row.ID), Image: nullStringToPtr(row.Image)}
		return
	}
	if err.Error() != "sql: no rows in result set" {
		return
	}
	err = nil
	return store.createAlbum(name, nil)
}

// resolveAlbumNameFromURI extracts the album id from a URI and returns the
// album's name. Used on write to populate the tag value when an album tag
// is written with a URI only.
func (store Datastore) resolveAlbumNameFromURI(uri string) (name string, err error) {
	id, err := ParseAlbumIDFromURI(uri)
	if err != nil {
		return
	}
	album, err := store.getAlbumByID(id)
	if err != nil {
		return
	}
	name = album.Name
	return
}

// writeAlbumRDFByID writes an RDF representation of a single album.
func writeAlbumRDFByID(store Datastore, w http.ResponseWriter, id int, rdfType string) {
	album, err := store.getAlbumByID(id)
	if err != nil {
		writeRDFResponse(w, nil, rdfType, err)
		return
	}
	graph, err := rdfgen.AlbumToRdf([]rdfgen.AlbumData{{ID: album.ID, Name: album.Name, Image: album.Image}})
	writeRDFResponse(w, graph, rdfType, err)
}

// AlbumsV3Controller handles all requests to /v3/albums endpoints.
func (store Datastore) AlbumsV3Controller(w http.ResponseWriter, r *http.Request) {
	normalisedpath := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v3/albums"), "/")
	pathparts := strings.Split(normalisedpath, "/")

	slog.Debug("Albums v3 controller", "method", r.Method, "pathparts", pathparts)

	if len(pathparts) <= 1 && pathparts[0] == "" {
		// /v3/albums
		switch r.Method {
		case "GET":
			list, err := store.getAllAlbums(r.URL.Query().Get("page"), r.URL.Query().Get("q"))
			if err != nil {
				writeV3Error(w, err)
				return
			}
			writeJSONResponse(w, list, nil)
		case "POST":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				writeV3Error(w, err)
				return
			}
			var input struct {
				Name  string  `json:"name"`
				Image *string `json:"image"`
			}
			if err = json.Unmarshal(body, &input); err != nil || input.Name == "" {
				writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must include a non-empty \"name\" field", "bad_request")
				return
			}
			if !validateImage(w, input.Image) {
				return
			}
			album, err := store.createAlbum(input.Name, input.Image)
			if err != nil {
				if err.Error() == "album_duplicate_name" {
					writeV3ErrorResponse(w, http.StatusConflict, "An album with that name already exists", "duplicate_name")
					return
				}
				writeV3Error(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, max-age=0, no-store, must-revalidate")
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(album)
		default:
			MethodNotAllowed(w, []string{"GET", "POST"})
		}
	} else if len(pathparts) == 2 && pathparts[1] == "image" {
		// /v3/albums/image
		store.albumImageController(w, r)
	} else if len(pathparts) == 2 && pathparts[1] == "merge" {
		// /v3/albums/merge
		if r.Method != "POST" {
			MethodNotAllowed(w, []string{"POST"})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeV3Error(w, err)
			return
		}
		var input struct {
			TargetID  int   `json:"targetId"`
			SourceIDs []int `json:"sourceIds"`
		}
		if err = json.Unmarshal(body, &input); err != nil || input.TargetID <= 0 || len(input.SourceIDs) == 0 {
			writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must include a positive \"targetId\" and a non-empty \"sourceIds\" array", "bad_request")
			return
		}
		album, err := store.mergeAlbums(input.TargetID, input.SourceIDs)
		if err != nil {
			if err.Error() == "merge_target_in_sources" {
				writeV3ErrorResponse(w, http.StatusBadRequest, "Target album cannot also be listed as a source", "bad_request")
				return
			}
			writeV3Error(w, err)
			return
		}
		writeJSONResponse(w, album, nil)
	} else if len(pathparts) == 2 {
		// /v3/albums/{id}
		id, err := strconv.Atoi(pathparts[1])
		if err != nil || id <= 0 {
			writeV3ErrorResponse(w, http.StatusNotFound, "Album Not Found", "not_found")
			return
		}
		switch r.Method {
		case "GET":
			isRDF, mime := prefersRDF(r)
			if isRDF {
				writeAlbumRDFByID(store, w, id, mime)
				return
			}
			album, err := store.getAlbumByID(id)
			if err != nil {
				writeV3Error(w, err)
				return
			}
			writeJSONResponse(w, album, nil)
		case "PUT":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				writeV3Error(w, err)
				return
			}
			var input struct {
				Name  string  `json:"name"`
				Image *string `json:"image"`
			}
			if err = json.Unmarshal(body, &input); err != nil || input.Name == "" {
				writeV3ErrorResponse(w, http.StatusBadRequest, "Request body must include a non-empty \"name\" field", "bad_request")
				return
			}
			if !validateImage(w, input.Image) {
				return
			}
			album, err := store.updateAlbum(id, input.Name, input.Image)
			if err != nil {
				if err.Error() == "album_duplicate_name" {
					writeV3ErrorResponse(w, http.StatusConflict, "An album with that name already exists", "duplicate_name")
					return
				}
				writeV3Error(w, err)
				return
			}
			writeJSONResponse(w, album, nil)
		case "DELETE":
			err := store.deleteAlbum(id)
			if err != nil {
				if err.Error() == "album_in_use" {
					writeV3ErrorResponse(w, http.StatusConflict, "Album is referenced by one or more tracks", "in_use")
					return
				}
				writeV3Error(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			MethodNotAllowed(w, []string{"GET", "PUT", "DELETE"})
		}
	} else {
		writeV3ErrorResponse(w, http.StatusNotFound, "Album Endpoint Not Found", "not_found")
	}
}
