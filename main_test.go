package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"cash_carole_record/internal/auth"
	"cash_carole_record/internal/record"
)

const (
	userNi   = "Uni000000000000000000000000000001"
	userNa   = "Una000000000000000000000000000002"
	stranger = "Ustranger0000000000000000000000003"
)

// fakeVerifier 模擬 LINE 驗證端點：ID token "valid:<userId>" 視為有效。
type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, idToken string) (auth.IDTokenClaims, error) {
	if userID, ok := strings.CutPrefix(idToken, "valid:"); ok {
		return auth.IDTokenClaims{Sub: userID, Name: "LINE名稱-" + userID[:3]}, nil
	}
	return auth.IDTokenClaims{}, auth.ErrInvalidIDToken
}

type testEnv struct {
	t        *testing.T
	db       *sql.DB
	router   *gin.Engine
	sessions *auth.Sessions
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := record.InitDB(filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, u := range [][2]string{{userNi, record.PersonNi}, {userNa, record.PersonNa}} {
		if _, err := db.Exec(`INSERT INTO lineUserWhitelist (user_id, person) VALUES (?, ?)`, u[0], u[1]); err != nil {
			t.Fatal(err)
		}
	}
	sessions := auth.NewSessions([]byte(strings.Repeat("s", 32)))
	webhookCalled := func(c *gin.Context) { c.Status(http.StatusTeapot) }
	r := newRouter(db, auth.NewHandler(db, fakeVerifier{}, sessions), "123-abc", webhookCalled)
	return &testEnv{t: t, db: db, router: r, sessions: sessions}
}

func (e *testEnv) do(method, path, token, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func (e *testEnv) login(userID string) string {
	e.t.Helper()
	w := e.do("POST", "/api/login", "", `{"idToken":"valid:`+userID+`"}`)
	if w.Code != http.StatusOK {
		e.t.Fatalf("login %s: HTTP %d %s", userID, w.Code, w.Body)
	}
	var res struct{ Token string }
	json.Unmarshal(w.Body.Bytes(), &res)
	return res.Token
}

func (e *testEnv) insertRecord(owner, userID string) int64 {
	e.t.Helper()
	res, err := e.db.Exec(`INSERT INTO records (category_id, amount, date, line_user_id, owner)
		VALUES ('lunch', 100, '2026-12-01', ?, ?)`, userID, owner)
	if err != nil {
		e.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *testEnv) recordCount() int {
	var n int
	e.db.QueryRow(`SELECT COUNT(*) FROM records`).Scan(&n)
	return n
}

// 受保護路由清單；新增 API 時也要加進來，測試會確認它不能匿名存取。
var protectedRoutes = []struct{ method, path, body string }{
	{"GET", "/api/records?month=2026-12", ""},
	{"GET", "/api/records?date=2026-12-01", ""},
	{"GET", "/api/records", ""},
	{"POST", "/api/records", `{"categoryId":"lunch","amount":1,"date":"2026-12-01"}`},
	{"PUT", "/api/records/1", `{"categoryId":"lunch","amount":1,"date":"2026-12-01"}`},
	{"DELETE", "/api/records/1", ""},
	{"GET", "/api/settlement?month=2026-12", ""},
	{"GET", "/api/me", ""},
	{"GET", "/api/spend-categories", ""},
	{"POST", "/api/spend-categories", `{"id":"x","name":"x","icon":"x"}`},
}

func TestEveryRegisteredAPIRouteIsClassified(t *testing.T) {
	e := newTestEnv(t)
	public := map[string]bool{
		"POST /webhook": true, "POST /api/login": true, "POST /api/log": true, "GET /api/liff-config": true,
	}
	protected := map[string]bool{}
	for _, r := range protectedRoutes {
		path, _, _ := strings.Cut(r.path, "?")
		path = strings.Replace(path, "/1", "/:id", 1)
		protected[r.method+" "+path] = true
	}
	for _, ri := range e.router.Routes() {
		key := ri.Method + " " + ri.Path
		if !public[key] && !protected[key] {
			t.Errorf("route %s is neither in the public list nor covered by protectedRoutes", key)
		}
	}
}

func TestProtectedRoutesRejectAnonymousAndForgedRequests(t *testing.T) {
	e := newTestEnv(t)
	id := e.insertRecord(record.PersonNi, userNi)
	otherKey := auth.NewSessions([]byte(strings.Repeat("z", 32)))
	forged, _ := otherKey.Issue(userNi)

	for _, r := range protectedRoutes {
		path := strings.Replace(r.path, "/1", "/"+itoa(id), 1)
		for name, token := range map[string]string{
			"no token":        "",
			"raw userId":      userNi,
			"token wrong key": forged,
			"garbage":         "not.a.token",
		} {
			w := e.do(r.method, path, token, r.body)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with %s: HTTP %d, want 401", r.method, path, name, w.Code)
			}
		}
	}
	if n := e.recordCount(); n != 1 {
		t.Fatalf("records changed by unauthorized requests: count=%d", n)
	}
}

func TestOldLineUserIDQueryNoLongerAuthenticates(t *testing.T) {
	e := newTestEnv(t)
	if w := e.do("GET", "/api/me?lineUserId="+userNi, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("/api/me?lineUserId: HTTP %d, want 401", w.Code)
	}
	// 舊的白名單查詢端點已移除，不能再拿來探測白名單或改顯示名稱。
	w := e.do("POST", "/api/validate-line-userId", "", `{"userId":"`+userNi+`","displayName":"hacked"}`)
	if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "valid") {
		t.Fatalf("validate-line-userId still works: %s", w.Body)
	}
	var name sql.NullString
	e.db.QueryRow(`SELECT display_name FROM lineUserWhitelist WHERE user_id=?`, userNi).Scan(&name)
	if name.String == "hacked" {
		t.Fatal("display name was changed without authentication")
	}
}

func TestLogin(t *testing.T) {
	e := newTestEnv(t)
	cases := []struct {
		name, body string
		want       int
	}{
		{"whitelisted", `{"idToken":"valid:` + userNa + `"}`, 200},
		{"not whitelisted", `{"idToken":"valid:` + stranger + `"}`, 403},
		{"invalid id token", `{"idToken":"forged"}`, 401},
		{"missing id token", `{}`, 400},
		{"raw user id is not a token", `{"idToken":"` + userNa + `"}`, 401},
	}
	for _, c := range cases {
		if w := e.do("POST", "/api/login", "", c.body); w.Code != c.want {
			t.Errorf("%s: HTTP %d, want %d (%s)", c.name, w.Code, c.want, w.Body)
		}
	}
	var name string
	e.db.QueryRow(`SELECT display_name FROM lineUserWhitelist WHERE user_id=?`, userNa).Scan(&name)
	if name != "LINE名稱-Una" {
		t.Fatalf("display name from verified token not saved: %q", name)
	}
}

func TestAuthenticatedFlowUsesTokenIdentity(t *testing.T) {
	e := newTestEnv(t)
	tokNa := e.login(userNa)

	// /api/me 依 token 回傳身分，忽略 query 參數。
	w := e.do("GET", "/api/me?lineUserId="+userNi, tokNa, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"person":"拿"`) {
		t.Fatalf("/api/me: HTTP %d %s", w.Code, w.Body)
	}

	// 新增時即使 body 冒充別人，記帳者仍是 token 的主人。
	w = e.do("POST", "/api/records", tokNa,
		`{"categoryId":"lunch","amount":120,"date":"2026-12-02","lineUserId":"`+userNi+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: HTTP %d %s", w.Code, w.Body)
	}
	var created record.Record
	json.Unmarshal(w.Body.Bytes(), &created)
	if created.LineUserID != userNa || created.Owner != record.PersonNa {
		t.Fatalf("create stored recorder=%q owner=%q, want %q/拿", created.LineUserID, created.Owner, userNa)
	}

	path := "/api/records/" + itoa(created.ID)
	for _, r := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/records?month=2026-12", "", 200},
		{"GET", "/api/settlement?month=2026-12", "", 200},
		{"GET", "/api/spend-categories", "", 200},
		{"PUT", path, `{"categoryId":"dinner","amount":130,"date":"2026-12-02"}`, 200},
		{"DELETE", path, "", 200},
	} {
		if w := e.do(r.method, r.path, tokNa, r.body); w.Code != r.want {
			t.Errorf("%s %s: HTTP %d, want %d (%s)", r.method, r.path, w.Code, r.want, w.Body)
		}
	}
}

func TestRemovedFromWhitelistRevokesSessionImmediately(t *testing.T) {
	e := newTestEnv(t)
	tok := e.login(userNi)
	if w := e.do("GET", "/api/me", tok, ""); w.Code != 200 {
		t.Fatalf("before removal: HTTP %d", w.Code)
	}
	e.db.Exec(`DELETE FROM lineUserWhitelist WHERE user_id=?`, userNi)
	if w := e.do("GET", "/api/records", tok, ""); w.Code != http.StatusForbidden {
		t.Fatalf("after removal: HTTP %d, want 403", w.Code)
	}
}

func TestPublicRoutesStillWork(t *testing.T) {
	e := newTestEnv(t)
	if w := e.do("GET", "/api/liff-config", "", ""); w.Code != 200 {
		t.Errorf("liff-config: HTTP %d", w.Code)
	}
	if w := e.do("POST", "/api/log", "", `{"msg":"hi"}`); w.Code != 200 {
		t.Errorf("log: HTTP %d", w.Code)
	}
	if w := e.do("POST", "/webhook", "", `{}`); w.Code != http.StatusTeapot {
		t.Errorf("webhook not routed to its handler: HTTP %d", w.Code)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
