package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionsIssueAndParse(t *testing.T) {
	s := NewSessions([]byte(strings.Repeat("k", 32)))
	token, exp := s.Issue("U123")
	if time.Until(exp) < SessionTTL-time.Minute {
		t.Fatalf("expiry too short: %v", exp)
	}
	got, err := s.Parse(token)
	if err != nil || got != "U123" {
		t.Fatalf("Parse() = %q, %v; want U123, nil", got, err)
	}
}

func TestSessionsRejectsTamperedAndForeignTokens(t *testing.T) {
	s := NewSessions([]byte(strings.Repeat("k", 32)))
	other := NewSessions([]byte(strings.Repeat("x", 32)))
	token, _ := s.Issue("U123")
	payload, sig, _ := strings.Cut(token, ".")
	forgedPayload, _, _ := strings.Cut(func() string { t, _ := s.Issue("UATTACKER"); return t }(), ".")

	cases := map[string]string{
		"empty":            "",
		"no dot":           payload,
		"swapped payload":  forgedPayload + "." + sig,
		"flipped sig":      payload + "." + strings.Repeat("A", len(sig)),
		"other key":        func() string { t, _ := other.Issue("U123"); return t }(),
		"garbage":          "abc.def",
		"plain user id":    "U123",
		"bearer-like junk": "Bearer " + token,
	}
	for name, tok := range cases {
		if _, err := s.Parse(tok); err == nil {
			t.Errorf("%s: Parse accepted an invalid token", name)
		}
	}
}

func TestSessionsRejectsExpired(t *testing.T) {
	s := NewSessions([]byte(strings.Repeat("k", 32)))
	token, _ := s.Issue("U123")
	s.now = func() time.Time { return time.Now().Add(SessionTTL + time.Hour) }
	if _, err := s.Parse(token); err == nil {
		t.Fatal("Parse accepted an expired token")
	}
}

func TestLoadOrCreateKeyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "session.key")
	k1, err := LoadOrCreateKey(path)
	if err != nil || len(k1) != 32 {
		t.Fatalf("create: %v len=%d", err, len(k1))
	}
	k2, err := LoadOrCreateKey(path)
	if err != nil || string(k1) != string(k2) {
		t.Fatalf("reload returned a different key: %v", err)
	}
	if err := os.WriteFile(path, []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(path); err == nil {
		t.Fatal("accepted a malformed key file")
	}
}

func TestChannelIDFromLiffID(t *testing.T) {
	cases := map[string]string{
		"2012281635-bf3JljdZ": "2012281635",
		"  123-abc ":          "123",
		"":                    "",
		"nodash":              "",
		"abc-def":             "",
	}
	for in, want := range cases {
		if got := ChannelIDFromLiffID(in); got != want {
			t.Errorf("ChannelIDFromLiffID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLineVerifier(t *testing.T) {
	var gotForm string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		gotForm = r.Form.Encode()
		switch r.Form.Get("id_token") {
		case "good":
			w.Write([]byte(`{"sub":"U1","name":"小明","aud":"123"}`))
		case "nosub":
			w.Write([]byte(`{"name":"x"}`))
		case "down":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_request","error_description":"IdToken expired."}`))
		}
	}))
	defer srv.Close()
	v := NewLineVerifier("123")
	v.Endpoint = srv.URL

	claims, err := v.Verify(context.Background(), "good")
	if err != nil || claims.Sub != "U1" || claims.Name != "小明" {
		t.Fatalf("good token: %+v %v", claims, err)
	}
	if !strings.Contains(gotForm, "client_id=123") {
		t.Fatalf("client_id not sent: %s", gotForm)
	}
	if _, err := v.Verify(context.Background(), "expired"); !errors.Is(err, ErrInvalidIDToken) {
		t.Fatalf("expired token: want ErrInvalidIDToken, got %v", err)
	}
	if _, err := v.Verify(context.Background(), "nosub"); !errors.Is(err, ErrInvalidIDToken) {
		t.Fatalf("missing sub: want ErrInvalidIDToken, got %v", err)
	}
	if _, err := v.Verify(context.Background(), "down"); err == nil || errors.Is(err, ErrInvalidIDToken) {
		t.Fatalf("server error: want generic error, got %v", err)
	}
}
