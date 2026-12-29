package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"time"
)

// ScheduleTracker reports the outcome of scheduled jobs to lucos_schedule_tracker.
type ScheduleTracker struct {
	endpoint string
}

// report posts a job's status to the schedule_tracker v2 API.
// If the endpoint is empty the call is skipped.
func (tracker ScheduleTracker) report(jobName, status, message string) {
	if tracker.endpoint == "" {
		slog.Warn("SCHEDULE_TRACKER_ENDPOINT not set, skipping schedule_tracker report")
		return
	}
	payload := map[string]interface{}{
		"system":    "lucos_media_metadata_api",
		"job_name":  jobName,
		"frequency": 24 * 60 * 60, // daily, in seconds
		"status":    status,
	}
	if message != "" {
		payload["message"] = message
	}
	data, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("Failed to marshal schedule_tracker payload", slog.Any("error", err))
		return
	}
	req, err := http.NewRequest("POST", tracker.endpoint, bytes.NewBuffer(data))
	if err != nil {
		slog.Warn("Failed to build schedule_tracker request", slog.Any("error", err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", os.Getenv("SYSTEM"))
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		slog.Warn("Failed to post to schedule_tracker", slog.Any("error", err))
		return
	}
	defer resp.Body.Close()
}
