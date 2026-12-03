package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSavedMotionPINEncryptedAndNeverReturned(t *testing.T) {
	e := testEngine(t)
	user := "081234567890"
	if err := e.setMotionPIN(user, "123", false); err == nil {
		t.Fatal("invalid PIN accepted")
	}
	if err := e.setMotionPIN(user, "654321", false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(e.store.path)
	if err != nil || bytes.Contains(raw, []byte("654321")) {
		t.Fatal("PIN persisted in plaintext")
	}
	s, err := openStore(e.store.path)
	if err != nil || s.read().Accounts[user].MotionPayPIN != "654321" {
		t.Fatal("PIN missing after restart")
	}
	e = newEngine(s)
	_ = e.store.update(func(s *State) error {
		s.Sessions[digest("fixture-session")] = Session{Expires: now() + 60000, CSRF: "csrf"}
		return nil
	})
	app := &App{engine: e, attempts: map[string]throttle{}}
	r := httptest.NewRequest("GET", "http://localhost/api/me", nil)
	r.AddCookie(&http.Cookie{Name: "pln_session", Value: "fixture-session"})
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), "654321") || !strings.Contains(w.Body.String(), `"motionPinConfigured":true`) {
		t.Fatal("account API leaked PIN or missed configured flag")
	}
	// Exercise fallback through pay; stop at the simulated process boundary.
	_ = e.store.update(func(s *State) error { s.Accounts[user].AccessExpiry = now() + 3600000; return nil })
	o := &Order{ID: "saved-pin-order-00001", Username: user, Method: "MOTIONPAY", Amount: 20000, Total: 20000, Status: "quoted", Expires: now() + 60000}
	_ = e.saveOrder(o)
	calls := 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) { calls++; jsonResponse(w, 503, M{}) })
	got, _ := e.pay(context.Background(), o.ID, o.Total)
	if calls != 1 || got.Status != "unknown" {
		t.Fatal("saved PIN did not reach payment preparation")
	}
	if err := e.setMotionPIN(user, "", true); err != nil {
		t.Fatal(err)
	}
	s, _ = openStore(e.store.path)
	if s.read().Accounts[user].MotionPayPIN != "" {
		t.Fatal("PIN removal not persisted")
	}
}

func TestQuotaDropsFrom500KTo200KAfterSuccess(t *testing.T) {
	e := testEngine(t)
	user := "081234567890"
	_ = e.store.update(func(s *State) error { s.Accounts[user].AccessExpiry = now() + 3600000; return nil })
	a, _ := e.account(user)
	purchased := false
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/transactions/detail/") {
			purchased = true
			jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "denom-list") {
			max, left := 500000, 600
			if purchased {
				max, left = 200000, 250
			}
			jsonResponse(w, 200, M{"kwhMax": 1584, "kwhSisa": left, "data": []M{{"denom": 20000}, {"denom": max}, {"denom": 1000000, "isOnlySplu": true}}})
			return
		}
		t.Fatal("unexpected endpoint")
	})
	q, err := e.purchaseQuota(context.Background(), a, "123456789012")
	if err != nil {
		t.Fatal(err)
	}
	filterQuota(q, false)
	if num(q["maxDenomination"]) != 500000 {
		t.Fatal("wrong pre-purchase limit")
	}
	o := &Order{ID: "quota-purchase-00001", Username: user, Meter: "123456789012", Status: "pending", Hash: "quota-INQUIRY", MeterData: M{"purchaseQuota": q}}
	_ = e.saveOrder(o)
	got, err := e.reconcile(context.Background(), o.ID)
	if err != nil || got.Status != "success" || num(got.PostPurchaseQuota["maxDenomination"]) != 200000 {
		t.Fatal("post-purchase denominations not refreshed")
	}
	if num(object(got.MeterData["purchaseQuota"])["maxDenomination"]) != 500000 {
		t.Fatal("pre-purchase snapshot overwritten")
	}
	s, _ := openStore(e.store.path)
	b, _ := json.Marshal(s.read().Orders[o.ID])
	if !bytes.Contains(b, []byte(`"postPurchaseQuota"`)) {
		t.Fatal("post-purchase quota missing from history")
	}
}
