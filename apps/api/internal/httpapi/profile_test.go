package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestUpdateMeAndActivity(t *testing.T) {
	_, _, h := phase4Server(t)
	token, _ := registerUser(t, h, "profile@example.com")
	otherToken, _ := registerUser(t, h, "other@example.com")

	code, body := doJSON(t, h, "PUT", "/api/v1/me", token, map[string]any{"name": "  Shuvo H.  "})
	if code != http.StatusOK {
		t.Fatalf("update me: %d %v", code, body)
	}
	user, _ := body["user"].(map[string]any)
	if user["name"] != "Shuvo H." {
		t.Fatalf("name not trimmed/saved: %v", user)
	}

	code, _ = doJSON(t, h, "PUT", "/api/v1/me", token, map[string]any{"name": "   "})
	if code != http.StatusBadRequest {
		t.Fatalf("empty name: want 400 got %d", code)
	}
	code, _ = doJSON(t, h, "PUT", "/api/v1/me", token, map[string]any{"name": strings.Repeat("x", 81)})
	if code != http.StatusBadRequest {
		t.Fatalf("long name: want 400 got %d", code)
	}
	code, _ = doJSON(t, h, "PUT", "/api/v1/me", "", map[string]any{"name": "Nope"})
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: want 401 got %d", code)
	}

	// Activity: own entries only (register + profile.update), newest first.
	code, body = doJSON(t, h, "GET", "/api/v1/activity", token, nil)
	if code != http.StatusOK {
		t.Fatalf("activity: %d %v", code, body)
	}
	activity, _ := body["activity"].([]any)
	if len(activity) == 0 {
		t.Fatal("expected activity entries")
	}
	first, _ := activity[0].(map[string]any)
	if first["action"] != "profile.update" {
		t.Fatalf("newest first: got %v", first)
	}
	for _, raw := range activity {
		entry, _ := raw.(map[string]any)
		if strings.Contains(entry["detail"].(string), "other@example.com") {
			t.Fatalf("leaked other user activity: %v", entry)
		}
	}
	code, body = doJSON(t, h, "GET", "/api/v1/activity", otherToken, nil)
	if code != http.StatusOK {
		t.Fatalf("other activity: %d", code)
	}
	for _, raw := range body["activity"].([]any) {
		entry, _ := raw.(map[string]any)
		if entry["action"] == "profile.update" {
			t.Fatalf("other user sees profile.update: %v", entry)
		}
	}
}
