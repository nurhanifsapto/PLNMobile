package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPLNCheckoutSessionSurvivesRestartAndIsolatesAccounts(t *testing.T) {
	e := testEngine(t)
	a, _ := e.account("081234567890")
	calls := 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method == "GET" {
			http.SetCookie(w, &http.Cookie{Name: "checkout-session", Value: "private-session", Path: "/adamantium", HttpOnly: true})
		} else {
			cookie, err := r.Cookie("checkout-session")
			if r.Header.Get("x-plnmobile-token") == "other-device" {
				if err == nil {
					t.Error("account cookies crossed accounts")
				}
			} else if err != nil || cookie.Value != "private-session" {
				t.Error("checkout lost its session")
			}
			if len(r.TransferEncoding) != 1 || r.TransferEncoding[0] != "chunked" || r.ContentLength != -1 {
				t.Error("native chunked request framing lost")
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"hash":"test-hash"}` {
				t.Error("request payload changed")
			}
		}
		jsonResponse(w, 200, M{"code": 200, "data": M{}})
	})
	if _, err := e.request(context.Background(), a, "GET", "/u/auth/v1/me", nil, "access", true); err != nil {
		t.Fatal(err)
	}
	s, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	restarted := newEngine(s)
	restarted.base = e.base
	a, _ = restarted.account(a.Username)
	if _, err := restarted.request(context.Background(), a, "POST", "/adamantium/v1/payment/secure/inquiry/process", M{"hash": "test-hash"}, "access", true); err != nil {
		t.Fatal(err)
	}
	other := &Account{Username: "other-account", MobileToken: "other-device"}
	if _, err := restarted.request(context.Background(), other, "POST", "/adamantium/v1/payment/secure/inquiry/process", M{"hash": "test-hash"}, "access", true); err != nil {
		t.Fatal(err)
	}
	if e.http.Jar != nil || restarted.http.Jar != nil {
		t.Error("shared provider client acquired PLN cookies")
	}
	if calls != 3 {
		t.Fatalf("unexpected request replay: %d", calls)
	}
	entries, _ := e.diagnostics.read("")
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "private-session") {
		t.Fatal("cookie leaked into diagnostics")
	}
}

func TestPLNCookieScopeExpiryAndDeletion(t *testing.T) {
	u, _ := url.Parse("https://connect-gateway.pln.co.id/adamantium/start")
	j := newPLNCookieJar(u, nil)
	j.SetCookies(u, []*http.Cookie{
		{Name: "kept", Value: "secret", Domain: ".pln.co.id", Path: "/", MaxAge: 30, Secure: true},
		{Name: "wrong-domain", Value: "secret", Domain: "example.com", Path: "/"},
		{Name: "expired", Value: "secret", Expires: time.Now().Add(-time.Second), Path: "/"},
		{Name: "scoped", Value: "secret"},
	})
	if len(j.Cookies(u)) != 2 {
		t.Fatal("accepted invalid cookies or lost valid cookies")
	}
	for _, raw := range []string{"https://ipg.allobank.co.id/", "http://connect-gateway.pln.co.id/", "https://connect-gateway.pln.co.id:8443/"} {
		other, _ := url.Parse(raw)
		if len(j.Cookies(other)) != 0 {
			t.Fatal("cookie escaped origin")
		}
	}
	root, _ := url.Parse("https://connect-gateway.pln.co.id/")
	if len(j.Cookies(root)) != 1 {
		t.Fatal("cookie path scope lost")
	}
	if j.saved[0].Cookie.MaxAge != 0 || j.saved[0].Cookie.Expires.IsZero() {
		t.Fatal("Max-Age would restart after reopening")
	}
	j.SetCookies(u, []*http.Cookie{{Name: "kept", Path: "/", MaxAge: -1}})
	reopened := newPLNCookieJar(u, j.saved)
	if len(reopened.Cookies(root)) != 0 {
		t.Fatal("deleted cookie restored")
	}
}

func TestPLNCookieSaveFailureNeverReplaysRequest(t *testing.T) {
	e := testEngine(t)
	a, _ := e.account("081234567890")
	calls := 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "secret", Path: "/"})
		jsonResponse(w, 200, M{"data": M{"url": plnBase + "/u/webview/payment-check/failed"}})
	})
	e.store.path = t.TempDir() // Cannot replace a directory with the encrypted vault.
	if _, err := e.request(context.Background(), a, "POST", "/adamantium/v1/payment/secure/inquiry/process", M{"hash": "hash"}, "access", true); err == nil {
		t.Fatal("save failure was hidden")
	}
	if calls != 1 {
		t.Fatal("payment replayed after storage failure")
	}
}
