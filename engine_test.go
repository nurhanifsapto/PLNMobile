package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testEngine(t *testing.T) *Engine {
	t.Helper()
	s := &Store{path: filepath.Join(t.TempDir(), "state.enc"), state: newState()}
	s.state.Key = "test-secret"
	s.state.Prefix = "test-prefix"
	s.state.Accounts["081234567890"] = &Account{Username: "081234567890", Access: "old.access.token", Refresh: "refresh-secret", AccessExpiry: now() - 1000, RefreshExpiry: now() + 86400000, MobileToken: "device", Device: M{}, AutoRefresh: true, Status: "ready"}
	if err := s.update(func(*State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	return newEngine(s)
}

// Live read-only probes may receive Set-Cookie, but must never overwrite the
// running server's vault. Keep all incidental session updates in a temp copy.
func probeEngine(t *testing.T, s *Store) *Engine {
	t.Helper()
	return newEngine(&Store{path: filepath.Join(t.TempDir(), "probe.enc"), state: s.read()})
}
func mock(t *testing.T, e *Engine, h http.HandlerFunc) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	e.base = s.URL
}
func TestConcurrentRefreshIsPersistedOnce(t *testing.T) {
	e := testEngine(t)
	var count atomic.Int32
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/u/auth/v1/access-token" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("refresh must not carry bearer")
		}
		if r.Header.Get("signature") == "" {
			t.Error("missing signature")
		}
		count.Add(1)
		time.Sleep(20 * time.Millisecond)
		jsonResponse(w, 200, M{"code": 200, "data": M{"accessToken": "new.access.token", "refreshToken": "rotated", "accessTokenExpiresSec": 3600, "refreshTokenExpiresMins": 300}})
	})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := e.lock("081234567890")
			defer unlock()
			a, _ := e.account("081234567890")
			if err := e.refresh(context.Background(), a, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatalf("refresh count %d", count.Load())
	}
	reopened, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.read().Accounts["081234567890"].Refresh != "rotated" {
		t.Fatal("rotated refresh token not saved")
	}
}
func TestRejectedRefreshRequiresLogin(t *testing.T) {
	e := testEngine(t)
	var count int
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		count++
		jsonResponse(w, 401, M{"error": "unauthorized"})
	})
	a, _ := e.account("081234567890")
	_ = e.refresh(context.Background(), a, true)
	a, _ = e.account(a.Username)
	if a.Status != "needs_login" {
		t.Fatal(a.Status)
	}
	_ = e.refresh(context.Background(), a, true)
	if count != 1 {
		t.Fatal("revoked refresh was retried")
	}
}
func TestNoCredentialRedirect(t *testing.T) {
	e := testEngine(t)
	var leaked bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true }))
	defer target.Close()
	mock(t, e, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) })
	a, _ := e.account("081234567890")
	_, err := e.pln(context.Background(), a, "GET", "/u/auth/v1/me", nil)
	if err == nil || leaked {
		t.Fatal("redirect was followed")
	}
}
func TestPaymentRetryAndRestartCannotReplay(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
	var process atomic.Int32
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		process.Add(1)
		jsonResponse(w, 503, M{"error": "timeout"})
	})
	o := &Order{ID: "order-test-123456789", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Hash: "hash", Status: "quoted", Expires: now() + 60000}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = e.pay(context.Background(), o.ID, 20000) }()
	}
	wg.Wait()
	if process.Load() != 1 {
		t.Fatalf("paid %d times", process.Load())
	}
	s, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	e2 := newEngine(s)
	e2.base = e.base
	restored, err := e2.pay(context.Background(), o.ID, 20000)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Status != "unknown" || process.Load() != 1 {
		t.Fatal("replayed after restart")
	}
	if restored.Hash != "hash" {
		t.Fatal("reconciliation hash lost")
	}
}
func TestPrepareQuoteContractAndTotal(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
	var calls []string
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "accounts/check"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "name": "TEST"}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000}}, "kwhMax": 1584, "kwhPakai": "410.50", "kwhSisa": "1173.50"})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "TEST", "email": "test@example.invalid", "phone": "081234567890"}})
		case strings.HasSuffix(r.URL.Path, "push-order"):
			var body M
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body["transactionDetails"].([]any)) != 1 {
				t.Error("missing product")
			}
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "ref"}})
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "ref", "totalAmount": 22500}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			if r.URL.Query().Get("orderID") != "ref" {
				t.Error("orderID must be a query parameter")
			}
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "hash", "totalAmount": 22500}})
		default:
			t.Error("unexpected endpoint")
			jsonResponse(w, 500, M{})
		}
	})
	o, err := e.prepare(context.Background(), &Order{ID: "quote-test-123456789", Username: "081234567890", Meter: "123456789012", Amount: 20000, Method: "ALLOWALLET"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != "quoted" || o.Fee != 2500 || len(calls) != 7 {
		t.Fatalf("unexpected quote %#v calls %v", o, calls)
	}
	_, err = e.pay(context.Background(), o.ID, 20000)
	if err == nil || len(calls) != 7 {
		t.Fatal("accepted wrong confirmed total")
	}
}
func TestReceiptAndSecretSerialization(t *testing.T) {
	o := Order{Hash: "secret-hash", Gateway: M{"nonce": "secret-nonce"}, Receipt: M{"informations": []any{M{"label": "TOKEN", "value": "1234 5678 1234 5678 1234"}}}}
	if findToken(o.Receipt) == "" {
		t.Fatal("token not extracted")
	}
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), "secret-") {
		t.Fatal("private payment context exposed")
	}
}
func TestCSRFAndAuthentication(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error {
		s.Sessions[digest("test-session")] = Session{Expires: now() + 14*86400000, CSRF: "test-csrf"}
		return nil
	})
	a := &App{engine: e, attempts: map[string]throttle{}}
	h := a.handler()
	for _, tc := range []struct {
		cookie, csrf, origin string
		want                 int
	}{{"", "", "", 401}, {"test-session", "", "", 403}, {"test-session", "test-csrf", "https://evil.invalid", 403}, {"test-session", "test-csrf", "", 200}} {
		r := httptest.NewRequest("POST", "http://localhost/api/account/auto", strings.NewReader(`{"username":"081234567890","enabled":true}`))
		if tc.cookie != "" {
			r.AddCookie(&http.Cookie{Name: "pln_session", Value: tc.cookie})
		}
		r.Header.Set("X-CSRF-Token", tc.csrf)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
}
