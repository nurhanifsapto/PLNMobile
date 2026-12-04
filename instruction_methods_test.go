package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestMethodKeysForCatalogueCodes(t *testing.T) {
	cases := map[string]string{"mandiri-va": "MANDIRI_VA", "BCA VA": "BCA_VA", "bni_va": "BNI_VA", "allo-wallet": "ALLOWALLET", "cimb-doku": "CIMB", "": ""}
	for code, want := range cases {
		if got := methodKeyForGateway(code); got != want {
			t.Fatalf("methodKeyForGateway(%q) = %q, want %q", code, got, want)
		}
	}
	if !validOrderMethod("MANDIRI_VA") || validOrderMethod("mandiri-va") || validOrderMethod("X") || !validOrderMethod("ALLOWALLET") {
		t.Fatal("method validation")
	}
	if orderGatewayCode(&Order{Method: "BCA_VA"}) != "bca-va" || orderGatewayCode(&Order{Method: "BCA_VA", GatewayCode: "BCA VA"}) != "BCA VA" || orderGatewayCode(&Order{Method: "ALLOWALLET"}) != "allo-wallet" {
		t.Fatal("gateway code resolution")
	}
	if methodFlow("MANDIRI_VA") != "instruction" || methodFlow("CIMB") != "instruction" || methodFlow("ALLOWALLET") != "wallet" || methodFlow("BILPAY") != "checkout" {
		t.Fatal("method flow")
	}
	if normalizeGatewayCode("BCA VA") != "bca-va" || normalizeGatewayCode("ALLO_WALLET") != "allo-wallet" {
		t.Fatal("code normalisation")
	}
}

type instructionCounters struct {
	prepareCounters
	process  int32
	mu       sync.Mutex
	feeCodes []string
}

func instructionTransport(t *testing.T, c *instructionCounters, catalogue M) roundTripFunc {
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
			res = catalogue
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
			var body M
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			c.mu.Lock()
			c.feeCodes = append(c.feeCodes, str(body["paymentMethodCode"]))
			c.mu.Unlock()
			res = M{"data": M{"referenceOrderId": "ref-" + tok, "totalAmount": 7500, "paymentMethods": M{"code": str(body["paymentMethodCode"]), "totalAmount": 7500}}}
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			c.confirm.Add(1)
			res = M{"data": M{"inquiryHash": "hash-" + tok + "-INQUIRY", "totalAmount": 7500, "paymentMethods": M{"billKey": "8875512345678901", "totalAmount": 7500, "expiration": "2026-12-04 15:00:00", "psp_id": "MANDIRI-VA"}}}
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			c.process++
			res = M{"data": M{"url": "https://connect-gateway.pln.co.id/u/webview/payment-instruction/ref-" + tok}}
		default:
			t.Fatalf("unexpected request %s (%s)", r.URL.Path, tok)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
	}
}

func TestCatalogueOnlyMethodQuotesAndAwaitsBankTransfer(t *testing.T) {
	e, accA, _ := setupTwoAccountsEngine(t)
	var c instructionCounters
	e.http.Transport = instructionTransport(t, &c, gatewayCatalogueFixture(true, true, 0, ""))
	o, err := e.integrationExecuteOrder(context.Background(), "va-01", accA, "123456789012", 5000, "MANDIRI_VA", false)
	if err != nil || o == nil || o.Status != "quoted" {
		t.Fatalf("expected quote, got order=%+v err=%v", o, err)
	}
	if o.GatewayCode != "mandiri-va" || o.MethodName != "Mandiri VA" || o.PaymentGuidance == nil {
		t.Fatalf("catalogue details missing on order: code=%q name=%q guidance=%v", o.GatewayCode, o.MethodName, o.PaymentGuidance)
	}
	if o.VA != "8875512345678901" || o.VAExpires != "2026-12-04 15:00:00" || o.Fee != 2500 || o.Total != 7500 {
		t.Fatalf("virtual account quote: %+v", o)
	}
	if len(c.feeCodes) != 1 || c.feeCodes[0] != "mandiri-va" {
		t.Fatalf("check-fee must carry PLN's own code, got %v", c.feeCodes)
	}

	paid, err := e.pay(context.Background(), o.ID, 7500)
	if err != nil || paid.Status != "awaiting_payment" || paid.PaymentURL == "" || c.process != 1 {
		t.Fatalf("expected awaiting_payment with provider page, got order=%+v err=%v process=%d", paid, err, c.process)
	}
	if !strings.Contains(paid.Message, "virtual account") {
		t.Fatalf("instruction message missing: %q", paid.Message)
	}
	view := integrationOrderResponse(e.orderView(paid))
	if view["method"] != "MANDIRI_VA" || view["methodName"] != "Mandiri VA" || view["va"] != "8875512345678901" || view["vaExpires"] != "2026-12-04 15:00:00" || view["paymentGuidance"] == nil {
		t.Fatalf("H2H view must expose the instruction details: %v", view)
	}
}

func TestCatalogueOnlyMethodNeedsPLNToOfferIt(t *testing.T) {
	e, accA, _ := setupTwoAccountsEngine(t)
	var c instructionCounters
	catalogue := M{"code": 200, "data": []M{{"code": "EWALLET", "paymentMethods": []M{{"code": "allo-wallet", "name": "Allo Wallet", "isActive": true, "isLinked": true, "fee": 0}}}}}
	e.http.Transport = instructionTransport(t, &c, catalogue)
	o, err := e.integrationExecuteOrder(context.Background(), "va-02", accA, "123456789012", 5000, "BCA_VA", false)
	if failureCode(err, o) != "PAYMENT_METHOD_UNAVAILABLE" || c.push.Load() != 0 {
		t.Fatalf("expected PAYMENT_METHOD_UNAVAILABLE before push-order, got order=%+v err=%v push=%d", o, err, c.push.Load())
	}
	// Dynamic keys never reach PLN with an invented code when the catalogue is down.
	e.http.Transport = instructionTransport(t, &c, nil)
	e.gatewayCache = nil
	o, err = e.integrationExecuteOrder(context.Background(), "va-03", accA, "123456789012", 5000, "BCA_VA", false)
	if err == nil || c.push.Load() != 0 {
		t.Fatalf("catalogue outage must stop a dynamic method before push-order: order=%+v err=%v", o, err)
	}
}
