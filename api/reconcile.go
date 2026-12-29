package main

import (
	"fmt"
	"log/slog"
	"net/url"

	"github.com/jmoiron/sqlx"

	"lucos_media_metadata_api/predicateconfig"
)

// reconcileTagNames walks every distinct non-empty URI stored in tags with
// RequiresURI predicates, fetches the current canonical name from eolas,
// and corrects any rows where the stored name has drifted from the canonical
// name.
//
// Routing is by hostname:
//   - eolas.l42.eu → fetched in one bulk call via fetchEolasNames
//   - other hosts   → skipped (logged at debug level)
//
// Reports success or failure to the schedule_tracker so the daily
// run is monitored.
func (store Datastore) reconcileTagNames(tracker ScheduleTracker) {
	err := store.reconcileTagNamesWithFetchers(fetchEolasNames)
	if err != nil {
		slog.Error("reconcileTagNames: failed", slog.Any("error", err))
		tracker.report("reconcile_tag_names", "error", err.Error())
	} else {
		tracker.report("reconcile_tag_names", "success", "")
	}
}

// reconcileTagNamesWithFetchers is the testable core of reconcileTagNames.
// Production code calls it via reconcileTagNames; tests inject a mock fetcher.
// Returns a non-nil error for structural failures (DB unavailable, query build
// failure) and when the eolas name fetch fails to retrieve names (missing
// credentials, timeout / non-200 / unparseable RDF) — so a failed eolas call
// surfaces as a job failure rather than a silent no-op (see #303). A successful
// fetch resolving zero names is not an error.
func (store Datastore) reconcileTagNamesWithFetchers(
	eolasNamesFetcher func(uris []string) (map[string]string, error),
) error {
	slog.Info("reconcileTagNames: starting")

	// Collect all distinct non-empty URIs that appear in RequiresURI predicate tags.
	predicates := predicateconfig.URIObjectPredicates()
	if len(predicates) == 0 {
		slog.Info("reconcileTagNames: no RequiresURI predicates configured, nothing to do")
		return nil
	}

	// sqlx.In expands the slice into individual placeholders for the IN clause.
	query, args, err := sqlx.In(
		`SELECT DISTINCT uri FROM tag WHERE uri != '' AND predicateid IN (?)`,
		predicates,
	)
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}
	query = store.DB.Rebind(query)

	var uris []string
	if err := store.DB.Select(&uris, query, args...); err != nil {
		return fmt.Errorf("failed to query URIs: %w", err)
	}
	if len(uris) == 0 {
		slog.Info("reconcileTagNames: no tagged URIs to reconcile")
		return nil
	}
	slog.Info("reconcileTagNames: found URIs to check", "count", len(uris))

	// Partition by hostname — only eolas URIs are fetched; others are skipped.
	var eolasURIs []string
	for _, uri := range uris {
		u, err := url.Parse(uri)
		if err != nil {
			slog.Warn("reconcileTagNames: skipping unparseable URI", "uri", uri)
			continue
		}
		switch u.Hostname() {
		case "eolas.l42.eu":
			eolasURIs = append(eolasURIs, uri)
		default:
			slog.Debug("reconcileTagNames: skipping URI with unrecognised host", "uri", uri)
		}
	}

	// Fetch names from eolas.
	allNames := make(map[string]string)
	if len(eolasURIs) > 0 {
		names, err := eolasNamesFetcher(eolasURIs)
		if err != nil {
			// The eolas call itself failed (timeout / non-200 / unparseable RDF).
			// Fail the whole job so it reports failure to schedule_tracker rather
			// than silently no-opping and reporting success (see #303).
			return fmt.Errorf("eolas name fetch failed: %w", err)
		}
		for uri, name := range names {
			allNames[uri] = name
		}
		slog.Info("reconcileTagNames: fetched eolas names", "requested", len(eolasURIs), "resolved", len(names))
	}

	// Update any rows where the name has drifted.
	updatedTotal := int64(0)
	for uri, name := range allNames {
		if name == "" {
			slog.Warn("reconcileTagNames: skipping URI with empty name", "uri", uri)
			continue
		}
		n, err := store.updateTagNamesByUri(uri, name)
		if err != nil {
			slog.Error("reconcileTagNames: failed to update tag name", "uri", uri, slog.Any("error", err))
			continue
		}
		updatedTotal += n
	}

	slog.Info("reconcileTagNames: complete", "total_uri_count", len(uris), "updated_rows", updatedTotal)
	return nil
}
