package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckout811ContractAndCustomerIDMapping(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var pushCustomerID string
	var confirmQuery string
	var seenCheckFeeV2, seenProcessV2, seenChunkedV2 bool

	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-plnmobile-version"); got != "8.1.4" {
			t.Errorf("x-plnmobile-version = %q, want 8.1.4", got)
		}
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			jsonResponse(w, 200, M{"code": 200, "data": M{
				"type":     "prepaid",
				"name":     "PELANGGAN UJI",
				"meter_id": "537613702483",
				"meter_no": "14234567890",
			}})
		case strings.HasSuffix(r.URL.Path, "/denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000, "kwh": 12.9}}})
		case r.URL.Path == "/u/auth/v1/me":
			jsonResponse(w, 200, M{"code": 200, "data": M{"name": "Pembeli", "phone": "081234567890", "email": "buyer@example.com"}})
		case r.URL.Path == "/adamantium/v1/payment/secure/inquiry/push-order":
			raw, _ := io.ReadAll(r.Body)
			var payload M
			_ = json.Unmarshal(raw, &payload)
			if details, ok := payload["transactionDetails"].([]any); ok && len(details) > 0 {
				pushCustomerID = str(object(details[0])["customerId"])
			}
			jsonResponse(w, 200, M{"code": 200, "data": M{"referenceOrderId": "REF-811-001"}})
		case r.URL.Path == "/adamantium/v2/payment/secure/inquiry/check-fee":
			seenCheckFeeV2 = true
			if len(r.TransferEncoding) == 1 && r.TransferEncoding[0] == "chunked" && r.ContentLength == -1 {
				seenChunkedV2 = true
			}
			jsonResponse(w, 200, M{"code": 200, "data": M{"referenceOrderId": "REF-811-001", "totalAmount": 20000}})
		case r.URL.Path == "/adamantium/v1/payment/secure/confirm-payment":
			confirmQuery = r.URL.RawQuery
			jsonResponse(w, 200, M{"code": 200, "data": M{"inquiryHash": "HASH-811-INQUIRY", "totalAmount": 20000}})
		case r.URL.Path == "/adamantium/v2/payment/secure/inquiry/process":
			seenProcessV2 = true
			// Top-level url fallback per 8.1.1 PaymentPage
			jsonResponse(w, 200, M{"code": 200, "url": plnBase + "/u/webview/payment-check/failed"})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			jsonResponse(w, 404, M{"code": 404})
		}
	})

	// Input is 11-digit meter_no, should map to 12-digit meter_id for push-order customerId.
	o, err := e.prepare(context.Background(), &Order{
		ID:       "order-811-meter-map-001",
		Username: "081234567890",
		Meter:    "14234567890",
		Amount:   20000,
		Method:   "ALLOWALLET",
	})
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}
	if o.Meter != "14234567890" {
		t.Fatalf("order.Meter mutated: %q", o.Meter)
	}
	if pushCustomerID != "537613702483" {
		t.Fatalf("push-order customerId = %q, want 537613702483", pushCustomerID)
	}
	if !seenCheckFeeV2 || !seenChunkedV2 {
		t.Fatalf("expected v2 check-fee with chunked framing: seen=%v chunked=%v", seenCheckFeeV2, seenChunkedV2)
	}
	if confirmQuery != "orderID=REF-811-001&latitude=null&longitude=null" {
		t.Fatalf("confirm query = %q", confirmQuery)
	}

	paid, payErr := e.pay(context.Background(), o.ID, 20000)
	if payErr == nil || paid.Status != "payment_setup_failed" {
		t.Fatalf("expected payment_setup_failed from top-level failed URL, got status=%v err=%v", paid.Status, payErr)
	}
	if !seenProcessV2 {
		t.Fatal("expected v2 inquiry/process")
	}

	// Verify blocking order recognizes meter_no <-> meter_id equivalence.
	_ = e.saveOrder(&Order{
		ID:       "order-unknown-blocker-01",
		Username: "081234567890",
		Meter:    "537613702483",
		Amount:   20000,
		Method:   "ALLOWALLET",
		Status:   "unknown",
		MeterData: M{
			"meter_id": "537613702483",
			"meter_no": "14234567890",
		},
	})
	if blocker, blockErr := e.prepare(context.Background(), &Order{
		ID:       "order-811-blocked-by-id-02",
		Username: "081234567890",
		Meter:    "14234567890",
		Amount:   20000,
		Method:   "ALLOWALLET",
	}); blockErr != errBlockedOrder || blocker == nil || blocker.ID != "order-unknown-blocker-01" {
		t.Fatalf("expected cross-identity block, got blocker=%v err=%v", blocker, blockErr)
	}

	// Verify /api/health exposes plnAppVersion and checkoutRevision.
	app := &App{engine: e, attempts: map[string]throttle{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/health", nil)
	app.handler().ServeHTTP(rec, req)
	var health M
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	if health["plnAppVersion"] != "8.1.4" || health["checkoutRevision"] != "811-customer-id" {
		t.Fatalf("unexpected /api/health: %v", health)
	}

	// Verify diagnostics do not leak customer meter numbers while recording mapping boolean.
	entries, _ := e.diagnostics.read("")
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "537613702483") || strings.Contains(string(raw), "14234567890") {
		t.Fatal("customer identifier leaked into diagnostics")
	}
	if !strings.Contains(string(raw), `"customerIdMapped":true`) {
		t.Fatal("expected customerIdMapped:true in diagnostics")
	}
}
