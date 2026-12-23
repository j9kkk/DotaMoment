package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func setupLifecycleTest(t *testing.T, cfg Config, deps LifecycleDeps) (*Store, *LifecycleHandlers, *Middleware, http.Handler) {
	t.Helper()
	db := openTestDB(t)
	if cfg.SessionSecret == "" {
		cfg.SessionSecret = "lifecycle-test-secret-32-bytes!!"
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.MigrateLifecycle(); err != nil {
		t.Fatalf("MigrateLifecycle: %v", err)
	}
	// Verify idempotency
	if err := store.MigrateLifecycle(); err != nil {
		t.Fatalf("MigrateLifecycle second call: %v", err)
	}
	lh := NewLifecycleHandlers(store, cfg, deps)
	mw := NewMiddleware(store, cfg)
	mux := http.NewServeMux()
	lh.Register(mux)
	return store, lh, mw, mw.Wrap(mux)
}

func TestSessionManagementAndRevocation(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	curTime := base
	store, lh, mw, handler := setupLifecycleTest(t, Config{Enabled: true}, LifecycleDeps{AuthEnabled: true})
	clock := func() time.Time { return curTime }
	store.SetClock(clock)
	lh.SetClock(clock)
	mw.SetClock(clock)

	u1, err := store.RegisterEmailUser("sess1@example.com", "StrongPass123", "PlayerOne", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser u1: %v", err)
	}
	u2, err := store.RegisterEmailUser("sess2@example.com", "StrongPass123", "PlayerTwo", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser u2: %v", err)
	}

	tok1, hash1, _, err := store.CreateSession(u1.ID, ClientTypeWeb, "Chrome/130", "10.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	curTime = base.Add(10 * time.Minute)
	tok2, hash2, _, err := store.CreateSession(u1.ID, ClientTypeMiniprogram, "WeChat/8.0", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}
	curTime = base.Add(20 * time.Minute)
	tok3, hash3, _, err := store.CreateSession(u1.ID, ClientTypeWeb, "Firefox/132", "10.0.0.3")
	if err != nil {
		t.Fatalf("CreateSession 3: %v", err)
	}
	// Another user's session that u1 must NEVER be able to revoke.
	tokU2, hashU2, _, err := store.CreateSession(u2.ID, ClientTypeWeb, "Safari/18", "10.0.0.9")
	if err != nil {
		t.Fatalf("CreateSession u2: %v", err)
	}
	_ = tok2
	_ = tok3

	// ListUserSessions via store: ordered by last_seen_at DESC, 16-char prefix only, IsCurrent accurate.
	list, err := store.ListUserSessions(u1.ID, hash1)
	if err != nil {
		t.Fatalf("ListUserSessions: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(list))
	}
	if list[0].SessionID != hash3[:16] || list[1].SessionID != hash2[:16] || list[2].SessionID != hash1[:16] {
		t.Fatalf("unexpected ordering or prefix: %+v", list)
	}
	if !list[2].IsCurrent || list[0].IsCurrent || list[1].IsCurrent {
		t.Fatalf("unexpected IsCurrent flags: %+v", list)
	}
	for _, s := range list {
		if len(s.SessionID) != 16 {
			t.Fatalf("expected 16-char session_id, got %q", s.SessionID)
		}
		if s.SessionID == hash1 || s.SessionID == tok1 {
			t.Fatal("must never expose full token_hash or raw token")
		}
	}

	// HTTP GET /api/me/sessions requires auth
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/me/sessions", nil)
	rrUnauth := httptest.NewRecorder()
	handler.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated sessions list, got %d", rrUnauth.Code)
	}

	// HTTP GET /api/me/sessions with Bearer tok1
	reqList := httptest.NewRequest(http.MethodGet, "/api/me/sessions", nil)
	reqList.Header.Set("Authorization", "Bearer "+tok1)
	rrList := httptest.NewRecorder()
	handler.ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK {
		t.Fatalf("GET /api/me/sessions status=%d body=%s", rrList.Code, rrList.Body.String())
	}
	var listResp struct {
		Items []SessionInfo `json:"items"`
	}
	if err := json.Unmarshal(rrList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode sessions resp: %v", err)
	}
	if len(listResp.Items) != 3 {
		t.Fatalf("expected 3 sessions from HTTP, got %d", len(listResp.Items))
	}

	// Invalid session id format -> 400
	reqBadID := httptest.NewRequest(http.MethodDelete, "/api/me/sessions/not-a-hex-prefix!", nil)
	reqBadID.Header.Set("Authorization", "Bearer "+tok1)
	rrBadID := httptest.NewRecorder()
	handler.ServeHTTP(rrBadID, reqBadID)
	if rrBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid session id, got %d", rrBadID.Code)
	}

	// Cross-user revocation must fail with 404 and leave u2's session intact.
	reqCross := httptest.NewRequest(http.MethodDelete, "/api/me/sessions/"+hashU2[:16], nil)
	reqCross.Header.Set("Authorization", "Bearer "+tok1)
	rrCross := httptest.NewRecorder()
	handler.ServeHTTP(rrCross, reqCross)
	if rrCross.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-user session revoke, got %d", rrCross.Code)
	}
	if _, _, err := store.GetSessionUser(tokU2, curTime); err != nil {
		t.Fatalf("u2 session must remain valid: %v", err)
	}

	// Revoke single session (hash2) via HTTP
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/me/sessions/"+hash2[:16], nil)
	reqDel.Header.Set("Authorization", "Bearer "+tok1)
	rrDel := httptest.NewRecorder()
	handler.ServeHTTP(rrDel, reqDel)
	if rrDel.Code != http.StatusOK {
		t.Fatalf("DELETE /api/me/sessions/{id} status=%d body=%s", rrDel.Code, rrDel.Body.String())
	}

	// Revoke other sessions via HTTP (keeps tok1, removes tok3)
	reqRevokeOthers := httptest.NewRequest(http.MethodPost, "/api/me/sessions/revoke-others", nil)
	reqRevokeOthers.Header.Set("Authorization", "Bearer "+tok1)
	rrRevokeOthers := httptest.NewRecorder()
	handler.ServeHTTP(rrRevokeOthers, reqRevokeOthers)
	if rrRevokeOthers.Code != http.StatusOK {
		t.Fatalf("POST /api/me/sessions/revoke-others status=%d body=%s", rrRevokeOthers.Code, rrRevokeOthers.Body.String())
	}
	var revokeResp struct {
		OK      bool  `json:"ok"`
		Revoked int64 `json:"revoked"`
	}
	if err := json.Unmarshal(rrRevokeOthers.Body.Bytes(), &revokeResp); err != nil {
		t.Fatalf("decode revoke-others: %v", err)
	}
	if !revokeResp.OK || revokeResp.Revoked != 1 {
		t.Fatalf("expected ok=true revoked=1, got %+v", revokeResp)
	}

	remaining, err := store.ListUserSessions(u1.ID, hash1)
	if err != nil {
		t.Fatalf("ListUserSessions after revoke-others: %v", err)
	}
	if len(remaining) != 1 || !remaining[0].IsCurrent {
		t.Fatalf("expected only current session remaining, got %+v", remaining)
	}
}

func TestUpdateProfileAndModeration(t *testing.T) {
	store, _, _, handler := setupLifecycleTest(t, Config{Enabled: true}, LifecycleDeps{
		AuthEnabled: true,
		ModerateText: func(_ context.Context, text, _ string) (bool, string) {
			if strings.Contains(text, "违规词") {
				return false, "昵称包含违规词"
			}
			return true, ""
		},
	})

	u, err := store.RegisterEmailUser("profile@example.com", "StrongPass123", "OldNick", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser: %v", err)
	}
	tok, _, _, err := store.CreateSession(u.ID, ClientTypeWeb, "UA", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Moderation rejection returns 400 CONTENT_UNSAFE and does not alter nickname.
	bodyBad := bytes.NewBufferString(`{"nickname":"包含违规词的昵称"}`)
	reqBad := httptest.NewRequest(http.MethodPatch, "/api/me/profile", bodyBad)
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	rrBad := httptest.NewRecorder()
	handler.ServeHTTP(rrBad, reqBad)
	if rrBad.Code != http.StatusBadRequest || !strings.Contains(rrBad.Body.String(), "CONTENT_UNSAFE") {
		t.Fatalf("expected 400 CONTENT_UNSAFE, got status=%d body=%s", rrBad.Code, rrBad.Body.String())
	}

	// Invalid avatar scheme (javascript:) rejected with 400 INVALID_PROFILE.
	bodyBadAvatar := bytes.NewBufferString(`{"avatar_url":"javascript:alert(1)"}`)
	reqBadAvatar := httptest.NewRequest(http.MethodPatch, "/api/me/profile", bodyBadAvatar)
	reqBadAvatar.Header.Set("Authorization", "Bearer "+tok)
	rrBadAvatar := httptest.NewRecorder()
	handler.ServeHTTP(rrBadAvatar, reqBadAvatar)
	if rrBadAvatar.Code != http.StatusBadRequest || !strings.Contains(rrBadAvatar.Body.String(), "INVALID_PROFILE") {
		t.Fatalf("expected 400 INVALID_PROFILE, got status=%d body=%s", rrBadAvatar.Code, rrBadAvatar.Body.String())
	}

	// Valid nickname (>40 runes trimmed/truncated) + valid https avatar URL succeeds.
	longNick := "  " + strings.Repeat("刀", 45) + "  "
	payload, _ := json.Marshal(map[string]string{
		"nickname":   longNick,
		"avatar_url": "https://cdn.example.com/avatar.png",
	})
	reqOK := httptest.NewRequest(http.MethodPatch, "/api/me/profile", bytes.NewReader(payload))
	reqOK.Header.Set("Authorization", "Bearer "+tok)
	rrOK := httptest.NewRecorder()
	handler.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("PATCH /api/me/profile status=%d body=%s", rrOK.Code, rrOK.Body.String())
	}
	var resp struct {
		OK   bool  `json:"ok"`
		User *User `json:"user"`
	}
	if err := json.Unmarshal(rrOK.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode profile resp: %v", err)
	}
	if !resp.OK || resp.User == nil {
		t.Fatalf("unexpected profile resp: %+v", resp)
	}
	if len([]rune(resp.User.Nickname)) != 40 {
		t.Fatalf("expected nickname truncated to 40 runes, got %d (%q)", len([]rune(resp.User.Nickname)), resp.User.Nickname)
	}
	if resp.User.AvatarURL != "https://cdn.example.com/avatar.png" {
		t.Fatalf("unexpected avatar_url: %q", resp.User.AvatarURL)
	}

	// Updating nickname alone preserves existing avatar_url.
	reqNickOnly := httptest.NewRequest(http.MethodPatch, "/api/me/profile", bytes.NewBufferString(`{"nickname":"圣剑剑圣"}`))
	reqNickOnly.Header.Set("Authorization", "Bearer "+tok)
	rrNickOnly := httptest.NewRecorder()
	handler.ServeHTTP(rrNickOnly, reqNickOnly)
	if rrNickOnly.Code != http.StatusOK {
		t.Fatalf("PATCH nickname-only status=%d body=%s", rrNickOnly.Code, rrNickOnly.Body.String())
	}
	reloaded, err := store.GetUserByID(u.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if reloaded.Nickname != "圣剑剑圣" || reloaded.AvatarURL != "https://cdn.example.com/avatar.png" {
		t.Fatalf("expected nickname updated and avatar preserved, got %+v", reloaded)
	}
}

func TestDeleteAccountGuardsAndAnonymization(t *testing.T) {
	inFlight := false
	cleanedUserID := ""

	store, _, _, handler := setupLifecycleTest(t, Config{
		Enabled:     true,
		AdminEmails: []string{"root@example.com"},
	}, LifecycleDeps{
		AuthEnabled: true,
		HasInFlightJobs: func(userID string) (bool, error) {
			return inFlight, nil
		},
		CleanupUserData: func(_ context.Context, userID string) error {
			cleanedUserID = userID
			return nil
		},
	})

	// 1. Admin self-delete guard (both env-pinned admin and store-level guard).
	admin, err := store.RegisterEmailUser("root@example.com", "AdminPass123", "RootAdmin", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser admin: %v", err)
	}
	adminTok, _, _, err := store.CreateSession(admin.ID, ClientTypeWeb, "UA", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession admin: %v", err)
	}
	if _, err := store.DeleteAccount(admin.ID, "AdminPass123", "DELETE"); !errors.Is(err, ErrCannotDeleteAdmin) {
		t.Fatalf("expected ErrCannotDeleteAdmin from store, got %v", err)
	}
	reqAdmin := httptest.NewRequest(http.MethodDelete, "/api/me", bytes.NewBufferString(`{"password":"AdminPass123","confirm":"DELETE"}`))
	reqAdmin.Header.Set("Authorization", "Bearer "+adminTok)
	rrAdmin := httptest.NewRecorder()
	handler.ServeHTTP(rrAdmin, reqAdmin)
	if rrAdmin.Code != http.StatusForbidden || !strings.Contains(rrAdmin.Body.String(), "CANNOT_DELETE_ADMIN") {
		t.Fatalf("expected 403 CANNOT_DELETE_ADMIN, got status=%d body=%s", rrAdmin.Code, rrAdmin.Body.String())
	}

	// 2. Normal user setup with phone, steam32, and multiple sessions.
	u, err := store.RegisterEmailUser("victim@example.com", "UserPass123", "NormalUser", 12345678)
	if err != nil {
		t.Fatalf("RegisterEmailUser user: %v", err)
	}
	if _, err := store.UpdatePhone(u.ID, "13800138000"); err != nil {
		t.Fatalf("UpdatePhone: %v", err)
	}
	tok1, _, _, err := store.CreateSession(u.ID, ClientTypeWeb, "Chrome", "1.1.1.1")
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	tok2, _, _, err := store.CreateSession(u.ID, ClientTypeMiniprogram, "MP", "2.2.2.2")
	if err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}

	// Wrong confirm -> 400
	reqNoConfirm := httptest.NewRequest(http.MethodDelete, "/api/me", bytes.NewBufferString(`{"password":"UserPass123","confirm":"YES"}`))
	reqNoConfirm.Header.Set("Authorization", "Bearer "+tok1)
	rrNoConfirm := httptest.NewRecorder()
	handler.ServeHTTP(rrNoConfirm, reqNoConfirm)
	if rrNoConfirm.Code != http.StatusBadRequest || !strings.Contains(rrNoConfirm.Body.String(), "DELETE_REQUIRES_CONFIRM") {
		t.Fatalf("expected 400 DELETE_REQUIRES_CONFIRM, got status=%d body=%s", rrNoConfirm.Code, rrNoConfirm.Body.String())
	}

	// In-flight job guard -> 409 HAS_INFLIGHT_JOBS
	inFlight = true
	reqInFlight := httptest.NewRequest(http.MethodDelete, "/api/me", bytes.NewBufferString(`{"password":"UserPass123","confirm":"DELETE"}`))
	reqInFlight.Header.Set("Authorization", "Bearer "+tok1)
	rrInFlight := httptest.NewRecorder()
	handler.ServeHTTP(rrInFlight, reqInFlight)
	if rrInFlight.Code != http.StatusConflict || !strings.Contains(rrInFlight.Body.String(), "HAS_INFLIGHT_JOBS") {
		t.Fatalf("expected 409 HAS_INFLIGHT_JOBS, got status=%d body=%s", rrInFlight.Code, rrInFlight.Body.String())
	}
	inFlight = false

	// Wrong password -> 401 INVALID_CREDENTIALS
	reqWrongPw := httptest.NewRequest(http.MethodDelete, "/api/me", bytes.NewBufferString(`{"password":"WrongPassword","confirm":"DELETE"}`))
	reqWrongPw.Header.Set("Authorization", "Bearer "+tok1)
	rrWrongPw := httptest.NewRecorder()
	handler.ServeHTTP(rrWrongPw, reqWrongPw)
	if rrWrongPw.Code != http.StatusUnauthorized || !strings.Contains(rrWrongPw.Body.String(), "INVALID_CREDENTIALS") {
		t.Fatalf("expected 401 INVALID_CREDENTIALS, got status=%d body=%s", rrWrongPw.Code, rrWrongPw.Body.String())
	}

	// Successful account deletion -> 200, clears cookie, runs CleanupUserData, anonymizes PII, revokes all sessions, preserves users.id.
	reqOK := httptest.NewRequest(http.MethodDelete, "/api/me", bytes.NewBufferString(`{"password":"UserPass123","confirm":"delete"}`))
	reqOK.Header.Set("Authorization", "Bearer "+tok1)
	rrOK := httptest.NewRecorder()
	handler.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("DELETE /api/me status=%d body=%s", rrOK.Code, rrOK.Body.String())
	}
	if cleanedUserID != u.ID {
		t.Fatalf("expected CleanupUserData called with %q, got %q", u.ID, cleanedUserID)
	}
	clearedCookie := false
	for _, c := range rrOK.Result().Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			clearedCookie = true
		}
	}
	if !clearedCookie {
		t.Fatal("expected dm_session cookie to be cleared on account deletion")
	}

	// User row ID preserved, PII anonymized, status='deleted'
	deletedUser, err := store.GetUserByID(u.ID)
	if err != nil {
		t.Fatalf("expected user row to remain for ledger audit: %v", err)
	}
	if deletedUser.Status != StatusDeleted ||
		deletedUser.Email != "" ||
		deletedUser.EmailVerified ||
		deletedUser.PasswordHash != "" ||
		deletedUser.Phone != "" ||
		deletedUser.WeChatUnionID != "" ||
		deletedUser.WeChatWebOpenID != "" ||
		deletedUser.WeChatMPOpenID != "" ||
		deletedUser.Nickname != deletedUserNickname ||
		deletedUser.AvatarURL != "" ||
		deletedUser.Steam32ID != 0 {
		t.Fatalf("user not properly anonymized: %+v", deletedUser)
	}

	// Both sessions revoked
	if _, _, err := store.GetSessionUser(tok1, time.Now()); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected tok1 revoked, got %v", err)
	}
	if _, _, err := store.GetSessionUser(tok2, time.Now()); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected tok2 revoked, got %v", err)
	}

	// Old email can now be registered again because partial unique index excludes empty email.
	if _, err := store.RegisterEmailUser("victim@example.com", "NewUserPass123", "Reborn", 0); err != nil {
		t.Fatalf("expected anonymized email to be reusable: %v", err)
	}
}

func TestAuditLogsAndAdminAuthGuard(t *testing.T) {
	base := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	curTime := base
	store, lh, mw, handler := setupLifecycleTest(t, Config{
		Enabled:     true,
		AdminEmails: []string{"admin@example.com"},
	}, LifecycleDeps{
		AuthEnabled:  true,
		AdminDevOpen: true, // MUST be ignored when AuthEnabled=true!
	})
	clock := func() time.Time { return curTime }
	store.SetClock(clock)
	lh.SetClock(clock)
	mw.SetClock(clock)

	admin, err := store.RegisterEmailUser("admin@example.com", "AdminPass123", "Admin", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser admin: %v", err)
	}
	user, err := store.RegisterEmailUser("user@example.com", "UserPass123", "User", 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser user: %v", err)
	}
	adminTok, _, _, err := store.CreateSession(admin.ID, ClientTypeWeb, "AdminUA", "10.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession admin: %v", err)
	}
	userTok, _, _, err := store.CreateSession(user.ID, ClientTypeWeb, "UserUA", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateSession user: %v", err)
	}

	// Seed audit logs across timestamps
	if err := store.RecordAudit(user.ID, user.ID, "login", "ok", "1.1.1.1", "UA1", "first"); err != nil {
		t.Fatalf("RecordAudit 1: %v", err)
	}
	curTime = base.Add(1 * time.Minute)
	if err := store.RecordAudit(admin.ID, user.ID, "admin_adjust_credits", "ok", "2.2.2.2", "UA2", "delta=50"); err != nil {
		t.Fatalf("RecordAudit 2: %v", err)
	}

	// Unauthenticated -> 401 (even though AdminDevOpen was passed, AuthEnabled=true forces it off!)
	rrUnauth := httptest.NewRecorder()
	handler.ServeHTTP(rrUnauth, httptest.NewRequest(http.MethodGet, "/api/admin/audit-logs", nil))
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated admin audit logs, got %d", rrUnauth.Code)
	}

	// Normal user -> 403
	reqUser := httptest.NewRequest(http.MethodGet, "/api/admin/audit-logs", nil)
	reqUser.Header.Set("Authorization", "Bearer "+userTok)
	rrUser := httptest.NewRecorder()
	handler.ServeHTTP(rrUser, reqUser)
	if rrUser.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin user, got %d", rrUser.Code)
	}

	// Admin -> 200 with filtering by action & user_id
	reqAdmin := httptest.NewRequest(http.MethodGet, "/api/admin/audit-logs?action=admin_adjust_credits&user_id="+user.ID+"&limit=10&offset=0", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+adminTok)
	rrAdmin := httptest.NewRecorder()
	handler.ServeHTTP(rrAdmin, reqAdmin)
	if rrAdmin.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/audit-logs status=%d body=%s", rrAdmin.Code, rrAdmin.Body.String())
	}
	var auditResp struct {
		Items []AuditLogEntry `json:"items"`
		Total int             `json:"total"`
	}
	if err := json.Unmarshal(rrAdmin.Body.Bytes(), &auditResp); err != nil {
		t.Fatalf("decode audit resp: %v", err)
	}
	if auditResp.Total != 1 || len(auditResp.Items) != 1 {
		t.Fatalf("expected 1 filtered audit entry, got total=%d items=%+v", auditResp.Total, auditResp.Items)
	}
	if auditResp.Items[0].ActorID != admin.ID || auditResp.Items[0].TargetUserID != user.ID || auditResp.Items[0].Detail != "delta=50" {
		t.Fatalf("unexpected audit entry: %+v", auditResp.Items[0])
	}

	// PruneAuditLogs removes entries older than retentionDays.
	pruned, err := store.PruneAuditLogs(base.AddDate(0, 0, 181), 180)
	if err != nil {
		t.Fatalf("PruneAuditLogs: %v", err)
	}
	if pruned != 2 {
		t.Fatalf("expected 2 pruned audit logs, got %d", pruned)
	}

	// Verify AdminDevOpen works ONLY when AuthEnabled=false.
	_, _, _, devHandler := setupLifecycleTest(t, Config{Enabled: false}, LifecycleDeps{
		AuthEnabled:  false,
		AdminDevOpen: true,
	})
	rrDev := httptest.NewRecorder()
	devHandler.ServeHTTP(rrDev, httptest.NewRequest(http.MethodGet, "/api/admin/audit-logs", nil))
	if rrDev.Code != http.StatusOK {
		t.Fatalf("expected 200 when AuthEnabled=false && AdminDevOpen=true, got %d", rrDev.Code)
	}
}

func TestPruneGuestDailyUsage(t *testing.T) {
	store, _, _, _ := setupLifecycleTest(t, Config{Enabled: true}, LifecycleDeps{AuthEnabled: true})
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, BeijingLocation)

	// Insert rows for 10 days ago, 8 days ago, 7 days ago (boundary kept), and today.
	days := []string{
		BeijingDay(now.AddDate(0, 0, -10)),
		BeijingDay(now.AddDate(0, 0, -8)),
		BeijingDay(now.AddDate(0, 0, -7)),
		BeijingDay(now),
	}
	for _, day := range days {
		if _, err := store.db.Exec(
			`INSERT INTO guest_daily_usage (guest_key, day, used_count, updated_at) VALUES (?, ?, 1, ?)`,
			"gid:deadbeef00000001", day, now.Unix(),
		); err != nil {
			t.Fatalf("seed guest_daily_usage %s: %v", day, err)
		}
	}

	removed, err := store.PruneGuestDailyUsage(now, 7)
	if err != nil {
		t.Fatalf("PruneGuestDailyUsage: %v", err)
	}
	if removed != 2 {
		t.Fatalf("expected 2 old guest_daily_usage rows pruned, got %d", removed)
	}

	var remaining int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM guest_daily_usage`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining guest_daily_usage: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("expected 2 remaining rows, got %d", remaining)
	}
}
