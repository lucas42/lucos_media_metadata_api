package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

var loganneFields = []string{"type", "url", "contactUri", "eolasUri", "previousEolasUri", "sourceUri", "targetUri", "imageUrl"}

func loganneFieldValue(event LoganneEvent, name string) string {
	previous := ""
	if event.PreviousEolasUri != nil {
		previous = *event.PreviousEolasUri
	}
	return map[string]string{
		"type": event.Type, "url": event.URL, "contactUri": event.ContactUri, "eolasUri": event.EolasUri,
		"previousEolasUri": previous, "sourceUri": event.SourceUri, "targetUri": event.TargetUri, "imageUrl": event.ImageURL,
	}[name]
}

func TestLoganneEventFieldNamesAreExact(t *testing.T) {
	for _, name := range loganneFields {
		for _, variant := range []string{strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:]} {
			for body, expected := range map[string]string{
				fmt.Sprintf(`{%q:"exact"}`, name):                     "exact",
				fmt.Sprintf(`{%q:"other"}`, variant):                  "",
				fmt.Sprintf(`{%q:"exact",%q:"other"}`, name, variant): "exact",
				fmt.Sprintf(`{%q:"other",%q:"exact"}`, variant, name): "exact",
				fmt.Sprintf(`{%q:"exact",%q:123}`, name, variant):     "exact",
				fmt.Sprintf(`{%q:null}`, name):                        "",
			} {
				var event LoganneEvent
				if err := json.Unmarshal([]byte(body), &event); err != nil {
					t.Errorf("%s: %v", body, err)
				} else if actual := loganneFieldValue(event, name); actual != expected {
					t.Errorf("%s: expected %q, got %q", body, expected, actual)
				}
			}
		}
	}
}

func TestLoganneEventWrongTypeIsBadRequest(t *testing.T) {
	clearData()
	bodies := []string{`["type"]`}
	for _, name := range loganneFields {
		bodies = append(bodies, fmt.Sprintf(`{%q:123}`, name))
	}
	for _, body := range bodies {
		if status := postLoganneEventWithBody(t, body); status != 400 {
			t.Errorf("%s: expected 400, got %d", body, status)
		}
	}
}
