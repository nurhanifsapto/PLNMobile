package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIntegrationLimitAndDenominationFailureCodes(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	remaining := 0.0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "meter_id": "123456789012"}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"kwhMax": 200, "kwhSisa": remaining, "data": []M{}})
		default:
			t.Errorf("unexpected upstream call: %s", r.URL.Path)
		}
	})
	settings, err := e.saveIntegrationSettings(true, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	key, secret := str(settings["apiKey"]), str(settings["secret"])
	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(path, body string) (int, M) {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-Gerbang-Timestamp", ts)
		r.Header.Set("X-Gerbang-Signature", integrationSignature(secret, ts, method, r.URL.RequestURI(), []byte(body)))
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		var result M
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return w.Code, result
	}
	makeOrder := func(ref string) (int, M) {
		return call("/integrations/v1/orders", `{"ref_id":"`+ref+`","username":"081234567890","meter":"123456789012","amount":20000,"method":"ALLOWALLET"}`)
	}
	if status, response := makeOrder("limit-case-001"); status != 400 || response["errorCode"] != "PURCHASE_LIMIT_EXCEEDED" || object(response["data"])["errorCode"] != "PURCHASE_LIMIT_EXCEEDED" {
		t.Fatalf("limit error: %d %v", status, response)
	}
	if status, response := call("/integrations/v1/orders/limit-case-001", ""); status != 200 || object(response["data"])["errorCode"] != "PURCHASE_LIMIT_EXCEEDED" {
		t.Fatalf("persisted limit code: %d %v", status, response)
	}
	remaining = 0.5
	if status, response := makeOrder("denom-case-001"); status != 400 || response["errorCode"] != "DENOMINATION_UNAVAILABLE" {
		t.Fatalf("denomination error: %d %v", status, response)
	}
	if status, response := call("/integrations/v1/error-codes", ""); status != 200 || len(response["data"].([]any)) == 0 {
		t.Fatalf("error code catalog: %d %v", status, response)
	}
}

func TestFailureResponsePreservesPLNCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 422, M{"code": 82490424, "message": "request ditolak"})
	}))
	defer upstream.Close()
	request, err := http.NewRequest(http.MethodGet, upstream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = doJSON(upstream.Client(), request)
	if err == nil {
		t.Fatal("rejected upstream response accepted")
	}
	response := failureResponse(err, nil)
	if response["errorCode"] != "UPSTREAM_REJECTED" || response["upstreamCode"] != 82490424 || response["upstreamHttpStatus"] != 422 || response["upstreamSource"] != "PLN" {
		t.Fatalf("upstream metadata lost: %v", response)
	}
}
