package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestManualCloseWebhookReportsFailedAndLaterSuccess(t *testing.T) {
	e := testEngine(t)
	if _, err := e.saveWebhookSettings("https://example.invalid/callback", true); err != nil {
		t.Fatal(err)
	}
	o := &Order{ID: "manual-close-webhook-1", ExternalRef: "external-order-1", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Created: now() - 600000, Status: "unknown", Hash: "old-INQUIRY", PaymentStage: "allo_debit"}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	closed, err := e.closeUnpaidOrder(o.ID, true)
	if err != nil || closed.Status != "closed" {
		t.Fatal("manual closure failed", err)
	}
	assertEvent := func(event *WebhookEvent, want string) {
		t.Helper()
		var payload M
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		data := object(object(payload["data"])["order"])
		if data["status"] != want || data["id"] != o.ID || data["refId"] != o.ExternalRef {
			t.Fatalf("wrong public payload: %v", data)
		}
		if want == "failed" && (data["errorCode"] != "MANUALLY_CLOSED_UNPAID" || data["resolution"] != "manual_unpaid" || num(data["closedAt"]) == 0) {
			t.Fatalf("manual resolution missing: %v", data)
		}
	}
	var automatic *WebhookEvent
	for _, event := range e.store.read().WebhookEvents {
		if event.OrderID == o.ID && event.Type == "order.status_changed" && event.Created >= closed.ClosedAt {
			automatic = event
		}
	}
	if automatic == nil {
		t.Fatal("no status event for manual closure")
	}
	assertEvent(automatic, "failed")
	snapshot, err := e.replayOrderWebhook(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(snapshot, "failed")
	view := e.orderView(closed)
	if view.Status != "failed" || !view.CanRetry || view.TransactionNo != closed.TransactionNo {
		t.Fatal("dashboard/H2H status differs from webhook")
	}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/v3/transactions/detail/old-TRANSACTION" {
			jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
			return
		}
		if r.Method == "GET" && r.URL.Path == "/u/pp/v1/meter/denom-list" {
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000}}})
			return
		}
		jsonResponse(w, 404, M{})
	})
	got, err := e.reconcile(context.Background(), o.ID)
	if err != nil || got.Status != "success" || e.orderView(got).Status != "success" {
		t.Fatal("late PLN token did not win", err)
	}
	snapshot, err = e.replayOrderWebhook(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(snapshot, "success")
}
