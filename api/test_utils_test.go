package main

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var server *httptest.Server
var lastLoganneType string
var lastLoganneMessage string
var lastLoganneLevel string
var lastLoganneTrack Track
var lastLoganneExistingTrack Track
var lastLoganneUpdatedCollection Collection
var lastLoganneExistingCollection Collection
var lastLoganneAlbum AlbumV3
var lastLoganneAlbumWithURL bool
var lastLoganneTargetAlbum AlbumV3
var lastLoganneArtist ArtistV3
var lastLoganneArtistWithURL bool
var lastLoganneTargetArtist ArtistV3
var loganneRequestCount int
var loganneEvents []string // type, message and level of each track, album and artist event

type MockLoganne struct {}
func (mock MockLoganne) post(eventType string, humanReadable string, track Track, existingTrack Track, level string) {
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneLevel = level
	loganneEvents = append(loganneEvents, eventType+"|"+humanReadable+"|"+level)
	lastLoganneTrack = track
	lastLoganneExistingTrack = existingTrack
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = AlbumV3{}
	loganneRequestCount++
}
func (mock MockLoganne) collectionPost(eventType string, humanReadable string, updatedCollection Collection, existingCollection Collection) {
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = updatedCollection
	lastLoganneExistingCollection = existingCollection
	lastLoganneAlbum = AlbumV3{}
	loganneRequestCount++
}
func (mock MockLoganne) albumPost(eventType string, humanReadable string, album AlbumV3, withURL bool, level string) {
	loganneEvents = append(loganneEvents, eventType+"|"+humanReadable+"|"+level)
	lastLoganneLevel = level
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = album
	lastLoganneAlbumWithURL = withURL
	lastLoganneTargetAlbum = AlbumV3{}
	loganneRequestCount++
}
func (mock MockLoganne) albumMergedPost(eventType string, humanReadable string, sourceAlbum AlbumV3, targetAlbum AlbumV3) {
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = sourceAlbum
	lastLoganneAlbumWithURL = false
	lastLoganneTargetAlbum = targetAlbum
	loganneRequestCount++
}
func (mock MockLoganne) artistPost(eventType string, humanReadable string, artist ArtistV3, withURL bool, level string) {
	loganneEvents = append(loganneEvents, eventType+"|"+humanReadable+"|"+level)
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = AlbumV3{}
	lastLoganneArtist = artist
	lastLoganneArtistWithURL = withURL
	lastLoganneTargetArtist = ArtistV3{}
	loganneRequestCount++
}
func (mock MockLoganne) artistMergedPost(eventType string, humanReadable string, sourceArtist ArtistV3, targetArtist ArtistV3) {
	lastLoganneType = eventType
	lastLoganneMessage = humanReadable
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = AlbumV3{}
	lastLoganneArtist = sourceArtist
	lastLoganneArtistWithURL = false
	lastLoganneTargetArtist = targetArtist
	loganneRequestCount++
}

func clearData() {
	os.Remove("testrouting.sqlite")
	os.Remove("testweighting.sqlite")
	restartServer()
}
func TestMain(m *testing.M) {
	log.SetOutput(ioutil.Discard)
	// Set eolasOrigin (package var) for eolasLanguageURI, fetchEolasNames, etc.
	// Also set EOLAS_ORIGIN (env var) for predicateconfig.ValidateURIOrigin, which
	// reads os.Getenv at call time rather than the package-level var.
	// MEDIA_METADATA_MANAGER_ORIGIN is left unset so album URIs like "/albums/1"
	// pass validation (empty value → origin filtered out → validation skipped).
	eolasOrigin = "https://eolas.l42.eu"
	os.Setenv("EOLAS_ORIGIN", "https://eolas.l42.eu")

	// Provide a test stub for eolas entity creation so tests that write
	// composer/producer name-only tags don't make real HTTP calls to eolas.
	resolveOrCreateEolasEntityFn = func(entityType, name string) (string, error) {
		return "https://eolas.l42.eu/metadata/" + url.PathEscape(entityType) + "/test-" + url.PathEscape(strings.ToLower(name)) + "/", nil
	}

	clearData()
	result := m.Run()
	os.Remove("testrouting.sqlite")
	os.Exit(result)
}

/**
 * Creates a test http server, using the FrontController under test
 * Stores the URL of the server in a global variable
 */
func restartServer() {
	if server != nil {
		server.Close()
	}
	lastLoganneType = ""
	lastLoganneMessage = ""
	lastLoganneLevel = ""
	lastLoganneTrack = Track{}
	lastLoganneExistingTrack = Track{}
	lastLoganneUpdatedCollection = Collection{}
	lastLoganneExistingCollection = Collection{}
	lastLoganneAlbum = AlbumV3{}
	lastLoganneAlbumWithURL = false
	lastLoganneTargetAlbum = AlbumV3{}
	lastLoganneArtist = ArtistV3{}
	lastLoganneArtistWithURL = false
	lastLoganneTargetArtist = ArtistV3{}
	loganneRequestCount = 0
	loganneEvents = nil
	store := DBInit("testrouting.sqlite", MockLoganne{})
	server = httptest.NewServer(FrontController(store, "test_app1:staging=validkey|media-metadata:read,media-metadata:write,webhook;test_app2:staging=2ndvalidkey|media-metadata:read,media-metadata:write,webhook"))
}

/**
 * Checks whether 2 JSON strings are equivalent
 *
 * Source: https://gist.github.com/turtlemonvh/e4f7404e28387fadb8ad275a99596f67
 */
func AreEqualJSON(s1, s2 string) (bool, error) {
	var o1 interface{}
	var o2 interface{}

	// The `added` tag can very based on time of request, so ignore from this check
	re := regexp.MustCompile(`"added": *".*?",?`)
	s1 = re.ReplaceAllString(s1, "")

	var err error
	err = json.Unmarshal([]byte(s1), &o1)
	if err != nil {
		return false, fmt.Errorf("Error mashalling string 1 :: %s", err.Error())
	}
	err = json.Unmarshal([]byte(s2), &o2)
	if err != nil {
		return false, fmt.Errorf("Error mashalling string 2 :: %s", err.Error())
	}

	return reflect.DeepEqual(o1, o2), nil
}

/**
 * Constructs an authenticated http request and compares the response to some expected values
 *
 */
func makeRequest(t *testing.T, method string, path string, requestBody string, expectedResponseCode int, expectedResponseBody string, expectJSON bool) {
	request := basicRequest(t, method, path, requestBody)
	makeRawRequest(t, request, expectedResponseCode, expectedResponseBody, expectJSON)
}

/**
 * Constructs a http request against the test server
 *
 */
func basicRequest(t *testing.T, method string, path string, requestBody string) (request *http.Request) {
	reader := strings.NewReader(requestBody)
	url := server.URL + path
	var err error
	request, err = http.NewRequest(method, url, reader)
	if err != nil {
		t.Error(err)
	}
	request.Header.Add("Authorization", "bearer validkey")
	return
}

/**
 * Makes a http request and compares the response to some expected values
 *
 * (Probably not the most go-eque way to do this, but it works for me)
 */
func makeRawRequest(t *testing.T, request *http.Request, expectedResponseCode int, expectedResponseBody string, expectJSON bool) (response *http.Response) {
	url := request.URL.String()
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
	}
	responseData, err := ioutil.ReadAll(response.Body)
	if err != nil {
		t.Error(err)
	}
	actualResponseBody := string(responseData)

	if response.StatusCode >= 500 {
		t.Errorf("Error code %d returned for %s, message: %s", response.StatusCode, url, actualResponseBody)
		return
	}

	if response.StatusCode != expectedResponseCode {
		t.Errorf("Got response code %d, expected %d for %s", response.StatusCode, expectedResponseCode, url)
	}
	if expectJSON {
		if !strings.HasPrefix(response.Header.Get("content-type"), "application/json;") {
			t.Errorf("Expected JSON Content Type, received: \"%s\"", request.Header.Get("Content-type"))
		}
		isEqual, err := AreEqualJSON(actualResponseBody, expectedResponseBody)
		if err != nil {
			t.Errorf("Invalid JSON body: %s, expected: %s from %s", actualResponseBody, expectedResponseBody, url)
		} else if !isEqual {
			t.Errorf("Unexpected JSON body: %s, expected: %s", actualResponseBody, expectedResponseBody)
		}
	} else {
		if actualResponseBody != expectedResponseBody {
			t.Errorf("Unexpected body for %s: \"%s\", expected: \"%s\"", url, actualResponseBody, expectedResponseBody)
		}
	}
	return
}

/**
 * Constructs a http request with a method which shouldn't be allowed
 *
 */
func makeRequestWithUnallowedMethod(t *testing.T, path string, unallowedMethod string, allowedMethods []string) {
	request := basicRequest(t, unallowedMethod, path, "")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
	}
	responseData, err := ioutil.ReadAll(response.Body)
	if err != nil {
		t.Error(err)
	}
	actualResponseBody := string(responseData)
	if response.StatusCode != 405 {
		t.Errorf("Got response code %d, expected %d for %s", response.StatusCode, 405, path)
	}
	if !strings.HasPrefix(actualResponseBody, "Method Not Allowed") {
		t.Errorf("Repsonse body for %s doesn't begin with \"Method Not Allowed\"", path)
	}
	for _, method := range allowedMethods {
		if !strings.Contains(response.Header.Get("allow"), method) {
			t.Errorf("Allow header doesn't include method %s for %s", method, path)
		}
	}
}

func checkResponseHeader(t *testing.T, response *http.Response, headerName string, expectedValue string) {
	actualValue := response.Header.Get(headerName)
	if actualValue == "" {
		t.Errorf("Response header \"%s\" missing", headerName)
		return
	}
	assertEqual(t, "Incorrect response header for \""+headerName+"\"", expectedValue, actualValue)
}

/**
 * Constructs a http request which should do a redirect
 *
 */
func checkRedirect(t *testing.T, initialPath string, expectedPath string) {
	expectedDestination := server.URL + expectedPath
	request := basicRequest(t, "GET", initialPath, "")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
	}
	actualDestination := response.Request.URL.String()
	if actualDestination != expectedDestination {
		t.Errorf("Unexpected redirect destination: \"%s\", expected: \"%s\", from \"%s\"", actualDestination, expectedPath, initialPath)
	}
}


func assertEqual(test *testing.T, message string, expected interface{}, actual interface{}) {
	if expected != actual {
		test.Errorf("%s. Expected: %s, Actual: %s", message, expected, actual)
	}
}
func assertNoError(test *testing.T, message string, err error) {
	if err != nil {
		test.Errorf("%s Error message: %s", message, err)
	}
}

// TableExists reports whether a table with the given name exists in the database.
// Only used in tests — not part of the production binary.
func (store Datastore) TableExists(tablename string) (found bool) {
	err := store.DB.Get(&found, "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?", tablename)
	if err != nil && err.Error() != "sql: no rows in result set" {
		panic(err)
	}
	return
}

// ColExists reports whether a column with the given name exists in the given table.
// Only used in tests — not part of the production binary.
func (store Datastore) ColExists(tablename string, colname string) (found bool) {
	err := store.DB.Get(&found, "SELECT 1 FROM pragma_table_info(?) WHERE name= ?", tablename, colname)
	if err != nil && err.Error() != "sql: no rows in result set" {
		panic(err)
	}
	return
}