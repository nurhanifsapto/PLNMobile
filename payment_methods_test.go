package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func gatewayCatalogueFixture(active, linked bool, fee int64, description string) M {
	return M{"code": 200, "data": []M{
		{"code": "EWALLET", "name": "E-Wallet", "sort": 1, "paymentMethods": []M{
			{"code": "allo-wallet", "name": "Allo Wallet", "isActive": active, "isLinked": linked, "fee": fee, "description": description, "pspId": "ALLO-WALLET"},
			{"code": "allo-paylater", "name": "Allo PayLater", "isActive": true, "isLinked": true, "fee": 0},
		}},
		{"code": "BANK", "name": "Bank", "sort": 2, "paymentMethods": []M{
			{"code": "cimb-doku", "name": "CIMB", "isActive": true, "isLinked": false, "fee": "2500.00"},
			{"code": "mandiri-va", "name": "Mandiri VA", "isActive": true, "fee": 2500, "paymentGuidance": []M{{"title": "Transfer Melalui ATM", "steps": []string{"Pilih <b>Bayar/Beli</b>", "Input kode institusi <b>88755</b>"}}}},
		}},
	}}
}

func TestGatewayMethodsParsesCatalogue(t *testing.T) {
	var decoded M
	if err := json.Unmarshal(marshal(gatewayCatalogueFixture(false, true, 1750, "Minimum transaksi Rp10.000")), &decoded); err != nil {
		t.Fatal(err)
	}
	list := gatewayMethods(decoded)
	if len(list) != 4 {
		t.Fatalf("expected 4 methods, got %+v", list)
	}
	if va := list[3]; va.Code != "mandiri-va" || va.Raw != "mandiri-va" || va.Guidance == nil || va.Fee != 2500 {
		t.Fatalf("mandiri entry: %+v", va)
	}
	allo := list[0]
	if allo.Code != "allo-wallet" || !allo.ActiveKnown || allo.Active || !allo.FeeKnown || allo.Fee != 1750 || allo.Description != "Minimum transaksi Rp10.000" {
		t.Fatalf("allo entry: %+v", allo)
	}
	if cimb := list[2]; cimb.Fee != 2500 || !cimb.LinkedKnown || cimb.Linked {
		t.Fatalf("cimb entry: %+v", cimb)
	}
	if methodForGatewayCode("ALLO_WALLET") != "ALLOWALLET" || gatewayCodeFor("CIMB") != "cimb-doku" {
		t.Fatal("code mapping")
	}
	var v3 M
	if err := json.Unmarshal([]byte(`{"data":{"gateways":[{"code":"ALLO-WALLET","is_clickable":false,"admin_fee":"1750","description":"nonaktif"}]}}`), &v3); err != nil {
		t.Fatal(err)
	}
	if l := gatewayMethods(v3); len(l) != 1 || l[0].Code != "allo-wallet" || l[0].Active || !l[0].ActiveKnown || l[0].Fee != 1750 {
		t.Fatalf("v3 parse: %+v", l)
	}
	// A linked, active wallet with a fee is usable; the fee only informs the quote.
	if err := paymentMethodFailure("ALLOWALLET", &gatewayMethod{Code: "allo-wallet", Active: true, ActiveKnown: true, Linked: true, LinkedKnown: true, Fee: 1750, FeeKnown: true}); err != nil {
		t.Fatalf("usable method rejected: %v", err)
	}
	// A bank method is never "linked"; that must not block it while it is active.
	if err := paymentMethodFailure("CIMB", &gatewayMethod{Code: "cimb-doku", Active: true, ActiveKnown: true, Linked: false, LinkedKnown: true}); err != nil {
		t.Fatalf("active bank method rejected: %v", err)
	}
}

type prepareCounters struct{ checks, catalogue, push, fee, confirm atomic.Int32 }

func prepareTransport(t *testing.T, c *prepareCounters, catalogueFor func(tok string) (int, M), feeMethodCode string) roundTripFunc {
	t.Helper()
	return func(r *http.Request) (*http.Response, error) {
		tok := r.Header.Get("x-plnmobile-token")
		status := 200
		var res M
		switch {
		case strings.Contains(r.URL.Path, "/balance/linkedgateway"):
			res = M{"data": M{"isBinded": true, "amount": 100000, "balanceType": "CASH"}}
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			c.catalogue.Add(1)
			status, res = catalogueFor(tok)
			if res == nil {
				res = M{"message": "catalogue down"}
			}
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			c.checks.Add(1)
			res = M{"data": M{"type": "prepaid", "name": "PELANGGAN TEST", "meter_id": "123456789012", "meter_no": "987654321012"}}
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			res = M{"data": []M{{"denom": 5000, "kwh": 3.2}}, "kwhMax": 1000, "kwhSisa": 500, "kwhPakai": 500}
		case strings.HasSuffix(r.URL.Path, "/me"):
			res = M{"data": M{"name": "USER", "phone": tok, "email": "u@example.invalid"}}
		case strings.HasSuffix(r.URL.Path, "push-order"):
			c.push.Add(1)
			res = M{"data": M{"referenceOrderId": "ref-" + tok}}
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			c.fee.Add(1)
			res = M{"data": M{"referenceOrderId": "ref-" + tok, "totalAmount": 6750, "paymentMethods": M{"code": feeMethodCode, "totalAmount": 6750}}}
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			c.confirm.Add(1)
			res = M{"data": M{"inquiryHash": "hash-" + tok + "-INQUIRY", "totalAmount": 6750}}
		default:
			t.Fatalf("unexpected request %s (%s)", r.URL.Path, tok)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
	}
}

func TestPrepareStopsWhenPLNDisablesMethod(t *testing.T) {
	e, _, _ := setupTwoAccountsEngine(t)
	if _, err := e.setPaymentAccount("", true); err != nil {
		t.Fatal(err)
	}
	var c prepareCounters
	e.http.Transport = prepareTransport(t, &c, func(string) (int, M) {
		return 200, gatewayCatalogueFixture(false, true, 1750, "Minimum transaksi Rp10.000")
	}, "allo-wallet")
	o, err := e.integrationExecuteOrder(context.Background(), "method-off-01", "", "123456789012", 5000, "ALLOWALLET", false)
	if failureCode(err, o) != "PAYMENT_METHOD_UNAVAILABLE" {
		t.Fatalf("expected PAYMENT_METHOD_UNAVAILABLE, got order=%+v err=%v", o, err)
	}
	if !strings.Contains(err.Error(), "Minimum transaksi Rp10.000") {
		t.Fatalf("PLN reason missing from %v", err)
	}
	if c.push.Load() != 0 {
		t.Fatal("push-order must not run for a method PLN disabled")
	}
	if c.checks.Load() != 1 {
		t.Fatalf("a disabled method is the same on every account; meter checks=%d", c.checks.Load())
	}
	if n := len(e.store.read().Orders); n != 1 {
		t.Fatalf("expected one record, got %d", n)
	}
}

func TestPrepareFailsOverWhenWalletNotLinkedOnAccount(t *testing.T) {
	e, _, accB := setupTwoAccountsEngine(t)
	if _, err := e.setPaymentAccount("", true); err != nil {
		t.Fatal(err)
	}
	var c prepareCounters
	e.http.Transport = prepareTransport(t, &c, func(tok string) (int, M) {
		return 200, gatewayCatalogueFixture(true, tok != "token-A", 0, "")
	}, "allo-wallet")
	o, err := e.integrationExecuteOrder(context.Background(), "not-linked-01", "", "123456789012", 5000, "ALLOWALLET", false)
	if err != nil || o == nil || o.Status != "quoted" || o.Username != accB {
		t.Fatalf("expected quote on %s, got order=%+v err=%v", accB, o, err)
	}
	if c.push.Load() != 1 || c.checks.Load() != 2 {
		t.Fatalf("expected one push after trying both accounts, push=%d checks=%d", c.push.Load(), c.checks.Load())
	}
	if o.Fee != 1750 || o.Total != 6750 {
		t.Fatalf("quote must carry PLN's fee: %+v", o)
	}
}

func TestPrepareContinuesWhenCatalogueUnreadable(t *testing.T) {
	e, accA, _ := setupTwoAccountsEngine(t)
	var c prepareCounters
	e.http.Transport = prepareTransport(t, &c, func(string) (int, M) { return 500, nil }, "allo-wallet")
	o, err := e.integrationExecuteOrder(context.Background(), "catalogue-down-01", accA, "123456789012", 5000, "ALLOWALLET", false)
	if err != nil || o == nil || o.Status != "quoted" {
		t.Fatalf("catalogue outage must not block the quote: order=%+v err=%v", o, err)
	}
	if c.catalogue.Load() == 0 || c.push.Load() != 1 {
		t.Fatalf("catalogue=%d push=%d", c.catalogue.Load(), c.push.Load())
	}
}

func TestCheckFeeMethodMismatchStopsQuote(t *testing.T) {
	e, _, _ := setupTwoAccountsEngine(t)
	if _, err := e.setPaymentAccount("", true); err != nil {
		t.Fatal(err)
	}
	var c prepareCounters
	e.http.Transport = prepareTransport(t, &c, func(string) (int, M) {
		return 200, gatewayCatalogueFixture(true, true, 0, "")
	}, "cimb-doku")
	o, err := e.integrationExecuteOrder(context.Background(), "mismatch-01", "", "123456789012", 5000, "ALLOWALLET", false)
	if failureCode(err, o) != "PAYMENT_METHOD_MISMATCH" {
		t.Fatalf("expected PAYMENT_METHOD_MISMATCH, got order=%+v err=%v", o, err)
	}
	if c.confirm.Load() != 0 {
		t.Fatal("confirm-payment must not run after a method mismatch")
	}
	if c.checks.Load() != 1 {
		t.Fatalf("mismatch is not an account matter; meter checks=%d", c.checks.Load())
	}
}

func TestCheckReportsPaymentMethods(t *testing.T) {
	e, accA, _ := setupTwoAccountsEngine(t)
	settings, err := e.saveIntegrationSettings(true, true, 1000000)
	if err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)
	var c prepareCounters
	e.http.Transport = prepareTransport(t, &c, func(string) (int, M) {
		return 200, gatewayCatalogueFixture(false, true, 1750, "Minimum transaksi Rp10.000")
	}, "allo-wallet")

	a := &App{engine: e, attempts: map[string]throttle{}}
	body := `{"username":"` + accA + `","meter":"123456789012"}`
	r := httptest.NewRequest("POST", "/integrations/v1/check", bytes.NewBufferString(body))
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Gerbang-Timestamp", ts)
	r.Header.Set("X-Gerbang-Signature", integrationSignature(secret, ts, "POST", r.URL.RequestURI(), []byte(body)))
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	var out M
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 {
		t.Fatalf("check failed: %d %v", w.Code, out)
	}
	list, _ := object(out["data"])["paymentMethods"].([]any)
	var allo M
	for _, item := range list {
		if m := object(item); m["method"] == "ALLOWALLET" {
			allo = m
		}
	}
	if allo == nil || allo["active"] != false || num(allo["fee"]) != 1750 || allo["description"] != "Minimum transaksi Rp10.000" {
		t.Fatalf("paymentMethods missing Allo Wallet detail: %v", list)
	}

	// Dashboard route shares the catalogue and its cache.
	dash, err := e.paymentMethods(context.Background(), accA)
	if err != nil || len(dash["methods"].([]M)) != 4 {
		t.Fatalf("dashboard catalogue: %v %v", dash, err)
	}
	if c.catalogue.Load() != 1 {
		t.Fatalf("catalogue must be cached per account, requests=%d", c.catalogue.Load())
	}
}
