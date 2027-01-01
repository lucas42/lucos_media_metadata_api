package main

import (
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	loganneclient "github.com/lucas42/lucos_loganne_goclient"
)

// mediaMetadataManagerOrigin is the base URL of this service, read from
// MEDIA_METADATA_MANAGER_ORIGIN at startup. Used by the album predicate's
// AllowedURIHosts config to validate incoming URI values at tag-write time.
var mediaMetadataManagerOrigin string

/**
 * Listens for incoming http requests
 * and serve the appropriate response based on the front controller
 *
 * Uses the PORT environment variable to specify which tcp port to listen on (defaults to 8080)
 */
func main() {

	// Check for DEBUG environment variable to drop the log level to Debug
	if os.Getenv("DEBUG") != "" {
		// Can be replaced with `slog.SetLogLoggerLevel(slog.LevelDebug)` in golang 1.22
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}

	// EOLAS_ORIGIN is required; the service cannot function correctly without it.
	if eolasOrigin == "" {
		slog.Error("EOLAS_ORIGIN environment variable is required but not set")
		os.Exit(1)
	}
	mediaMetadataManagerOrigin = os.Getenv("MEDIA_METADATA_MANAGER_ORIGIN")

	// Fails if SYSTEM, LOGANNE_ENDPOINT or KEY_LUCOS_LOGANNE is missing
	loganneClient, err := loganneclient.NewFromEnv()
	if err != nil {
		slog.Error("Can't send events to Loganne", slog.Any("error", err))
		os.Exit(1)
	}

	// Expose pprof on a localhost-only listener so it's reachable via docker exec
	// but never from the public internet.
	go func() {
		if err := http.ListenAndServe("127.0.0.1:6060", nil); err != nil {
			slog.Warn("pprof listener failed", slog.Any("error", err))
		}
	}()

	// Dump all goroutine stacks to the log on SIGUSR1 for live deadlock diagnosis.
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGUSR1)
		for range ch {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			slog.Warn("SIGUSR1 received — goroutine dump", "stacks", string(buf[:n]))
		}
	}()

	loganne := Loganne{
		client:                     loganneClient,
		mediaMetadataManagerOrigin: mediaMetadataManagerOrigin,
	}
	store := DBInit("/var/lib/media-metadata/media.sqlite", loganne)
	store.ManagerOrigin = mediaMetadataManagerOrigin

	// Populate the /_info metrics cache once synchronously so the endpoint is
	// ready before the HTTP listener opens. Then refresh every 60 seconds in
	// the background so request-path queries are eliminated.
	store.refreshInfoMetrics()
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			store.refreshInfoMetrics()
		}
	}()

	scheduleTracker := ScheduleTracker{endpoint: os.Getenv("SCHEDULE_TRACKER_ENDPOINT")}

	// Daily jobs.  Reconciling denormalised tag names catches any drift the webhooks
	// missed (transient failures, lost deliveries, ordering issues).
	go func() {
		dailyJobs := func() {
			store.reconcileTagNames(scheduleTracker)
			store.fillAlbumImages(scheduleTracker)
		}
		dailyJobs() // run once on startup so frequent deploys can't starve the daily cadence
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			dailyJobs()
		}
	}()

	var port string
	if len(os.Getenv("PORT")) > 0 {
		port = os.Getenv("PORT")
	} else {
		port = "8080"
	}
	slog.Info("Listening for incoming connections", "port", port)
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           FrontController(store, os.Getenv("CLIENT_KEYS")),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	err = server.ListenAndServe()
	slog.Error("HTTP server errored", slog.Any("error", err))
	os.Exit(1)
}
