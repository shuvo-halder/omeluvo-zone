package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestAdminOverviewWidgetsAndResetLink(t *testing.T) {
	_, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "cust2@example.com")
	makeAdmin(t, st, "admin2@example.com")
	adminToken := login(t, h, "admin2@example.com")
	custToken := login(t, h, "cust2@example.com")

	code, body := doJSON(t, h, "GET", "/api/v1/admin/overview", adminToken, nil)
	if code != http.StatusOK {
		t.Fatalf("overview = %d", code)
	}
	for _, key := range []string{"revenue_30d_minor", "revenue_daily_30d", "plan_distribution", "failed_payments_30d", "nodes_offline", "agents_outdated"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("overview missing %s: %v", key, body)
		}
	}
	if series, ok := body["revenue_daily_30d"].([]any); !ok || len(series) != 30 {
		t.Fatalf("revenue_daily_30d len = %v", body["revenue_daily_30d"])
	}

	// Customer cannot mint reset links; admin can, and it is single-use
	// shaped like the email link.
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/reset-link", custToken, nil); code != http.StatusForbidden {
		t.Fatalf("customer reset-link = %d want 403", code)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/reset-link", adminToken, nil)
	if code != http.StatusOK {
		t.Fatalf("admin reset-link = %d %v", code, body)
	}
	link, _ := body["reset_link"].(string)
	if !strings.Contains(link, "/reset-password?token=") {
		t.Fatalf("reset_link shape: %q", link)
	}
	// The minted token actually resets the password.
	token := link[strings.Index(link, "token=")+len("token="):]
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/reset-password", "", map[string]any{
		"token": token, "password": "NewPassword123!",
	})
	if code != http.StatusOK {
		t.Fatalf("reset with admin link = %d", code)
	}
	// User detail carries tickets + activity arrays.
	code, body = doJSON(t, h, "GET", "/api/v1/admin/users/"+userID, adminToken, nil)
	if code != http.StatusOK {
		t.Fatalf("user detail = %d", code)
	}
	if _, ok := body["tickets"]; !ok {
		t.Fatal("user detail missing tickets")
	}
	if _, ok := body["activity"]; !ok {
		t.Fatal("user detail missing activity")
	}
	// Settings carries system info.
	code, body = doJSON(t, h, "GET", "/api/v1/admin/settings", adminToken, nil)
	if code != http.StatusOK {
		t.Fatalf("settings = %d", code)
	}
	sys, ok := body["system"].(map[string]any)
	if !ok || sys["version"] == nil || sys["database"] == nil {
		t.Fatalf("settings system missing: %v", body["system"])
	}
}
