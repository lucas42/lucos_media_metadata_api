package main

import (
	"sort"
	"strings"
	"testing"
)

func postImageDeleted(test *testing.T, body string, status int) {
	test.Helper()
	apiCall(test, "POST", "/webhooks", body, status)
	backgroundEvents.Wait()
}

// setupImageLinks creates two tracks, an album and an artist linked to testImage,
// plus one of each linked to otherTestImage.
func setupImageLinks(test *testing.T) {
	test.Helper()
	clearData()
	for _, track := range []struct{ fingerprint, title, image string }{
		{"a", "First", testImage},
		{"b", "Second", testImage},
		{"c", "Other", otherTestImage},
	} {
		apiCall(test, "PUT", "/v3/tracks?fingerprint="+track.fingerprint, `{"fingerprint":"`+track.fingerprint+`","duration":1,"url":"http://example.org/`+track.fingerprint+`","tags":{"title":[{"name":"`+track.title+`"}],"img":[{"name":"`+track.image+`"}]}}`, 200)
	}
	apiCall(test, "POST", "/v3/albums", `{"name":"An Album","image":"`+testImage+`"}`, 201)
	apiCall(test, "POST", "/v3/albums", `{"name":"Other Album","image":"`+otherTestImage+`"}`, 201)
	apiCall(test, "POST", "/v3/artists", `{"name":"An Artist","image":"`+testImage+`"}`, 201)
	apiCall(test, "POST", "/v3/artists", `{"name":"Other Artist","image":"`+otherTestImage+`"}`, 201)
	loganneEvents = nil
}

func TestImageDeletedClearsEveryLink(test *testing.T) {
	setupImageLinks(test)
	event := `{"type":"imageDeleted","source":"lucos_images","imageUrl":"` + testImage + `"}`
	postImageDeleted(test, event, 204)

	for _, path := range []string{"/v3/tracks/1", "/v3/tracks/2", "/v3/albums/1", "/v3/artists/1"} {
		if body := apiCall(test, "GET", path, "", 200); strings.Contains(body, testImage) {
			test.Errorf("%s still links to the deleted image: %s", path, body)
		}
	}
	for _, path := range []string{"/v3/tracks/3", "/v3/albums/2", "/v3/artists/2"} {
		assertContains(test, apiCall(test, "GET", path, "", 200), otherTestImage)
	}

	expected := []string{
		`albumUpdated|Album "An Album" image changed|detail`,
		`artistUpdated|Artist "An Artist" image changed|detail`,
		`trackUpdated|Track "First" image changed|detail`,
		`trackUpdated|Track "Second" image changed|detail`,
	}
	sort.Strings(loganneEvents)
	assertEqual(test, "events", strings.Join(expected, "\n"), strings.Join(loganneEvents, "\n"))

	// A repeat of the same event is harmless.
	postImageDeleted(test, event, 204)
	assertEqual(test, "events after a repeat", len(expected), len(loganneEvents))
}

func TestImageDeletedWithoutLinks(test *testing.T) {
	setupImageLinks(test)
	postImageDeleted(test, `{"type":"imageDeleted","imageUrl":"https://images.l42.eu/unused.jpg"}`, 204)
	assertEqual(test, "events", 0, len(loganneEvents))
}

func TestImageDeletedRequiresImageURL(test *testing.T) {
	setupImageLinks(test)
	postImageDeleted(test, `{"type":"imageDeleted"}`, 400)
	postImageDeleted(test, `{"type":"imageDeleted","imageUrl":""}`, 400)
	assertEqual(test, "events", 0, len(loganneEvents))
	assertContains(test, apiCall(test, "GET", "/v3/albums/1", "", 200), testImage)
}
