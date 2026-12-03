package main

import (
	"context"
	"net/http"
	"testing"
)

func TestExtraReadEndpointsAndInvoice(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil }); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/meter/accounts":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer refresh-secret" {
				t.Error("meter auth/method")
			}
			seen["meters"] = true
			jsonResponse(w, 200, M{"data": []any{M{"id": 42, "number": "123456789012", "meter_type": "postpaid"}}})
		case "/api/v2/meter/account/42/billing":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer refresh-secret" {
				t.Error("billing auth/method")
			}
			seen["billing"] = true
			jsonResponse(w, 200, M{"data": M{"status": "unpaid"}})
		case "/u/activity/v1/activity/transaction/activity":
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer old.access.token" {
				t.Error("history auth/method")
			}
			seen["history"] = true
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case "/adamantium/v1/payment/gateway/list":
			if r.Method != "GET" || r.URL.Query().Get("product") != "PREPAID" {
				t.Error("gateway request")
			}
			seen["gateways"] = true
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case "/api/v1/download/invoice-token":
			if r.URL.Query().Get("data") != "abc-TRANSACTION" {
				t.Error("invoice hash was not converted")
			}
			seen["invoice"] = true
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7\nvalid fixture"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	ctx := context.Background()
	if _, err := e.meterAccounts(ctx, "081234567890"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.meterBilling(ctx, "081234567890", "123456789012"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.plnActivity(ctx, "081234567890", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.paymentGateways(ctx, "081234567890"); err != nil {
		t.Fatal(err)
	}
	if b, err := e.invoiceForHash(ctx, "081234567890", "abc-INQUIRY"); err != nil || len(b) == 0 {
		t.Fatalf("invoice failed: %v", err)
	}
	if len(seen) != 5 {
		t.Fatalf("missing requests: %v", seen)
	}
}

func TestInvoiceRejectsOutsideHost(t *testing.T) {
	for _, input := range []string{
		"https://example.org/api/v1/download/invoice-token?data=abc",
		"https://connect-gateway.pln.co.id.evil.org/api/v1/download/invoice-token?data=abc",
		"http://connect-gateway.pln.co.id/api/v1/download/invoice-token?data=abc",
		"https://connect-gateway.pln.co.id/api/v1/download/invoice-token",
	} {
		if _, err := invoicePath(input); err == nil {
			t.Fatalf("accepted external or invalid invoice URL")
		}
	}
}
