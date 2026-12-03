package main

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTransactionNumbersBackfillAndContinue(t *testing.T) {
	s := newState()
	day := time.Date(2026, 9, 27, 0, 15, 0, 0, wib).UnixMilli()
	s.Orders["later"] = &SavedOrder{Order: Order{ID: "later", Created: day + 60000}}
	s.Orders["earlier"] = &SavedOrder{Order: Order{ID: "earlier", Created: day}}
	assignMissingTransactionNumbers(&s)
	if s.Orders["earlier"].TransactionNo != "TRX-2709202601" || s.Orders["later"].TransactionNo != "TRX-2709202602" {
		t.Fatalf("unexpected transaction numbers: %s, %s", s.Orders["earlier"].TransactionNo, s.Orders["later"].TransactionNo)
	}
	if got := nextTransactionNo(&s, day+120000); got != "TRX-2709202603" {
		t.Fatalf("sequence did not continue: %s", got)
	}
	if got := nextTransactionNo(&s, day-3600000); got != "TRX-2609202601" {
		t.Fatalf("WIB date boundary wrong: %s", got)
	}
	assignMissingTransactionNumbers(&s)
	if s.Orders["earlier"].TransactionNo != "TRX-2709202601" {
		t.Fatal("backfill changed existing number")
	}
}

func TestWebhookDeliveryAndReplayNeverCallsPayment(t *testing.T) {
	e := testEngine(t)
	e.webhookAllowPrivate = true
	var calls atomic.Int32
	var eventIDs []string
	var payloads []M
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid webhook request")
		}
		body, _ := io.ReadAll(r.Body)
		var payload M
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Error(err)
		}
		ts := r.Header.Get("X-Gerbang-Timestamp")
		want := "sha256=" + webhookSignature(e.store.read().Webhook.Secret, ts, body)
		if !hmac.Equal([]byte(want), []byte(r.Header.Get("X-Gerbang-Signature"))) {
			t.Error("signature mismatch")
		}
		eventIDs = append(eventIDs, r.Header.Get("X-Gerbang-Delivery"))
		payloads = append(payloads, payload)
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte("server busy"))
			return
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	e.webhookHTTP = receiver.Client()
	settings, err := e.saveWebhookSettings(receiver.URL+"/hook", true)
	if err != nil || settings["secret"] == "" {
		t.Fatalf("settings: %v", err)
	}
	o := &Order{ID: "webhook-order-0001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Status: "quoted", Created: now()}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	if len(e.webhookEvents(o.ID)) != 1 {
		t.Fatal("same status created duplicate event")
	}
	e.deliverDueWebhooks(context.Background())
	first := e.webhookEvents(o.ID)[0]
	if first["status"] != "dicoba ulang" || first["httpStatus"] != 503 {
		t.Fatalf("first delivery state: %v", first)
	}
	if attempts := first["deliveryLog"].([]WebhookAttempt); len(attempts) != 1 || attempts[0].Response != "server busy" || attempts[0].HTTPStatus != 503 {
		t.Fatalf("callback response was not recorded: %v", attempts)
	}
	if _, err := e.retryWebhook(first["id"].(string)); err != nil {
		t.Fatal(err)
	}
	e.deliverDueWebhooks(context.Background())
	if e.webhookEvents(o.ID)[0]["status"] != "terkirim" || eventIDs[0] != eventIDs[1] {
		t.Fatal("retry was not idempotent")
	}
	if attempts := e.webhookEvents(o.ID)[0]["deliveryLog"].([]WebhookAttempt); len(attempts) != 2 || attempts[1].HTTPStatus != 204 {
		t.Fatalf("retry history incomplete: %v", attempts)
	}
	o.Status = "success"
	o.Receipt = M{"token": "1111 2222 3333 4444 5555"}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	if _, err := e.replayOrderWebhook(o.ID); err != nil {
		t.Fatal(err)
	}
	e.deliverDueWebhooks(context.Background())
	if len(e.webhookEvents(o.ID)) != 3 || calls.Load() != 4 {
		t.Fatal("status and replay events were not delivered")
	}
	last := object(object(payloads[len(payloads)-1]["data"])["order"])
	if last["transactionNo"] != o.TransactionNo || last["token"] != "1111 2222 3333 4444 5555" {
		t.Fatalf("transaction payload incomplete: %v", last)
	}
	if strings.Contains(string(e.store.read().WebhookEvents[eventIDs[len(eventIDs)-1]].Payload), "refresh-secret") {
		t.Fatal("account credential leaked")
	}
}

func TestWebhookRequiresPublicHTTPS(t *testing.T) {
	for _, raw := range []string{"http://example.com/hook", "https://localhost/hook", "https://127.0.0.1/hook", "https://example.com:8443/hook", "https://user:pass@example.com/hook", "https://example.com/hook#frag"} {
		if _, err := validateWebhookURL(raw, false); err == nil {
			t.Fatalf("accepted unsafe URL: %s", raw)
		}
	}
	if _, err := validateWebhookURL("https://webkamu.example/hook", false); err != nil {
		t.Fatal(err)
	}
}
