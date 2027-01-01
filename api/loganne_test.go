package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	loganneclient "github.com/lucas42/lucos_loganne_goclient"
)

type loganneCapture struct {
	mu  sync.Mutex
	req *http.Request
	body string
	err  error
}

func (c *loganneCapture) get() (*http.Request, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.req, c.body, c.err
}

func newMockLoganneServer() (*httptest.Server, *loganneCapture) {
	cap := &loganneCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.req = r
		cap.body = string(body)
		cap.err = err
		cap.mu.Unlock()
		fmt.Fprint(w, "Received")
	}))
	return server, cap
}

func newTestLoganne(test *testing.T, endpoint string) Loganne {
	test.Setenv("SYSTEM", "metadata_api_test")
	test.Setenv("LOGANNE_ENDPOINT", endpoint)
	test.Setenv("KEY_LUCOS_LOGANNE", "test-key")
	client, err := loganneclient.NewFromEnv()
	if err != nil {
		test.Fatal(err)
	}
	return Loganne{client: client, mediaMetadataManagerOrigin: "http://localhost:8020"}
}

func TestLoganneEvent(test *testing.T) {
	server, cap := newMockLoganneServer()
	defer server.Close()

	loganne := newTestLoganne(test, server.URL+"/events")
	track := Track{
		ID:          17,
		URL:         "http://example.com/track-1.mp3",
		Fingerprint: "abc",
		Duration:    137,
		Weighting:   9,
		Tags: TagList{
			Tag{PredicateID: "artist", Value: "Altan"},
			Tag{PredicateID: "album", Value: "Harvest Storm"},
		},
	}
	loganne.post("testEvent", "This event is from the test", track, Track{}, "routine")

	latestRequest, latestRequestBody, latestRequestError := cap.get()
	assertEqual(test, "Loganne request made to wrong path", "/events", latestRequest.URL.Path)
	assertEqual(test, "Loganne request wasn't POST request", "POST", latestRequest.Method)
	assertEqual(test, "Loganne key not sent", "Bearer test-key", latestRequest.Header.Get("Authorization"))
	assertNoError(test, "Failed to get request body", latestRequestError)
	assertEqual(test, "Unexpected request body", `{"humanReadable":"This event is from the test","level":"routine","source":"metadata_api_test","track":{"fingerprint":"abc","duration":137,"url":"http://example.com/track-1.mp3","id":17,"tags":{"album":[{"name":"Harvest Storm"}],"artist":[{"name":"Altan"}]},"weighting":9},"type":"testEvent","url":"http://localhost:8020/tracks/17"}`, latestRequestBody)
}

func TestLoganneDeleteEvent(test *testing.T) {
	server, cap := newMockLoganneServer()
	defer server.Close()

	loganne := newTestLoganne(test, server.URL+"/events")
	track := Track{
		ID:          18,
		URL:         "http://example.com/track-1.mp3",
		Fingerprint: "abc",
		Duration:    137,
		Weighting:   9,
		Tags: TagList{
			Tag{PredicateID: "artist", Value: "Altan"},
			Tag{PredicateID: "album", Value: "Harvest Storm"},
		},
	}

	// Delete event passes empty track for the updated track, then existing track
	loganne.post("deleteEvent", "This event is from the delete test", Track{}, track, "routine")

	latestRequest, latestRequestBody, latestRequestError := cap.get()
	assertEqual(test, "Loganne request made to wrong path", "/events", latestRequest.URL.Path)
	assertEqual(test, "Loganne request wasn't POST request", "POST", latestRequest.Method)
	assertNoError(test, "Failed to get request body", latestRequestError)
	assertEqual(test, "Unexpected request body", `{"humanReadable":"This event is from the delete test","level":"routine","source":"metadata_api_test","track":{"fingerprint":"abc","duration":137,"url":"http://example.com/track-1.mp3","id":18,"tags":{"album":[{"name":"Harvest Storm"}],"artist":[{"name":"Altan"}]},"weighting":9},"type":"deleteEvent","url":"http://localhost:8020/tracks/18"}`, latestRequestBody)
}

/**
 * Test loganne for an event which modifies multiple tracks
 **/
func TestBulkEvent(test *testing.T) {
	server, cap := newMockLoganneServer()
	defer server.Close()

	loganne := newTestLoganne(test, server.URL+"/events")
	loganne.post("bulkTestEvent", "This event is from the bulk test", Track{}, Track{}, "routine")

	latestRequest, latestRequestBody, latestRequestError := cap.get()
	assertEqual(test, "Loganne request made to wrong path", "/events", latestRequest.URL.Path)
	assertEqual(test, "Loganne request wasn't POST request", "POST", latestRequest.Method)
	assertNoError(test, "Failed to get request body", latestRequestError)
	assertEqual(test, "Unexpected request body", `{"humanReadable":"This event is from the bulk test","level":"routine","source":"metadata_api_test","type":"bulkTestEvent"}`, latestRequestBody)
}

/**
 * Test that a non-empty level is included in the loganne payload.
 **/
func TestLoganneEventWithLevel(test *testing.T) {
	server, cap := newMockLoganneServer()
	defer server.Close()

	loganne := newTestLoganne(test, server.URL+"/events")
	loganne.post("detailTestEvent", "This event is detail level", Track{}, Track{}, "detail")

	latestRequest, latestRequestBody, latestRequestError := cap.get()
	assertEqual(test, "Loganne request made to wrong path", "/events", latestRequest.URL.Path)
	assertEqual(test, "Loganne request wasn't POST request", "POST", latestRequest.Method)
	assertNoError(test, "Failed to get request body", latestRequestError)
	assertEqual(test, "Unexpected request body", `{"humanReadable":"This event is detail level","level":"detail","source":"metadata_api_test","type":"detailTestEvent"}`, latestRequestBody)
}
