package main

import (
	"fmt"
	"math"
	"os"
	"sync"
	"testing"
)

// noOpLoganne discards every event so the concurrency test below never touches
// the shared MockLoganne package globals from multiple goroutines.
type noOpLoganne struct{}

func (noOpLoganne) post(string, string, Track, Track, string)             {}
func (noOpLoganne) collectionPost(string, string, Collection, Collection) {}
func (noOpLoganne) albumPost(string, string, AlbumV3, bool)               {}
func (noOpLoganne) albumMergedPost(string, string, AlbumV3, AlbumV3)      {}
func (noOpLoganne) artistPost(string, string, ArtistV3, bool)             {}
func (noOpLoganne) artistMergedPost(string, string, ArtistV3, ArtistV3)   {}

// TestSetTrackWeightingConcurrentSameTracksNoDrift covers
// https://github.com/lucas42/lucos_media_metadata_api/issues/374.
//
// setTrackWeighting used to read the track's old weighting outside its
// transaction, then subtract that value inside it. When two updates to the same
// track overlap, the second one subtracts a stale amount from cum_weighting and
// leaves a permanent gap: MAX(cum_weighting) no longer equals SUM(weighting).
// Driving the same handful of tracks from several goroutines leaves such a gap
// on the buggy code and none once the old value is read under the same write
// lock as the update.
func TestSetTrackWeightingConcurrentSameTracksNoDrift(test *testing.T) {
	dbPath := "test_weighting_race.sqlite"
	remove := func() {
		_ = os.Remove(dbPath)
		_ = os.Remove(dbPath + "-wal")
		_ = os.Remove(dbPath + "-shm")
	}
	remove()
	defer remove()

	store := DBInit(dbPath, noOpLoganne{})

	const trackCount = 5
	for i := 1; i <= trackCount; i++ {
		_, err := store.DB.Exec(
			`INSERT INTO track (id, fingerprint, url, duration, weighting, cum_weighting) VALUES (?, ?, ?, ?, ?, ?)`,
			i, fmt.Sprintf("fp%d", i), fmt.Sprintf("http://example.org/track/%d", i), 350, 5.0, float64(i)*5.0,
		)
		if err != nil {
			test.Fatalf("seed track %d: %v", i, err)
		}
	}

	// Weights deliberately avoid the seed value (5) so the "no change" early
	// return never hides a real update.
	weights := []float64{1, 2, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13}
	const goroutines = 8
	const iterations = 200

	var wg sync.WaitGroup
	errCh := make(chan error, goroutines*iterations)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for n := 0; n < iterations; n++ {
				trackID := (n+g)%trackCount + 1
				w := weights[(n*7+g)%len(weights)]
				if err := store.setTrackWeighting(trackID, w); err != nil {
					errCh <- fmt.Errorf("goroutine %d iteration %d track %d: %w", g, n, trackID, err)
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		test.Errorf("setTrackWeighting failed: %v", err)
	}

	var maxCum, sumWeighting float64
	if err := store.DB.Get(&maxCum, "SELECT IFNULL(MAX(cum_weighting), 0) FROM track"); err != nil {
		test.Fatalf("read MAX(cum_weighting): %v", err)
	}
	if err := store.DB.Get(&sumWeighting, "SELECT IFNULL(SUM(weighting), 0) FROM track"); err != nil {
		test.Fatalf("read SUM(weighting): %v", err)
	}
	if math.Abs(maxCum-sumWeighting) > 1e-6 {
		test.Errorf("cum_weighting drift: MAX(cum_weighting)=%v but SUM(weighting)=%v (gap %v)", maxCum, sumWeighting, maxCum-sumWeighting)
	}
}
