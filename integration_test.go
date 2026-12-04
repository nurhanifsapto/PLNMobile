package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntegrationSignedOrderIdempotencyAndPaymentGate(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil }); err != nil {
		t.Fatal(err)
	}
	var pushes atomic.Int32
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
		case strings.Contains(r.URL.Path, "/balance/linkedgateway"):
			jsonResponse(w, 200, M{"data": M{"isBinded": true, "amount": 75000, "balanceType": "CASH"}})
		case strings.HasSuffix(r.URL.Path, "push-order"):
			pushes.Add(1)
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference"}})
		case strings.HasSuffix(r.URL.Path, "check-fee"):
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "test-reference", "totalAmount": 20000}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "test-INQUIRY", "totalAmount": 20000}})
		default:
			t.Errorf("unexpected upstream request: %s", r.URL.Path)
		}
	})
	settings, err := e.saveIntegrationSettings(true, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)
	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(method, path, body, signature string) (int, M) {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+key)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("X-Gerbang-Timestamp", ts)
		if signature == "" {
			signature = integrationSignature(secret, ts, method, r.URL.RequestURI(), []byte(body))
		}
		r.Header.Set("X-Gerbang-Signature", signature)
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		var result M
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return w.Code, result
	}
	if status, _ := call("GET", "/integrations/v1/products", "", "sha256=wrong"); status != 401 {
		t.Fatal("invalid signature accepted")
	}
	if status, response := call("GET", "/integrations/v1/products", "", ""); status != 200 || object(response["data"].([]any)[0])["codeFormat"] != "PLN_<NOMINAL_RUPIAH>" {
		t.Fatal("product catalog or valid signature rejected")
	}
	if status, response := call("POST", "/integrations/v1/balance", `{"username":"081234567890","method":"ALLOWALLET"}`, ""); status != 200 || num(object(response["data"])["amount"]) != 75000 {
		t.Fatalf("wallet balance: %d %v", status, response)
	}
	if status, response := call("POST", "/integrations/v1/check", `{"username":"081234567890","meter":"123456789012"}`, ""); status != 200 || object(response["data"])["group"] != "PRABAYAR" || object(object(response["data"])["purchaseQuota"])["denominations"].([]any)[0].(map[string]any)["code"] != "PLN_20000" {
		t.Fatalf("meter product code: %d %v", status, response)
	}
	body := `{"ref_id":"web-order-001","username":"081234567890","meter":"123456789012","amount":20000,"product_code":"PLN_20000","method":"ALLOWALLET"}`
	status, response := call("POST", "/integrations/v1/orders", body, "")
	if status != 200 {
		t.Fatalf("create order: %d %v", status, response)
	}
	first := object(response["data"])
	if !strings.HasPrefix(str(first["transactionNo"]), "TRX-") || first["refId"] != "web-order-001" || first["status"] != "quoted" || first["productCode"] != "PLN_20000" {
		t.Fatalf("order response incomplete: %v", first)
	}
	status, response = call("POST", "/integrations/v1/orders", strings.Replace(body, `"amount":20000,`, "", 1), "")
	if status != 200 || object(response["data"])["id"] != first["id"] || pushes.Load() != 1 {
		t.Fatal("ref_id replay created another quote")
	}
	status, _ = call("POST", "/integrations/v1/orders", strings.Replace(body, `"amount":20000`, `"amount":50000`, 1), "")
	if status != 400 {
		t.Fatal("mismatched product_code and amount accepted")
	}
	status, _ = call("POST", "/integrations/v1/orders", strings.ReplaceAll(strings.Replace(body, `"amount":20000`, `"amount":50000`, 1), `PLN_20000`, `PLN_50000`), "")
	if status != 409 {
		t.Fatal("ref_id with different parameters accepted")
	}
	status, response = call("GET", "/integrations/v1/orders/web-order-001", "", "")
	if status != 200 || object(response["data"])["transactionNo"] != first["transactionNo"] {
		t.Fatal("order status by ref_id failed")
	}
	status, response = call("GET", "/integrations/v1/orders", "", "")
	list, ok := response["data"].([]any)
	if status != 200 || !ok || len(list) != 1 || object(list[0])["refId"] != "web-order-001" {
		t.Fatalf("order list: %d %v", status, response)
	}
	status, _ = call("POST", "/integrations/v1/orders/web-order-001/pay", `{"total":20000}`, "")
	if status != 403 || pushes.Load() != 1 {
		t.Fatal("payment gate did not block API debit")
	}
}

func TestIntegrationPostpaidGroupAndReadOnlyCheck(t *testing.T) {
	e := testEngine(t)
	var billingCalls atomic.Int32
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/meter/accounts":
			jsonResponse(w, 200, M{"data": []M{{"id": 42, "number": "123456789012", "meter_type": "postpaid", "name": "PELANGGAN CONTOH", "meter_no": "987654321012"}, {"id": 43, "number": "111111111111", "meter_type": "prepaid"}}})
		case strings.HasSuffix(r.URL.Path, "/42/billing"):
			billingCalls.Add(1)
			jsonResponse(w, 200, M{"data": M{"is_postpaid": true, "billing_data": []M{{"billing_date_for_human": "September 2026", "total": 125000, "kwh": 123}}}})
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
		}
	})
	settings, err := e.saveIntegrationSettings(true, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)
	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(path, body string) (int, M) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-Gerbang-Timestamp", ts)
		r.Header.Set("X-Gerbang-Signature", integrationSignature(secret, ts, method, r.URL.RequestURI(), []byte(body)))
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		var response M
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return w.Code, response
	}
	status, response := call("/integrations/v1/products", "")
	products, ok := response["data"].([]any)
	if status != 200 || !ok || len(products) != 2 || object(products[0])["group"] != "PRABAYAR" || object(products[1])["group"] != "PASCABAYAR" || object(products[1])["orderSupported"] != false {
		t.Fatalf("product groups: %d %v", status, response)
	}
	denominations, ok := object(products[0])["denominations"].([]any)
	if !ok || len(denominations) < 4 || object(denominations[1])["code"] != "PLN_10000" || object(denominations[2])["code"] != "PLN_15000" || object(denominations[2])["requiresCheck"] != true {
		t.Fatalf("reference denominations missing: %v", object(products[0])["denominations"])
	}
	status, response = call("/integrations/v1/check-postpaid", `{"username":"081234567890","meter":"123456789012"}`)
	data := object(response["data"])
	if status != 200 || data["productCode"] != "PLN_POSTPAID" || num(data["billCount"]) != 1 || len(object(data["billing"])["billing_data"].([]any)) != 1 || billingCalls.Load() != 1 {
		t.Fatalf("postpaid check: %d %v", status, response)
	}
	status, _ = call("/integrations/v1/check-postpaid", `{"username":"081234567890","meter":"111111111111"}`)
	if status != 400 || billingCalls.Load() != 1 {
		t.Fatal("prepaid meter was accepted as postpaid")
	}
}
