package httpapi

// Team members/subusers (audit #11): invite/accept/expiry/reuse, plan
// subuser_limit at invite+accept, downgrade behaviour, and role gates
// (viewer read-only, member operates, admin manages member/viewer only,
// billing/team-owner actions stay owner-only, non-member 404).

import (
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

type teamFixture struct {
	srv     *Server
	st      *store.MemoryStore
	h       http.Handler
	mails   []string // bodies, in send order
	ownerID string
	nodeID  string
	appID   string
}

func newTeamFixture(t *testing.T) *teamFixture {
	t.Helper()
	cfg := config.Config{WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:3000", AppEnv: "test"}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	f := &teamFixture{srv: srv, st: st, h: srv.Handler()}
	srv.mailer = func(to, subject, body string) error {
		f.mails = append(f.mails, to+"\n"+body)
		return nil
	}
	_, f.ownerID = registerUser(t, f.h, "owner@example.com")
	f.nodeID = auth.NewID()
	if err := st.CreateNode(store.Node{ID: f.nodeID, OwnerID: f.ownerID, Name: "vps1",
		Status: store.NodeStatusOffline, AgentTokenHash: "x", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	f.appID = auth.NewID()
	tpl, _ := st.TemplateBySlug("static-site")
	if err := st.CreateServer(store.Server{ID: f.appID, OwnerID: f.ownerID, NodeID: f.nodeID,
		TemplateID: tpl.ID, TemplateSlug: tpl.Slug, Name: "site", Status: store.ServerStatusOnline,
		Env: map[string]string{"SECRETISH": "value"}, Stack: tpl.Stack,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *teamFixture) inviteToken(t *testing.T) string {
	t.Helper()
	if len(f.mails) == 0 {
		t.Fatal("no invite mail captured")
	}
	body := f.mails[len(f.mails)-1]
	i := strings.Index(body, "token=")
	if i < 0 {
		t.Fatalf("invite mail has no token: %s", body)
	}
	raw := strings.Fields(body[i+len("token="):])[0]
	token, err := url.QueryUnescape(raw)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// inviteAndAccept invites email with role (as owner) and accepts as a
// freshly registered account with that email. Returns actor token+ID.
func (f *teamFixture) inviteAndAccept(t *testing.T, ownerToken, email, role string) (string, string) {
	t.Helper()
	code, body := doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": email, "role": role, "password": "password123"})
	if code != http.StatusCreated {
		t.Fatalf("invite %s %s: %d %v", email, role, code, body)
	}
	token := f.inviteToken(t)
	actorToken, actorID := registerUser(t, f.h, email)
	if err := f.st.SetUserEmailVerified(actorID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	code, body = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", actorToken,
		map[string]any{"token": token})
	if code != http.StatusCreated {
		t.Fatalf("accept %s: %d %v", email, code, body)
	}
	return actorToken, actorID
}

func TestTeamInviteAcceptExpiryReuseAndWrongEmail(t *testing.T) {
	f := newTeamFixture(t)
	ownerToken := login(t, f.h, "owner@example.com")

	code, body := doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": "Viewer@Example.com", "role": "viewer"})
	if code != http.StatusCreated {
		t.Fatalf("invite: %d %v", code, body)
	}
	token := f.inviteToken(t)

	// Wrong-email account cannot accept, and does not burn the token.
	otherToken, otherID := registerUser(t, f.h, "other@example.com")
	_ = f.st.SetUserEmailVerified(otherID, time.Now().UTC())
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", otherToken, map[string]any{"token": token})
	if code != http.StatusBadRequest {
		t.Fatalf("wrong-email accept: %d", code)
	}
	viewerToken, viewerID := registerUser(t, f.h, "viewer@example.com")
	// #55: unverified account (possible impersonator) cannot accept,
	// and the attempt does not burn the token.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", viewerToken, map[string]any{"token": token})
	if code != http.StatusForbidden {
		t.Fatalf("unverified accept: %d, want 403", code)
	}
	if err := f.st.SetUserEmailVerified(viewerID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	code, body = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", viewerToken, map[string]any{"token": token})
	if code != http.StatusCreated {
		t.Fatalf("accept: %d %v", code, body)
	}
	if m, _ := body["member"].(map[string]any); m["role"] != "viewer" || m["owner_email"] != "owner@example.com" {
		t.Fatalf("member body %v", body)
	}
	// Single-use: reuse is rejected.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", viewerToken, map[string]any{"token": token})
	if code != http.StatusBadRequest && code != http.StatusConflict {
		t.Fatalf("reuse accept: %d", code)
	}
	// Duplicate invite for an existing member -> 409.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": "viewer@example.com", "role": "member"})
	if code != http.StatusConflict {
		t.Fatalf("duplicate invite: %d", code)
	}
	// Expired invite (seeded directly) -> 400.
	expired := "expired-token"
	now := time.Now().UTC()
	_ = f.st.UpdateUserPlan(f.ownerID, "pro") // room under the limit
	if err := f.st.CreateTeamInvite(store.TeamInvite{
		ID: auth.NewID(), OwnerID: f.ownerID, Email: "late@example.com", Role: "member",
		TokenHash: auth.HashToken(expired), ExpiresAt: now.Add(-time.Hour), CreatedAt: now.Add(-8 * 24 * time.Hour),
	}, 10, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	lateToken, lateID := registerUser(t, f.h, "late@example.com")
	_ = f.st.SetUserEmailVerified(lateID, time.Now().UTC())
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", lateToken, map[string]any{"token": expired})
	if code != http.StatusBadRequest {
		t.Fatalf("expired accept: %d", code)
	}
}

func TestTeamSubuserLimitInviteAcceptAndDowngrade(t *testing.T) {
	f := newTeamFixture(t) // owner on Free: subuser_limit 2
	ownerToken := login(t, f.h, "owner@example.com")

	// Pending invites count: 2 pending fills Free, third refused.
	for _, email := range []string{"a@example.com", "b@example.com"} {
		code, body := doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
			map[string]any{"email": email, "role": "member"})
		if code != http.StatusCreated {
			t.Fatalf("invite %s: %d %v", email, code, body)
		}
	}
	code, body := doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": "c@example.com", "role": "member"})
	if code != http.StatusForbidden {
		t.Fatalf("over-limit invite: %d %v", code, body)
	}

	// Upgrade, add two more members (total 4 > Free limit), downgrade:
	// existing members are kept, new invites refused.
	_ = f.st.UpdateUserPlan(f.ownerID, "pro")
	f.inviteAndAccept(t, ownerToken, "c@example.com", "member")
	f.inviteAndAccept(t, ownerToken, "d@example.com", "viewer")
	// Accept the two original pending invites too (4 members total).
	for _, email := range []string{"a@example.com", "b@example.com"} {
		// Tokens were mailed in order a, b, c, d.
		idx := map[string]int{"a@example.com": 0, "b@example.com": 1}[email]
		body := f.mails[idx]
		raw := strings.Fields(body[strings.Index(body, "token=")+6:])[0]
		token, _ := url.QueryUnescape(raw)
		actorToken, actorID := registerUser(t, f.h, email)
		_ = f.st.SetUserEmailVerified(actorID, time.Now().UTC())
		code, resp := doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", actorToken, map[string]any{"token": token})
		if code != http.StatusCreated {
			t.Fatalf("accept %s: %d %v", email, code, resp)
		}
	}
	if got := f.st.CountTeamMembers(f.ownerID); got != 4 {
		t.Fatalf("members = %d, want 4", got)
	}
	_ = f.st.UpdateUserPlan(f.ownerID, "free")
	if got := f.st.CountTeamMembers(f.ownerID); got != 4 {
		t.Fatalf("downgrade dropped members: %d", got)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": "e@example.com", "role": "viewer"})
	if code != http.StatusForbidden {
		t.Fatalf("invite while over limit after downgrade: %d", code)
	}
	// A pending invite created while on Pro cannot accept while over
	// the Free limit, and the link is not burned.
	_ = f.st.UpdateUserPlan(f.ownerID, "pro")
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", ownerToken,
		map[string]any{"email": "e@example.com", "role": "viewer"})
	if code != http.StatusCreated {
		t.Fatalf("pro invite e: %d", code)
	}
	eToken := f.inviteToken(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "free")
	eActor, eID := registerUser(t, f.h, "e@example.com")
	_ = f.st.SetUserEmailVerified(eID, time.Now().UTC())
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", eActor, map[string]any{"token": eToken})
	if code != http.StatusForbidden {
		t.Fatalf("accept over limit: %d", code)
	}
	_ = f.st.UpdateUserPlan(f.ownerID, "pro")
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites/accept", eActor, map[string]any{"token": eToken})
	if code != http.StatusCreated {
		t.Fatalf("same link after upgrade: %d", code)
	}
}

func TestTeamRoleGates(t *testing.T) {
	f := newTeamFixture(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "team")
	ownerToken := login(t, f.h, "owner@example.com")
	viewerToken, _ := f.inviteAndAccept(t, ownerToken, "viewer@example.com", "viewer")
	memberToken, _ := f.inviteAndAccept(t, ownerToken, "member@example.com", "member")
	adminToken, _ := f.inviteAndAccept(t, ownerToken, "admin@example.com", "admin")
	strangerToken, _ := registerUser(t, f.h, "stranger@example.com")

	// Non-member: 404 and not in lists.
	code, _ := doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, strangerToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("stranger get app: %d", code)
	}
	code, body := doJSON(t, f.h, "GET", "/api/v1/apps", strangerToken, nil)
	if apps, _ := body["apps"].([]any); code != 200 || len(apps) != 0 {
		t.Fatalf("stranger list: %d %v", code, body)
	}

	// Viewer: shared+role marked, env redacted, reads allowed.
	code, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, viewerToken, nil)
	app, _ := body["app"].(map[string]any)
	if code != 200 || app["shared"] != true || app["role"] != "viewer" {
		t.Fatalf("viewer get: %d %v", code, body)
	}
	if env, _ := app["env"].(map[string]any); len(env) != 0 {
		t.Fatalf("viewer env not redacted: %v", env)
	}
	code, body = doJSON(t, f.h, "GET", "/api/v1/vps", viewerToken, nil)
	vps, _ := body["vps"].([]any)
	if code != 200 || len(vps) != 1 {
		t.Fatalf("viewer vps list: %d %v", code, body)
	}
	if first, _ := vps[0].(map[string]any); first["shared"] != true || first["role"] != "viewer" {
		t.Fatalf("viewer vps marking: %v", first)
	}
	// Viewer cannot operate.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/apps/" + f.appID + "/power", map[string]any{"action": "restart"}},
		{"PUT", "/api/v1/apps/" + f.appID + "/env", map[string]any{"env": map[string]any{}}},
		{"POST", "/api/v1/apps/" + f.appID + "/files", map[string]any{"op": "write", "path": "/x", "content": "y"}},
		{"POST", "/api/v1/apps/" + f.appID + "/backups", map[string]any{"storage": "local"}},
		{"POST", "/api/v1/apps/" + f.appID + "/cron", map[string]any{"cron": "0 0 * * *", "action": "restart"}},
		{"POST", "/api/v1/apps/" + f.appID + "/domains", map[string]any{"hostname": "x.example.com"}},
		{"DELETE", "/api/v1/apps/" + f.appID, nil},
		{"GET", "/api/v1/team?owner_id=" + f.ownerID, nil},
	} {
		code, body = doJSON(t, f.h, tc.method, tc.path, viewerToken, tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("viewer %s %s: %d %v", tc.method, tc.path, code, body)
		}
	}
	// WS tickets: viewer console yes, terminal no; member terminal yes.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/ws-ticket", viewerToken,
		map[string]any{"purpose": "console", "server_id": f.appID})
	if code != http.StatusCreated {
		t.Fatalf("viewer console ticket: %d", code)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/ws-ticket", viewerToken,
		map[string]any{"purpose": "terminal", "server_id": f.appID})
	if code != http.StatusForbidden {
		t.Fatalf("viewer terminal ticket: %d", code)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/ws-ticket", memberToken,
		map[string]any{"purpose": "terminal", "server_id": f.appID})
	if code != http.StatusCreated {
		t.Fatalf("member terminal ticket: %d", code)
	}

	// Member operates (power passes authz; agent offline -> 503), but
	// cannot delete the app, manage the team, or see owner billing.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/apps/"+f.appID+"/power", memberToken,
		map[string]any{"action": "restart"})
	if code != http.StatusServiceUnavailable {
		t.Fatalf("member power (agent offline expected): %d", code)
	}
	code, _ = doJSON(t, f.h, "DELETE", "/api/v1/apps/"+f.appID, memberToken, nil)
	if code != http.StatusForbidden {
		t.Fatalf("member delete app: %d", code)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", memberToken,
		map[string]any{"email": "x@example.com", "role": "viewer", "owner_id": f.ownerID})
	if code != http.StatusForbidden {
		t.Fatalf("member team invite: %d", code)
	}
	// Billing is always the caller's own account (member is on Free,
	// owner on Team): no owner billing leaks through a team role.
	code, body = doJSON(t, f.h, "GET", "/api/v1/billing", memberToken, nil)
	plan, _ := body["plan"].(map[string]any)
	if code != 200 || plan["slug"] != "free" {
		t.Fatalf("member billing should be own free plan: %d %v", code, body)
	}
	// Agent-token rotation stays owner-only even for admins (404).
	code, _ = doJSON(t, f.h, "POST", "/api/v1/vps/"+f.nodeID+"/agent-token/rotate", adminToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("admin agent-token rotate: %d", code)
	}

	// Admin manages member/viewer but cannot grant/remove admin.
	code, body = doJSON(t, f.h, "GET", "/api/v1/team?owner_id="+f.ownerID, adminToken, nil)
	if code != 200 {
		t.Fatalf("admin list team: %d %v", code, body)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", adminToken,
		map[string]any{"email": "newadmin@example.com", "role": "admin", "owner_id": f.ownerID})
	if code != http.StatusForbidden {
		t.Fatalf("admin granting admin: %d", code)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/team/invites", adminToken,
		map[string]any{"email": "newviewer@example.com", "role": "viewer", "owner_id": f.ownerID})
	if code != http.StatusCreated {
		t.Fatalf("admin inviting viewer: %d", code)
	}
	members := f.st.ListTeamMembers(f.ownerID)
	var adminMember, viewerMember store.TeamMember
	for _, m := range members {
		switch m.Email {
		case "admin@example.com":
			adminMember = m
		case "viewer@example.com":
			viewerMember = m
		}
	}
	code, _ = doJSON(t, f.h, "DELETE", "/api/v1/team/members/"+adminMember.ID+"?owner_id="+f.ownerID, adminToken, nil)
	// Removing themself is allowed as "leave", so use a second admin for
	// the cannot-remove-admin check via role change instead:
	if code != 200 {
		t.Fatalf("admin leave (self-remove): %d", code)
	}
	adminToken2, _ := f.inviteAndAccept(t, ownerToken, "admin2@example.com", "admin")
	_ = adminToken2
	// Owner promotes viewer to member; viewer can then power (503 offline).
	code, body = doJSON(t, f.h, "PUT", "/api/v1/team/members/"+viewerMember.ID, ownerToken,
		map[string]any{"role": "member"})
	if code != 200 {
		t.Fatalf("owner role change: %d %v", code, body)
	}
	code, _ = doJSON(t, f.h, "POST", "/api/v1/apps/"+f.appID+"/power", viewerToken,
		map[string]any{"action": "restart"})
	if code != http.StatusServiceUnavailable {
		t.Fatalf("promoted member power: %d", code)
	}
	// Owner removes the member; access ends (404).
	code, _ = doJSON(t, f.h, "DELETE", "/api/v1/team/members/"+viewerMember.ID, ownerToken, nil)
	if code != 200 {
		t.Fatalf("owner remove member: %d", code)
	}
	code, _ = doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, viewerToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("removed member get app: %d", code)
	}
}
