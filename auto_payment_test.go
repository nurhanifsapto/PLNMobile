package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutoPayCreatedOrderClaimsOnceAndHonorsLimit(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	settings, err := e.saveIntegrationSettings(true, true, 10000000)
	if err != nil || settings["maxTotal"] != int64(10000000) {
		t.Fatalf("settings: %v %v", settings, err)
	}
	if _, err := e.setIntegrationAutoPay(true); err != nil {
		t.Fatal(err)
	}
	var processCalls atomic.Int32
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/adamantium/v2/payment/secure/inquiry/process" {
			t.Errorf("unexpected upstream request: %s", r.URL.Path)
			return
		}
		processCalls.Add(1)
		jsonResponse(w, 200, M{"data": M{"url": plnBase + "/u/webview/payment-check/failed"}})
	})
	order := &Order{ID: "auto-pay-order-001", ExternalRef: "web-auto-001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "quoted", Expires: now() + 60000, Hash: "fresh-INQUIRY", AutoPayOnCreate: true}
	if err := e.saveOrder(order); err != nil {
		t.Fatal(err)
	}
	first, err := e.autoPayCreatedOrder(context.Background(), order)
	if err == nil || first.Status != "payment_setup_failed" || !first.AutoPayAttempted || processCalls.Load() != 1 {
		t.Fatalf("initial auto payment: order=%+v err=%v process=%d", first, err, processCalls.Load())
	}
	second, err := e.autoPayCreatedOrder(context.Background(), order)
	if err != nil || second.ID != first.ID || processCalls.Load() != 1 {
		t.Fatalf("duplicate create replayed payment: order=%+v err=%v process=%d", second, err, processCalls.Load())
	}

	// A quote above the configured cap remains unpaid even when auto-pay is on.
	if _, err := e.saveIntegrationSettings(true, true, 10000); err != nil {
		t.Fatal(err)
	}
	large := &Order{ID: "auto-pay-order-002", ExternalRef: "web-auto-002", Username: "081234567890", Meter: "999999999999", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "quoted", Expires: now() + 60000, Hash: "another-INQUIRY", AutoPayOnCreate: true}
	if err := e.saveOrder(large); err != nil {
		t.Fatal(err)
	}
	unpaid, err := e.autoPayCreatedOrder(context.Background(), large)
	if err != nil || unpaid.Status != "quoted" || unpaid.AutoPayAttempted || processCalls.Load() != 1 {
		t.Fatalf("cap ignored: order=%+v err=%v process=%d", unpaid, err, processCalls.Load())
	}
}

func TestH2HCreateAutoPaysOncePerReference(t *testing.T) {
	for _, method := range []string{"ALLOWALLET", "ALLOPAYLATER"} {
		t.Run(method, func(t *testing.T) { testH2HCreateAutoPaysOncePerReference(t, method) })
	}
}

func TestH2HLegacyRequestsUseConfiguredPayLater(t *testing.T) {
	for _, method := range []string{"ALLOWALLET", ""} {
		t.Run("requested_"+method, func(t *testing.T) { testH2HCreateAutoPaysOncePerReference(t, method, true) })
	}
}

func testH2HCreateAutoPaysOncePerReference(t *testing.T, method string, forcePayLater ...bool) {
	e := testEngine(t)
	override := len(forcePayLater) > 0 && forcePayLater[0]
	if override {
		if _, err := e.setIntegrationAlloPayLater(true); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var pushes, processCalls atomic.Int32
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "name": "PELANGGAN TES", "meter_id": "123456789012", "meter_no": "987654321012", "energy_type": "R1T", "energy": 2200, "is_subsidized": false}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000, "kwh": 12.9}}})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "TES", "phone": "081234567890", "email": "demo@example.invalid"}})
		case strings.HasSuffix(r.URL.Path, "push-order"):
			pushes.Add(1)
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference"}})
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			var input M
			_ = json.NewDecoder(r.Body).Decode(&input)
			want := "allo-wallet"
			if method == "ALLOPAYLATER" || override {
				want = "allo-paylater"
			}
			if input["paymentMethodCode"] != want {
				t.Errorf("gateway = %v, want %s", input["paymentMethodCode"], want)
			}
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference", "totalAmount": 20000}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "test-INQUIRY", "totalAmount": 20000}})
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			processCalls.Add(1)
			jsonResponse(w, 200, M{"data": M{"url": plnBase + "/u/webview/payment-check/failed"}})
		default:
			t.Errorf("unexpected upstream request: %s", r.URL.Path)
		}
	})
	settings, err := e.saveIntegrationSettings(true, true, 10000000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.setIntegrationAutoPay(true); err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)
	app := &App{engine: e, attempts: map[string]throttle{}}
	body := `{"ref_id":"web-auto-001","username":"081234567890","meter":"123456789012","amount":20000,"method":"ALLOWALLET"}`
	call := func() (int, M) {
		t.Helper()
		r := httptest.NewRequest("POST", "/integrations/v1/orders", bytes.NewBufferString(body))
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-Gerbang-Timestamp", ts)
		r.Header.Set("X-Gerbang-Signature", integrationSignature(secret, ts, "POST", r.URL.RequestURI(), []byte(body)))
		w := httptest.NewRecorder()
		app.handler().ServeHTTP(w, r)
		var response M
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return w.Code, response
	}
	body = strings.Replace(body, "ALLOWALLET", method, 1)
	status, response := call()
	first := object(response["data"])
	if override {
		if first["method"] != "ALLOPAYLATER" || first["methodOverridden"] != true || first["requestedMethod"] != method {
			t.Fatalf("override not applied: %v", first)
		}
		persisted, err := openStore(e.store.path)
		if err != nil || !persisted.read().Integration.ForceAlloPayLater {
			t.Fatal("override setting not durable")
		}
		// Changing policy must not rewrite/replay a previously created order.
		if _, err := e.setIntegrationAlloPayLater(false); err != nil {
			t.Fatal(err)
		}
	}
	if status != 400 || first["status"] != "failed" || first["autoPayAttempted"] != true || pushes.Load() != 1 || processCalls.Load() != 1 {
		t.Fatalf("auto payment did not run once: status=%d data=%v pushes=%d process=%d", status, first, pushes.Load(), processCalls.Load())
	}
	status, response = call()
	second := object(response["data"])
	if status != 200 || second["id"] != first["id"] || second["status"] != "failed" || pushes.Load() != 1 || processCalls.Load() != 1 {
		t.Fatalf("duplicate ref started another payment: status=%d data=%v pushes=%d process=%d", status, second, pushes.Load(), processCalls.Load())
	}
	entries, logErr := e.diagnostics.read(str(first["transactionNo"]))
	received, automatic, failed, duplicate := false, false, false, false
	for _, entry := range entries {
		received = received || entry["event"] == "order_received"
		automatic = automatic || entry["event"] == "auto_pay_started"
		failed = failed || (entry["event"] == "http_end" && entry["endpoint"] == "inquiry/process" && entry["paymentTarget"] == "pln_failed")
		duplicate = duplicate || entry["event"] == "h2h_repeated"
	}
	if logErr != "" || !received || !automatic || !failed || !duplicate {
		t.Fatalf("incomplete H2H diagnostic trace: %v %s", entries, logErr)
	}
}
