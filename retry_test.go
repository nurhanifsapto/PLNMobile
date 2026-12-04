package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func retryFixture(t *testing.T) (*Engine, *Order, *bool, *int) {
	t.Helper()
	e := testEngine(t)
	_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
	o := &Order{ID: "retry-source-000001", ExternalRef: "customer-order-1", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "unknown", PaymentStage: "pln_process", Hash: "old-INQUIRY", Created: now(), PaymentURL: plnBase + "/u/webview/payment-check/failed"}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	settled, pushes := false, 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/transactions/detail/"):
			if settled {
				jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
			} else {
				jsonResponse(w, 404, M{})
			}
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "meter_id": o.Meter}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000}}})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "TEST"}})
		case strings.HasSuffix(r.URL.Path, "push-order"):
			pushes++
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "new-reference"}})
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			jsonResponse(w, 200, M{"data": M{"totalAmount": 20000}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "new-INQUIRY", "totalAmount": 20000}})
		default:
			t.Errorf("unexpected request (must not debit): %s %s", r.Method, r.URL.Path)
			jsonResponse(w, 500, M{})
		}
	})
	return e, o, &settled, &pushes
}

func TestRetryConcurrentAndRestartReturnsOneReplacement(t *testing.T) {
	e, old, _, pushes := retryFixture(t)
	var wg sync.WaitGroup
	results := make(chan *Order, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, err := e.retryOrder(context.Background(), old.ID)
			if err != nil {
				t.Error(err)
			}
			results <- o
		}()
	}
	wg.Wait()
	close(results)
	id := ""
	for o := range results {
		if o == nil {
			t.Fatal("nil replacement")
		}
		if id == "" {
			id = o.ID
		}
		if o.ID != id || o.Status != "quoted" || o.RetryOf != old.ID || o.Hash == old.Hash || o.ExternalRef == old.ExternalRef {
			t.Fatal("replacement identity invalid")
		}
	}
	if *pushes != 1 {
		t.Fatalf("pushes=%d", *pushes)
	}
	s, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	e = newEngine(s)
	o, err := e.retryOrder(context.Background(), old.ID)
	if err != nil || o.ID != id || s.read().Orders[old.ID].RetryOrderID != id {
		t.Fatal("retry link not durable")
	}
}

func TestRetryLateReceiptStopsCreationAndPayment(t *testing.T) {
	t.Run("before replacement", func(t *testing.T) {
		e, old, settled, pushes := retryFixture(t)
		*settled = true
		o, err := e.retryOrder(context.Background(), old.ID)
		if err != nil || o.Status != "success" || o.ID != old.ID || *pushes != 0 {
			t.Fatal("late success ignored")
		}
	})
	t.Run("before payment", func(t *testing.T) {
		e, old, settled, _ := retryFixture(t)
		next, err := e.retryOrder(context.Background(), old.ID)
		if err != nil {
			t.Fatal(err)
		}
		*settled = true
		o, err := e.pay(context.Background(), next.ID, next.Total)
		if err != nil || o.Status != "success" || o.ID != old.ID {
			t.Fatal("late receipt did not stop debit")
		}
	})
}

func TestRetryRejectsUncertainDebitAndUntrustedFailureURL(t *testing.T) {
	for _, tc := range []struct{ stage, url string }{
		{"allo_debit", plnBase + "/u/webview/payment-check/failed"},
		{"pln_process", ""},
		{"pln_process", "https://evil.invalid/u/webview/payment-check/failed"},
		{"pln_process", plnBase + "/u/webview/payment-check/failed?ambiguous=1"},
	} {
		t.Run(tc.stage+tc.url, func(t *testing.T) {
			e, old, _, pushes := retryFixture(t)
			old.PaymentStage, old.PaymentURL = tc.stage, tc.url
			_ = e.saveOrder(old)
			_, err := e.retryOrder(context.Background(), old.ID)
			if err == nil || *pushes != 0 {
				t.Fatal("unsafe retry accepted")
			}
		})
	}
}

func TestAlloFailureAndExpiredPagesNeverCallDebit(t *testing.T) {
	for _, page := range []string{"failed", "expired"} {
		t.Run(page, func(t *testing.T) {
			e := testEngine(t)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			calls := 0
			mock(t, e, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if !strings.HasSuffix(r.URL.Path, "inquiry/process") {
					t.Fatal("unexpected debit")
				}
				jsonResponse(w, 200, M{"data": M{"url": plnBase + "/u/webview/payment-check/" + page}})
			})
			o := &Order{ID: "failure-quote-0001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "quoted", Expires: now() + 60000, Hash: "fresh-INQUIRY"}
			_ = e.saveOrder(o)
			got, err := e.pay(context.Background(), o.ID, o.Total)
			if err == nil || got.Status != "payment_setup_failed" || !got.CanRetry || calls != 1 {
				t.Fatal("failure page not classified")
			}
			_, _ = e.pay(context.Background(), o.ID, o.Total)
			if calls != 1 {
				t.Fatal("failed payment replayed")
			}
		})
	}
}

func TestExpiredQuoteReturnsOrderAndFreshRetry(t *testing.T) {
	e, old, _, _ := retryFixture(t)
	old.Status = "quoted"
	old.PaymentStage = ""
	old.PaymentURL = ""
	old.Expires = now() - 1000
	_ = e.saveOrder(old)
	o, err := e.pay(context.Background(), old.ID, old.Total)
	if err == nil || o == nil || !o.CanRetry || failureCode(err, o) != "QUOTE_EXPIRED" {
		t.Fatal("expired quote lost recovery info")
	}
	next, err := e.retryOrder(context.Background(), old.ID)
	if err != nil || next.Hash == old.Hash || next.Expires <= now() {
		t.Fatal("quote not renewed")
	}
	got, err := e.pay(context.Background(), old.ID, old.Total)
	if err != nil || got.ID != next.ID {
		t.Fatal("superseded quote did not lead to replacement")
	}
}

func TestSignedH2HRetryAndPaymentGate(t *testing.T) {
	e, old, _, pushes := retryFixture(t)
	settings, err := e.saveIntegrationSettings(true, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(path, body string) (int, M) {
		r := httptest.NewRequest("POST", path, bytes.NewBufferString(body))
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("Authorization", "Bearer "+str(settings["apiKey"]))
		r.Header.Set("X-Gerbang-Timestamp", ts)
		r.Header.Set("X-Gerbang-Signature", integrationSignature(str(settings["secret"]), ts, "POST", path, []byte(body)))
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		var result M
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		return w.Code, result
	}
	status, response := call("/integrations/v1/orders/"+old.ID+"/retry", "{}")
	next := object(response["data"])
	if status != 200 || next["status"] != "quoted" || next["id"] != old.ID || next["refId"] != old.ExternalRef || next["attemptId"] == old.ID {
		t.Fatalf("retry: %d %v", status, response)
	}
	status, response = call("/integrations/v1/orders/"+old.ID+"/retry", "{}")
	if status != 200 || object(response["data"])["id"] != next["id"] || *pushes != 1 {
		t.Fatal("H2H duplicate retry")
	}
	status, _ = call("/integrations/v1/orders/"+str(next["id"])+"/pay", string(marshal(M{"total": 20000, "attemptId": next["attemptId"]})))
	if status != 403 {
		t.Fatal("retry bypassed payment gate")
	}
}

func TestFailurePolicyAndRetryKeepPublicIdentityAndWebhook(t *testing.T) {
	e, old, _, _ := retryFixture(t)
	if _, err := e.saveWebhookSettings("https://example.invalid/callback", true); err != nil {
		t.Fatal(err)
	}
	if e.orderView(old).Status != "failed" {
		t.Fatal("failure should be immediate by default")
	}
	if err := e.setOrderFailurePolicy(true); err != nil {
		t.Fatal(err)
	}
	view := e.orderView(old)
	if view.Status != "pending" || !view.CanRetry {
		t.Fatal("hold policy not applied")
	}
	next, err := e.retryOrder(context.Background(), old.ID)
	if err != nil {
		t.Fatal(err)
	}
	view = e.orderView(next)
	parent, _ := e.getOrder(old.ID)
	if view.ID != old.ID || view.TransactionNo != parent.TransactionNo || view.ExternalRef != old.ExternalRef || view.AttemptID != next.ID || len(view.Attempts) != 2 {
		t.Fatal("public identity changed")
	}
	if _, err = e.orderAttempt(old.ID, "", true); err == nil {
		t.Fatal("missing attempt accepted")
	}
	if _, err = e.orderAttempt(old.ID, old.ID, true); err == nil {
		t.Fatal("stale attempt accepted")
	}
	if _, err = e.orderAttempt(old.ID, next.ID, true); err != nil {
		t.Fatal(err)
	}
	next.Status = "success"
	next.Receipt = M{"token": "1111 2222 3333 4444 5555"}
	if err = e.saveOrder(next); err != nil {
		t.Fatal(err)
	}
	view = e.orderView(parent)
	if view.Status != "success" || view.ID != old.ID || findToken(view.Receipt) == "" {
		t.Fatal("success not shown on original transaction")
	}
	event, err := e.replayOrderWebhook(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	var payload M
	_ = json.Unmarshal(event.Payload, &payload)
	data := object(object(payload["data"])["order"])
	if event.OrderID != old.ID || data["id"] != old.ID || data["refId"] != old.ExternalRef || data["status"] != "success" {
		t.Fatalf("webhook lost identity: %v", data)
	}
	s, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.read().HoldFailedOrders || orderView(s.read(), storedOrder(s.read().Orders[old.ID])).Status != "success" {
		t.Fatal("policy or result not persisted")
	}
}
