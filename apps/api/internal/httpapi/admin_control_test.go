package httpapi

import (
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestAdminUserControls(t *testing.T) {
	_, st, h := phase4Server(t)
	adminID := makeAdmin(t, st, "root@example.com")
	adminTok := login(t, h, "root@example.com")
	userTok, userID := registerUser(t, h, "victim@example.com")

	// Non-admin cannot use controls.
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/verify-email", userTok, nil); code != 403 {
		t.Fatalf("non-admin verify: %d, want 403", code)
	}
	// Verify email.
	code, body := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/verify-email", adminTok, nil)
	if code != 200 {
		t.Fatalf("verify: %d %v", code, body)
	}
	if u, _ := st.UserByID(userID); u.EmailVerifiedAt == nil {
		t.Fatal("email not marked verified")
	}
	// Promote then demote.
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/role", adminTok,
		map[string]any{"role": "admin"}); code != 200 {
		t.Fatalf("promote: %d", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/role", adminTok,
		map[string]any{"role": "customer"}); code != 200 {
		t.Fatalf("demote: %d", code)
	}
	// Cannot demote self / delete self.
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+adminID+"/role", adminTok,
		map[string]any{"role": "customer"}); code != 400 {
		t.Fatalf("demote self: %d, want 400", code)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/users/"+adminID, adminTok, nil); code != 400 {
		t.Fatalf("delete self: %d, want 400", code)
	}
	// Revoke sessions kills the user token.
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/revoke-sessions", adminTok, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", userTok, nil); code != 401 {
		t.Fatalf("revoked token /me: %d, want 401", code)
	}
	// Delete refused while user owns a node; allowed after node delete.
	nodeID := auth.NewID()
	if err := st.CreateNode(store.Node{ID: nodeID, OwnerID: userID, Name: "vps1",
		Status: store.NodeStatusOffline, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/users/"+userID, adminTok, nil); code != 409 {
		t.Fatalf("delete user with node: %d, want 409", code)
	}
	// Admin terminal ticket works for any node (no host-tools opt-in).
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/nodes/"+nodeID+"/terminal-ticket", adminTok, nil); code != 201 {
		t.Fatalf("admin terminal ticket: %d, want 201", code)
	}
	// Node delete refused with apps, app power/delete, then node delete.
	appID := auth.NewID()
	if err := st.CreateServer(store.Server{ID: appID, OwnerID: userID, NodeID: nodeID,
		Name: "app1", Status: store.ServerStatusOnline, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/nodes/"+nodeID, adminTok, nil); code != 409 {
		t.Fatalf("delete node with app: %d, want 409", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/admin/apps/"+appID+"/power", adminTok,
		map[string]any{"action": "bogus"}); code != 400 {
		t.Fatalf("admin power bogus: %d, want 400", code)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/apps/"+appID, adminTok, nil); code != 200 {
		t.Fatalf("admin delete app: %d", code)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/nodes/"+nodeID, adminTok, nil); code != 200 {
		t.Fatalf("admin delete node: %d", code)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/admin/users/"+userID, adminTok, nil); code != 200 {
		t.Fatalf("delete user: %d", code)
	}
	if _, ok := st.UserByID(userID); ok {
		t.Fatal("user still exists after delete")
	}
}
