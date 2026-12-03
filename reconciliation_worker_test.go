package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestBackgroundStatusCheckEnqueuesWebhookWithoutDebit(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.saveWebhookSettings("https://webkamu.example/callback", true); err != nil {
		t.Fatal(err)
	}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/transactions/detail/worker-TRANSACTION"):
			jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 5000, "kwh": 3.2}}})
		default:
			t.Errorf("unexpected upstream call during status check: %s %s", r.Method, r.URL.Path)
		}
	})
	o := &Order{ID: "worker-pending-0001", Username: "081234567890", Meter: "123456789012", Amount: 5000, Method: "BILPAY", Status: "pending", Hash: "worker-INQUIRY", Created: now(), MeterData: M{"meter_id": "123456789012"}}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	e.reconcileOpenOrders(context.Background())
	saved, err := e.getOrder(o.ID)
	if err != nil || saved.Status != "success" || len(e.webhookEvents(o.ID)) != 2 {
		t.Fatalf("background reconciliation did not queue success callback: %v, %v", saved, err)
	}
	e.reconcileOpenOrders(context.Background())
	if len(e.webhookEvents(o.ID)) != 2 {
		t.Fatal("rechecking a completed order created duplicate webhook")
	}
}
