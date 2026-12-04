package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPLNFiveThousandNominalCanBeQuoted(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "meter_id": "123456789012", "is_splu": false}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 5000, "kwh": 3.2, "isOnlySplu": false}, {"denom": 20000, "kwh": 12.9}}})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "TES", "phone": "081234567890", "email": "demo@example.invalid"}})
		case strings.HasSuffix(r.URL.Path, "push-order"):
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference"}})
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference", "totalAmount": 5000}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "test-INQUIRY", "totalAmount": 5000}})
		default:
			t.Errorf("unexpected upstream path: %s", r.URL.Path)
		}
	})
	if amount, err := integrationProductAmount("PLN_5000"); err != nil || amount != 5000 {
		t.Fatalf("product code 5000 rejected: %d, %v", amount, err)
	}
	if _, err := integrationProductAmount("PLN_4000"); err == nil {
		t.Fatal("unsupported amount below 5000 accepted")
	}
	o, err := e.prepare(context.Background(), &Order{ID: "minimum-quote-0001", Username: "081234567890", Meter: "123456789012", Amount: 5000, Method: "ALLOWALLET"})
	if err != nil || o.Status != "quoted" || o.Total != 5000 {
		t.Fatalf("PLN-listed Rp5.000 quote failed: %v, %v", o, err)
	}
}
