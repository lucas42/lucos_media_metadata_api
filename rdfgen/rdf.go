package rdfgen

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "github.com/mattn/go-sqlite3"
	"github.com/deiu/rdf2go"

	"lucos_media_metadata_api/predicateconfig"
)

// SKOS and XSD URIs used in the SKOS concept scheme declarations.
const (
	skosConceptScheme = "http://www.w3.org/2004/02/skos/core#ConceptScheme"
	skosConcept       = "http://www.w3.org/2004/02/skos/core#Concept"
	skosInScheme      = "http://www.w3.org/2004/02/skos/core#inScheme"
	skosNotation      = "http://www.w3.org/2004/02/skos/core#notation"
	skosPrefLabel     = "http://www.w3.org/2004/02/skos/core#prefLabel"
	rdfType           = "http://www.w3.org/1999/02/22-rdf-syntax-ns#type"
	rdfsComment       = "http://www.w3.org/2000/01/rdf-schema#comment"
	xsdInteger        = "http://www.w3.org/2001/XMLSchema#integer"
)

/**
 * A struct for holding data about a given track
 */
type Track struct {
	Fingerprint string            `json:"fingerprint"`
	Duration    int               `json:"duration"`
	URL         string            `json:"url"`
	ID          int               `json:"trackid"`
	Tags        map[string]string `json:"tags"`
	Weighting   float64           `json:"weighting"`
}



// resolvePredicateURI expands a predicate URI from the registry.
// URIs starting with "/" are relative to APP_ORIGIN and are prefixed at runtime.
// All other URIs are used as-is.
func resolvePredicateURI(predicateURI string, appOrigin string) string {
	if strings.HasPrefix(predicateURI, "/") {
		return appOrigin + predicateURI
	}
	return predicateURI
}

// Map a predicate/value/uri triplet into predicate URI + list of RDF objects.
// uri is the value from the tag's uri column (may be nil/empty for legacy data);
// for predicates that produce IRI objects, uri takes precedence over value when set.
// appOrigin is used for vocabulary URIs (ontology predicates);
// mediaMetadataManagerOrigin is used for resource URIs (tracks, albums, search).
func mapPredicate(predicateID string, value string, uri *string, mediaMetadataManagerOrigin string, appOrigin string) (string, []rdf2go.Term) {

	// Dispatch on PredicateConfig for all explicitly registered predicates
	// (Literal, URIObject, MBIDPrefix, and explicitly-omitted ones like lastSuccessfulPlay).
	if rdfConfig, ok := predicateconfig.Get(predicateID); ok {
		switch rdfConfig.ValueShape {
		case predicateconfig.ValueShapeLiteral:
			predicateURI := resolvePredicateURI(rdfConfig.PredicateURI, appOrigin)
			return predicateURI, []rdf2go.Term{rdf2go.NewLiteral(value)}
		case predicateconfig.ValueShapeURIObject:
			predicateURI := resolvePredicateURI(rdfConfig.PredicateURI, appOrigin)
			if uri == nil || *uri == "" {
				return "", nil // skip tags with no URI — value alone is not a valid IRI
			}
			return predicateURI, []rdf2go.Term{rdf2go.NewResource(*uri)}
		case predicateconfig.ValueShapeMBIDPrefix:
			predicateURI := resolvePredicateURI(rdfConfig.PredicateURI, appOrigin)
			return predicateURI, []rdf2go.Term{rdf2go.NewResource(rdfConfig.URIPrefix + value)}
		case predicateconfig.ValueShapeOmit:
			// Explicitly suppressed from RDF output (e.g. lastSuccessfulPlay).
			return "", nil
		default:
			return "", nil // unknown shape — omit rather than emitting a potentially wrong triple
		}
	}

	// Predicate not in registry — omit rather than emitting an orphan triple.
	// All predicates with in-use data must be explicitly registered above.
	return "", nil
}


// ExportRDF queries the live database and atomically publishes a Turtle export file.
//
// Database access: the DB is opened directly (no file copy) with snapshot isolation
// provided by SQLite WAL mode. The volume mount must be read-write (not :ro) so SQLite
// can manage the WAL shared-memory (-shm) file; _query_only=true then restores the
// defence-in-depth that :ro previously provided by making the connection structurally
// incapable of writing. _busy_timeout=10000 aligns with the api's setting.
//
// Atomic publish: output is serialized to a temp file in the same directory as outFile
// then renamed into place, so the api's http.ServeFile always sees either the old
// complete file or the new one — never a partial write.
func ExportRDF(dbPath, outFile string) error {
	db, err := sql.Open("sqlite3", dbPath+"?_busy_timeout=10000&_query_only=true")
	if err != nil {
		return err
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT t.id, t.url, t.duration, tg.predicateid, tg.value, tg.uri
		FROM track t
		LEFT JOIN tag tg ON tg.trackid = t.id
		ORDER BY t.id
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	albumRows, err := db.Query(`SELECT id, name, image FROM album ORDER BY id`)
	if err != nil {
		return err
	}
	defer albumRows.Close()

	artistRows, err := db.Query(`SELECT id, name, person_uri, image FROM artist ORDER BY id`)
	if err != nil {
		return err
	}
	defer artistRows.Close()

	ontologyGraph, err := OntologyToRdf()
	if err != nil {
		return err
	}
	g, trackCount, err := TrackToRdf(rows)
	if err != nil {
		return err
	}
	if trackCount == 0 {
		return fmt.Errorf("sanity check failed: export produced 0 tracks; refusing to overwrite output file")
	}
	var albums []AlbumData
	for albumRows.Next() {
		var a AlbumData
		var image sql.NullString
		if err := albumRows.Scan(&a.ID, &a.Name, &image); err != nil {
			return err
		}
		if image.Valid {
			a.Image = &image.String
		}
		albums = append(albums, a)
	}
	if err := albumRows.Err(); err != nil {
		return err
	}
	albumGraph, err := AlbumToRdf(albums)
	if err != nil {
		return err
	}
	g.Merge(albumGraph)

	var artists []ArtistData
	for artistRows.Next() {
		var a ArtistData
		var personURIRaw, image sql.NullString
		if err := artistRows.Scan(&a.ID, &a.Name, &personURIRaw, &image); err != nil {
			return err
		}
		if image.Valid {
			a.Image = &image.String
		}
		if personURIRaw.Valid && personURIRaw.String != "" {
			a.PersonURI = &personURIRaw.String
		}
		artists = append(artists, a)
	}
	if err := artistRows.Err(); err != nil {
		return err
	}
	artistGraph, err := ArtistToRdf(artists)
	if err != nil {
		return err
	}
	g.Merge(artistGraph)
	g.Merge(ontologyGraph)

	// Serialize to a temp file on the same filesystem, then rename atomically.
	// Consumers only ever see a complete file; a mid-serialize failure never
	// corrupts the previously-good export.
	tmp, err := os.CreateTemp(filepath.Dir(outFile), "*.ttl.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp output file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op if rename succeeds; cleans up on any error path

	if err := g.Serialize(tmp, "turtle"); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to serialize RDF: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temp output file: %w", err)
	}
	if err := os.Rename(tmpPath, outFile); err != nil {
		return fmt.Errorf("failed to atomically publish output file: %w", err)
	}
	return nil
}
// TrackToRdf converts a query result over the track+tag join into an RDF graph.
// It returns the graph, the number of distinct tracks emitted, and any error.
// The caller should treat trackCount == 0 as a sign something went wrong.
func TrackToRdf(rows *sql.Rows) (*rdf2go.Graph, int, error) {
	mediaMetadataManagerOrigin := os.Getenv("MEDIA_METADATA_MANAGER_ORIGIN")
	appOrigin := os.Getenv("APP_ORIGIN")
	g := rdf2go.NewGraph("")
	moTrack := rdf2go.NewResource("http://purl.org/ontology/mo/Track")
	g.AddTriple(moTrack,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class"),
	)
	g.AddTriple(moTrack,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Track", "en"),
	)
	g.AddTriple(
		moTrack,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/hasCategory"),
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
	)
	g.AddTriple(
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Musical", "en"),
	)
	var lastTrackID int
	var subject rdf2go.Term
	trackCount := 0

	for rows.Next() {
		var urlStr string
		var trackID int
		var duration *int
		var predicateID, value, uri *string

		if err := rows.Scan(&trackID, &urlStr, &duration, &predicateID, &value, &uri); err != nil {
			return g, trackCount, err
		}

		if trackID != lastTrackID {
			trackCount++
			subject = rdf2go.NewResource(fmt.Sprintf("%s/tracks/%d", mediaMetadataManagerOrigin, trackID))
			g.AddTriple(subject,
				rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
				rdf2go.NewResource("http://purl.org/ontology/mo/Track"))

			if urlStr != "" {
				g.AddTriple(subject, rdf2go.NewResource("http://purl.org/dc/terms/identifier"),
					rdf2go.NewLiteral(urlStr))
			}
			if duration != nil {
				durLiteral := rdf2go.NewLiteralWithDatatype(
					"PT"+strconv.Itoa(*duration)+"S",
					rdf2go.NewResource("http://www.w3.org/2001/XMLSchema#duration"),
				)
				g.AddTriple(subject, rdf2go.NewResource("http://purl.org/ontology/mo/duration"), durLiteral)
			}
			lastTrackID = trackID
		}

		if predicateID != nil && value != nil {
			predURI, objs := mapPredicate(*predicateID, *value, uri, mediaMetadataManagerOrigin, appOrigin)
			for _, obj := range objs {
				g.AddTriple(subject, rdf2go.NewResource(predURI), obj)
			}
		}
	}

	if err := rows.Err(); err != nil {
		return g, trackCount, err
	}
	return g, trackCount, nil
}
func addDepiction(g *rdf2go.Graph, subject rdf2go.Term, image *string) {
	if image != nil && *image != "" {
		g.AddTriple(subject, rdf2go.NewResource("http://xmlns.com/foaf/0.1/depiction"), rdf2go.NewResource(*image))
	}
}

// AlbumData holds the fields needed by AlbumToRdf to build album RDF triples.
type AlbumData struct {
	ID   int
	Name string
	Image     *string // nil if none
}

// AlbumToRdf converts a slice of albums into an RDF graph.
// Emits rdf:type mo:Record and skos:prefLabel for each album,
// plus type-level metadata for mo:Record itself so the document is self-contained.
func AlbumToRdf(albums []AlbumData) (*rdf2go.Graph, error) {
	mediaMetadataManagerOrigin := os.Getenv("MEDIA_METADATA_MANAGER_ORIGIN")
	g := rdf2go.NewGraph("")
	moRecord := rdf2go.NewResource("http://purl.org/ontology/mo/Record")
	g.AddTriple(moRecord,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class"),
	)
	g.AddTriple(moRecord,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Album", "en"),
	)
	g.AddTriple(
		moRecord,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/hasCategory"),
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
	)
	g.AddTriple(
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Musical", "en"),
	)

	for _, album := range albums {
		subject := rdf2go.NewResource(fmt.Sprintf("%s/albums/%d", mediaMetadataManagerOrigin, album.ID))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
			rdf2go.NewResource("http://purl.org/ontology/mo/Record"))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
			rdf2go.NewLiteral(album.Name))
		addDepiction(g, subject, album.Image)
	}

	return g, nil
}

// ArtistData holds the fields needed by ArtistToRdf to build artist RDF triples.
type ArtistData struct {
	ID        int
	Name      string
	PersonURI *string // nil if no identity link (ADR-0009)
	Image     *string // nil if none
}

// ArtistToRdf converts a slice of artists into an RDF graph.
// Emits rdf:type mo:MusicArtist and skos:prefLabel for each artist,
// plus type-level metadata so the document is self-contained.
//
// When PersonURI is non-nil and non-empty, also emits:
//   - owl:sameAs → the eolas:Person URI (joins the arachne closure)
//   - eolas:preferredIdentifier → the same URI (declares the eolas Person canonical,
//     so the merged search-index document uses a deterministic id — ADR-0009)
//
// Crucially, it emits mo:MusicArtist rdfs:subClassOf foaf:Agent alongside
// foaf:Agent skos:prefLabel "Agent"@en. Without the prefLabel for foaf:Agent,
// the arachne ingestor (ADR-0004 Phase 2) will fail with a ValueError when it
// walks the subclass chain and finds an unlabelled parent class.
func ArtistToRdf(artists []ArtistData) (*rdf2go.Graph, error) {
	mediaMetadataManagerOrigin := os.Getenv("MEDIA_METADATA_MANAGER_ORIGIN")
	g := rdf2go.NewGraph("")

	moMusicArtist := rdf2go.NewResource("http://purl.org/ontology/mo/MusicArtist")
	foafAgent := rdf2go.NewResource("http://xmlns.com/foaf/0.1/Agent")
	owlClass := rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class")
	rdfsSubClassOf := rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#subClassOf")

	// mo:MusicArtist class metadata
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		owlClass,
	)
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Artist", "en"),
	)
	g.AddTriple(moMusicArtist, rdfsSubClassOf, foafAgent)
	g.AddTriple(
		moMusicArtist,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/hasCategory"),
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
	)
	g.AddTriple(
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"),
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Musical", "en"),
	)

	// foaf:Agent parent class — must have a prefLabel so arachne's ingestor
	// (ADR-0004) can label the class when walking the subclass chain.
	g.AddTriple(foafAgent,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		owlClass,
	)
	g.AddTriple(foafAgent,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Agent", "en"),
	)

	for _, artist := range artists {
		subject := rdf2go.NewResource(fmt.Sprintf("%s/artists/%d", mediaMetadataManagerOrigin, artist.ID))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
			rdf2go.NewResource("http://purl.org/ontology/mo/MusicArtist"))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
			rdf2go.NewLiteral(artist.Name))
		addDepiction(g, subject, artist.Image)

		// ADR-0009 identity link: emit owl:sameAs + eolas:preferredIdentifier when
		// a manually-curated eolas:Person URI is stored for this artist.  Groups and
		// un-curated artists have a nil PersonURI and emit no link triples.
		if artist.PersonURI != nil && *artist.PersonURI != "" {
			personURI := rdf2go.NewResource(*artist.PersonURI)
			g.AddTriple(subject,
				rdf2go.NewResource("http://www.w3.org/2002/07/owl#sameAs"),
				personURI)
			g.AddTriple(subject,
				rdf2go.NewResource("https://eolas.l42.eu/ontology/preferredIdentifier"),
				personURI)
		}
	}

	return g, nil
}

func OntologyToRdf() (*rdf2go.Graph, error) {
	appOrigin := os.Getenv("APP_ORIGIN")
	if appOrigin == "" {
		return nil, fmt.Errorf("APP_ORIGIN not set")
	}

	ontologyURI := appOrigin + "/ontology"
	g := rdf2go.NewGraph(ontologyURI)

	// Define some common URIs
	owlDatatypeProperty := rdf2go.NewResource("http://www.w3.org/2002/07/owl#DatatypeProperty")
	owlObjectProperty := rdf2go.NewResource("http://www.w3.org/2002/07/owl#ObjectProperty")
	moTrack := rdf2go.NewResource("http://purl.org/ontology/mo/Track")

	// Add ontology metadata first
	ontologyRes := rdf2go.NewResource(ontologyURI)
	g.AddTriple(ontologyRes,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Ontology"))
	g.AddTriple(ontologyRes,
		rdf2go.NewResource("http://purl.org/dc/terms/title"),
		rdf2go.NewLiteralWithLanguage("Media Metadata Manager Ontology", "en"))
	g.AddTriple(ontologyRes,
		rdf2go.NewResource("http://purl.org/dc/terms/description"),
		rdf2go.NewLiteral("An ontology defining custom properties used by the Media Metadata Manager RDF exporter."))

	// Helper for adding a property definition
	addProperty := func(localName, label string, propertyType rdf2go.Term, rangeURI rdf2go.Term, comment string, inverse string, inverseLabel string) {
		subject := rdf2go.NewResource(fmt.Sprintf("%s#%s", ontologyURI, localName))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
			propertyType)
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
			rdf2go.NewLiteralWithLanguage(label, "en"))
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#domain"),
			moTrack)
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#range"),
			rangeURI)
		g.AddTriple(subject,
			rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#comment"),
			rdf2go.NewLiteral(comment))
		if inverse != "" {
			inverse_uri := rdf2go.NewResource(fmt.Sprintf("%s#%s", ontologyURI, inverse))
			g.AddTriple(subject,
				rdf2go.NewResource("http://www.w3.org/2002/07/owl#inverseOf"),
				inverse_uri)
			g.AddTriple(inverse_uri,
				rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
				propertyType)
			g.AddTriple(inverse_uri,
				rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
				rdf2go.NewLiteralWithLanguage(inverseLabel, "en"))
		}
	}

	// Define all custom ontology properties from mapPredicate
	addProperty("dateAdded", "Date added", owlDatatypeProperty,
		rdf2go.NewResource("http://www.w3.org/2001/XMLSchema#dateTime"),
		"The date the track was added to the collection.", "", "")

	addProperty("trigger", "Trigger (offence)", owlObjectProperty,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Offence"),
		"Any potential triggers or offence covered by the track's subject matter.", "", "")

	addProperty("memory", "Memory", owlObjectProperty,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Memory"),
		"What this song reminds Luke of.", "", "")

	addProperty("soundtrack", "Soundtrack", owlObjectProperty,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/CreativeWork"),
		"Creative Work whose soundtrack this track appears in.", "", "")

	addProperty("theme_tune", "Theme tune", owlObjectProperty,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/CreativeWork"),
		"Creative Work this track is the primary theme tune of.", "", "")

	addProperty("availability", "Availability", owlObjectProperty,
		rdf2go.NewResource(fmt.Sprintf("%s#availabilityScheme", ontologyURI)),
		"How easy it would be to replace this track if something happened to my collection.", "", "")

	addProperty("about", "About", owlObjectProperty,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#Resource"),
		"Concepts which are the primary topic of this track.", "subjectOf", "Subject Of")

	addProperty("mentions", "Mentions", owlObjectProperty,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#Resource"),
		"Concepts which are mentioned or alluded to by this track.", "mentionedBy", "Mentioned By")

	addProperty("associatedWith", "Associated With", owlObjectProperty,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#Resource"),
		"Concepts this track is associated with, though it isn't about them. The association may come from the content or be purely cultural (e.g. a song tied to Christmas by when it was released).", "associatedTrack", "Associated Tracks")

	// trackLanguage: the scoped predicate for track→language relationships.
	// The inverse trackInLanguage is materialised by the arachne ingestor via
	// owl:inverseOf, enabling "Tracks in this language" sections on Language pages.
	// Range is the eolas language collection URI (individual language URIs are
	// sub-resources, e.g. https://eolas.l42.eu/metadata/language/gd/).
	addProperty("trackLanguage", "Track Language", owlObjectProperty,
		rdf2go.NewResource("https://eolas.l42.eu/metadata/language/"),
		"The language a track is performed in.",
		"trackInLanguage", "Tracks in this language")

	// singalong and dance properties (newly promoted from Omit to URIObject).
	addProperty("singalong", "Singalong", owlObjectProperty,
		rdf2go.NewResource(fmt.Sprintf("%s#singalongScheme", ontologyURI)),
		"How well Luke can sing along to this track — an ordinal scale from 0 (no chance) to 5 (can do it a cappella without a lyric sheet).", "", "")

	addProperty("dance", "Dance", owlObjectProperty,
		rdf2go.NewResource(fmt.Sprintf("%s#danceScheme", ontologyURI)),
		"The style of dance which goes with this track.", "", "")

	// Ordinal level properties for availability and singalong.
	// Each skos:Concept in these schemes carries an integer level via these properties,
	// enabling consumers to derive the ordinal ordering without SKOS traversal.
	availabilityLevelProp := rdf2go.NewResource(fmt.Sprintf("%s#availabilityLevel", ontologyURI))
	g.AddTriple(availabilityLevelProp, rdf2go.NewResource(rdfType), owlDatatypeProperty)
	g.AddTriple(availabilityLevelProp,
		rdf2go.NewResource(skosPrefLabel),
		rdf2go.NewLiteralWithLanguage("Availability Level", "en"))
	g.AddTriple(availabilityLevelProp,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#range"),
		rdf2go.NewResource(xsdInteger))
	g.AddTriple(availabilityLevelProp,
		rdf2go.NewResource(rdfsComment),
		rdf2go.NewLiteral("Ordinal level for availability concepts. 0 = I have the canonical copy (hardest to replace); 4 = Ubiquitous (easiest to replace). Lower level = more unique."))

	singalongLevelProp := rdf2go.NewResource(fmt.Sprintf("%s#singalongLevel", ontologyURI))
	g.AddTriple(singalongLevelProp, rdf2go.NewResource(rdfType), owlDatatypeProperty)
	g.AddTriple(singalongLevelProp,
		rdf2go.NewResource(skosPrefLabel),
		rdf2go.NewLiteralWithLanguage("Singalong Level", "en"))
	g.AddTriple(singalongLevelProp,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#range"),
		rdf2go.NewResource(xsdInteger))
	g.AddTriple(singalongLevelProp,
		rdf2go.NewResource(rdfsComment),
		rdf2go.NewLiteral("Ordinal level for singalong concepts. 0 = No chance; 5 = Can do it a cappella without a lyric sheet."))

	// Helper for adding a SKOS concept scheme with its concepts.
	// schemeName is the fragment identifier (e.g. "provenanceScheme").
	// schemeLabel is the human-readable English label.
	// levelPropURI is the URI of the ordinal level property, or "" if not ordinal.
	addSKOSScheme := func(predicate, schemeName, schemeLabel, schemeComment, levelPropURI string) {
		schemeURI := rdf2go.NewResource(fmt.Sprintf("%s#%s", ontologyURI, schemeName))
		g.AddTriple(schemeURI, rdf2go.NewResource(rdfType), rdf2go.NewResource(skosConceptScheme))
		g.AddTriple(schemeURI, rdf2go.NewResource(skosPrefLabel), rdf2go.NewLiteralWithLanguage(schemeLabel, "en"))
		if schemeComment != "" {
			g.AddTriple(schemeURI, rdf2go.NewResource(rdfsComment), rdf2go.NewLiteral(schemeComment))
		}

		for _, c := range predicateconfig.GetSKOSConcepts(predicate) {
			conceptURI := rdf2go.NewResource(predicateconfig.ConceptURI(appOrigin, predicate, c.Slug))
			g.AddTriple(conceptURI, rdf2go.NewResource(rdfType), rdf2go.NewResource(skosConcept))
			g.AddTriple(conceptURI, rdf2go.NewResource(skosPrefLabel), rdf2go.NewLiteralWithLanguage(c.PrefLabel, "en"))
			g.AddTriple(conceptURI, rdf2go.NewResource(skosNotation), rdf2go.NewLiteral(c.Slug))
			g.AddTriple(conceptURI, rdf2go.NewResource(skosInScheme), schemeURI)
			if levelPropURI != "" {
				g.AddTriple(conceptURI,
					rdf2go.NewResource(levelPropURI),
					rdf2go.NewLiteralWithDatatype(strconv.Itoa(c.Level), rdf2go.NewResource(xsdInteger)))
			}
		}
	}

	addSKOSScheme("provenance", "provenanceScheme", "Provenance Scheme", "", "")
	addSKOSScheme("availability", "availabilityScheme", "Availability Scheme",
		"Ordinal scheme for track availability. Use the ontology#availabilityLevel property on each concept to retrieve the ordinal integer.",
		fmt.Sprintf("%s#availabilityLevel", ontologyURI))
	addSKOSScheme("singalong", "singalongScheme", "Singalong Scheme",
		"Ordinal scheme for how well Luke can sing along to a track. Use the ontology#singalongLevel property on each concept to retrieve the ordinal integer.",
		fmt.Sprintf("%s#singalongLevel", ontologyURI))
	addSKOSScheme("dance", "danceScheme", "Dance Scheme", "", "")

	g.AddTriple(
		rdf2go.NewResource(appOrigin + "/ontology#about"),
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#subPropertyOf"),
		rdf2go.NewResource(appOrigin + "/ontology#mentions"),
	)

	// mo:Record class metadata — albums use this type
	moRecord := rdf2go.NewResource("http://purl.org/ontology/mo/Record")
	g.AddTriple(moRecord,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class"))
	g.AddTriple(moRecord,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Album", "en"))
	g.AddTriple(moRecord,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/hasCategory"),
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"))

	// mo:MusicArtist class metadata — artists use this type.
	// foaf:Agent prefLabel is also emitted so arachne's ingestor (ADR-0004) can
	// label the parent class when walking the mo:MusicArtist rdfs:subClassOf chain.
	moMusicArtist := rdf2go.NewResource("http://purl.org/ontology/mo/MusicArtist")
	foafAgent := rdf2go.NewResource("http://xmlns.com/foaf/0.1/Agent")
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class"))
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Artist", "en"))
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#subClassOf"),
		foafAgent)
	g.AddTriple(moMusicArtist,
		rdf2go.NewResource("https://eolas.l42.eu/ontology/hasCategory"),
		rdf2go.NewResource("https://eolas.l42.eu/ontology/Musical"))
	g.AddTriple(foafAgent,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#Class"))
	g.AddTriple(foafAgent,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Agent", "en"))

	// foaf:maker property — track→artist, pointing at mo:MusicArtist resources.
	// Declared here so arachne can label the predicate on Track and Artist pages.
	// Note: foaf:maker is an external URI so it cannot be handled by the addProperty
	// helper above (which creates properties in our own ontology namespace). We
	// emit a prefLabel manually, matching the pattern used for mo:track below.
	foafMaker := rdf2go.NewResource("http://xmlns.com/foaf/0.1/maker")
	g.AddTriple(foafMaker,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		owlObjectProperty)
	g.AddTriple(foafMaker,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Artist", "en"))
	g.AddTriple(foafMaker,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#domain"),
		moTrack)
	g.AddTriple(foafMaker,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#range"),
		moMusicArtist)

	// onAlbum property: track→album, declared as owl:inverseOf mo:track.
	// Note: mo:track is an external URI (not in our custom ontology namespace) so it
	// cannot be handled by the addProperty helper above. Any owl:inverseOf declaration
	// for an external property MUST also emit a skos:prefLabel for that inverse predicate,
	// as the addProperty helper does automatically for inverses in our own namespace.
	onAlbum := rdf2go.NewResource(ontologyURI + "#onAlbum")
	g.AddTriple(onAlbum,
		rdf2go.NewResource("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"),
		owlObjectProperty)
	g.AddTriple(onAlbum,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("On Album", "en"))
	g.AddTriple(onAlbum,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#domain"),
		moTrack)
	g.AddTriple(onAlbum,
		rdf2go.NewResource("http://www.w3.org/2000/01/rdf-schema#range"),
		moRecord)
	moTrackProperty := rdf2go.NewResource("http://purl.org/ontology/mo/track")
	g.AddTriple(onAlbum,
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#inverseOf"),
		moTrackProperty)
	g.AddTriple(moTrackProperty,
		rdf2go.NewResource("http://www.w3.org/2004/02/skos/core#prefLabel"),
		rdf2go.NewLiteralWithLanguage("Track", "en"))

	// composed property: person→track, declared as owl:inverseOf mo:composer, so that
	// arachne can list a composer's tracks on their page.
	composed := rdf2go.NewResource(ontologyURI + "#composed")
	g.AddTriple(composed,
		rdf2go.NewResource(rdfType),
		owlObjectProperty)
	g.AddTriple(composed,
		rdf2go.NewResource(skosPrefLabel),
		rdf2go.NewLiteralWithLanguage("Composed", "en"))
	g.AddTriple(composed,
		rdf2go.NewResource("http://www.w3.org/2002/07/owl#inverseOf"),
		rdf2go.NewResource("http://purl.org/ontology/mo/composer"))

	return g, nil
}
