package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	cover = "https://images.l42.eu/images/cover"
	other = "https://images.l42.eu/images/other"
)

// setTrackImage sets the img tag on the tracks numbered as setupAlbums numbers them.
func setTrackImage(test *testing.T, image string, tracks ...int) {
	test.Helper()
	for _, track := range tracks {
		apiCall(test, "PATCH", fmt.Sprintf("/v3/tracks?fingerprint=f%d", track), fmt.Sprintf(`{"tags":{"img":[{"name":"%s"}]}}`, image), 200)
	}
}

func fillImages(test *testing.T, expected int) {
	test.Helper()
	store := DBInit("testrouting.sqlite", MockLoganne{})
	defer store.DB.Close()
	loganneEvents = nil
	updated, err := store.setAlbumImagesFromTracks()
	assertNoError(test, "setAlbumImagesFromTracks", err)
	assertEqual(test, "albums updated", expected, updated)
	assertEqual(test, "events sent", expected, len(loganneEvents))
}

func TestFillAlbumImagesShareOfTracks(test *testing.T) {
	cases := []struct {
		name     string
		size     int
		images   map[int]string // track number to image
		expected string
	}{
		{"all tracks share an image", 3, map[int]string{1: cover, 2: cover, 3: cover}, cover},
		{"album with one track", 1, map[int]string{1: cover}, cover},
		{"just over half, the rest different", 3, map[int]string{1: cover, 2: cover, 3: other}, cover},
		{"just over half, the rest with none", 3, map[int]string{1: cover, 2: cover}, cover},
		{"exactly half", 2, map[int]string{1: cover}, ""},
		{"no tracks", 0, nil, ""},
		{"tracks without images", 2, nil, ""},
	}
	for _, tc := range cases {
		test.Run(tc.name, func(test *testing.T) {
			setupAlbums(test, 0, tc.size)
			for track, image := range tc.images {
				setTrackImage(test, image, track)
			}
			expected := 0
			if tc.expected != "" {
				expected = 1
			}
			fillImages(test, expected)
			assertAlbumImage(test, 1, tc.expected)
			// Running it again changes nothing
			fillImages(test, 0)
			assertAlbumImage(test, 1, tc.expected)
		})
	}
}

func TestFillAlbumImagesEvent(test *testing.T) {
	setupAlbums(test, 0, 1, 1)
	setTrackImage(test, cover, 1)
	setTrackImage(test, other, 2)
	fillImages(test, 2)
	assertEqual(test, "first event", `albumUpdated|Album "Album 1" image changed|detail`, loganneEvents[0])
	assertEqual(test, "second event", `albumUpdated|Album "Album 2" image changed|detail`, loganneEvents[1])
}

func TestFillAlbumImagesUsesEachImageOnce(test *testing.T) {
	setupAlbums(test, 0, 1, 2)
	setTrackImage(test, cover, 1, 2, 3)
	fillImages(test, 1)
	assertAlbumImage(test, 1, "")
	assertAlbumImage(test, 2, cover)
	fillImages(test, 0)
	assertAlbumImage(test, 1, "")
}

func TestFillAlbumImagesTie(test *testing.T) {
	setupAlbums(test, 0, 2, 2, 1)
	setTrackImage(test, cover, 1, 2, 3, 4, 5)
	fillImages(test, 0)
	for id := 1; id <= 3; id++ {
		assertAlbumImage(test, id, "")
	}
}

func TestFillAlbumImagesKeepsExistingImages(test *testing.T) {
	setupAlbums(test, 0, 1, 1)
	apiCall(test, "PUT", "/v3/albums/1", `{"name":"Album 1","image":"`+cover+`"}`, 200)
	// Album 1 keeps its image, and album 2 can't have the same one
	setTrackImage(test, other, 1)
	setTrackImage(test, cover, 2)
	fillImages(test, 0)
	assertAlbumImage(test, 1, cover)
	assertAlbumImage(test, 2, "")
}

func TestSetAlbumImageConditions(test *testing.T) {
	setupAlbums(test, 0, 1, 1)
	apiCall(test, "PUT", "/v3/albums/1", `{"name":"Album 1","image":"`+cover+`"}`, 200)
	store := DBInit("testrouting.sqlite", MockLoganne{})
	defer store.DB.Close()
	loganneEvents = nil

	// As though album 1 got an image, and another album got album 2's, after they were found
	for id, image := range map[int]string{1: other, 2: cover} {
		changed, err := store.setAlbumImage(id, image, true, true)
		assertNoError(test, "setAlbumImage", err)
		assertEqual(test, "changed", false, changed)
	}

	assertEqual(test, "events sent", 0, len(loganneEvents))
	assertAlbumImage(test, 1, cover)
	assertAlbumImage(test, 2, "")
}

func TestFillAlbumImagesReportsDatabaseError(test *testing.T) {
	clearData()
	var report string
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, 1000)
		n, _ := r.Body.Read(body)
		report = string(body[:n])
	}))
	defer tracker.Close()
	store := DBInit("testrouting.sqlite", MockLoganne{})
	store.DB.Close()

	store.fillAlbumImages(ScheduleTracker{endpoint: tracker.URL})

	assertEqual(test, "report", true, strings.Contains(report, `"job_name":"fill_album_images"`) && strings.Contains(report, `"status":"error"`))
}
