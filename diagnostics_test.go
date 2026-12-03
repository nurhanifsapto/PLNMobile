package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPaymentDiagnosticsRedactsSecretsAndPreservesFailureEvidence(t *testing.T) {
	e := testEngine(t)
	order := &Order{ID: "diagnostic-order-0001", TransactionNo: "TRX-DIAG-1", Username: "081234567890", Meter: "123456789012", Method: "ALLOWALLET", Status: "processing", PaymentStage: "pln_process"}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		jsonResponse(w, 200, M{"code": 200, "message": "nonce secret-short PIN 123456", "data": M{"url": plnBase + "/u/webview/payment-check/failed", "inquiryHash": "private-hash", "nonceCode": "secret-short", "customer": "PRIVATE CUSTOMER", "accessToken": "private.access.token", "totalAmount": 20000}})
	}))
	defer server.Close()
	req, _ := http.NewRequestWithContext(e.traceOrder(context.Background(), order), "POST", server.URL+"/inquiry/process?token=private-query", bytes.NewBufferString(`{"pin":"123456","meter":"123456789012"}`))
	req.Header.Set("Authorization", "Bearer private-access")
	if _, err := doJSON(e.http, req); err != nil {
		t.Fatal(err)
	}
	entries, logErr := e.diagnostics.read(order.TransactionNo)
	if calls != 1 || logErr != "" || len(entries) != 2 {
		t.Fatalf("calls=%d entries=%v error=%s", calls, entries, logErr)
	}
	last := entries[1]
	if num(last["httpStatus"]) != 200 || last["paymentTarget"] != "pln_failed" || last["endpoint"] != "inquiry/process" || last["error"] != false {
		t.Fatalf("failure evidence lost: %v", last)
	}
	raw, err := os.ReadFile(e.diagnostics.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"123456", "private-hash", "secret-short", "PRIVATE CUSTOMER", "private.access.token", "private-query", "private-access", order.Username, order.Meter} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("diagnostics leaked %s", secret)
		}
	}
	// Log failures must not change the HTTP result or cause payment replay.
	e.diagnostics.path = t.TempDir()
	if _, err := doJSON(e.http, req); err != nil || calls != 2 {
		t.Fatalf("logging affected payment: %v calls=%d", err, calls)
	}
}

func TestDiagnosticsRotationAuthAndRetryCorrelation(t *testing.T) {
	e := testEngine(t)
	if err := os.WriteFile(e.diagnostics.path, bytes.Repeat([]byte(" "), diagnosticMaxBytes), 0600); err != nil {
		t.Fatal(err)
	}
	root := &Order{ID: "diagnostic-root-001", TransactionNo: "TRX-DIAG-2", Status: "closed", Created: now()}
	child := &Order{ID: "diagnostic-child-01", TransactionNo: root.TransactionNo, RetryOf: root.ID, Status: "quoted", Created: now(), Expires: now() + 60000}
	root.RetryOrderID = child.ID
	if err := e.store.update(func(s *State) error {
		s.Orders[root.ID] = &SavedOrder{Order: *root}
		s.Orders[child.ID] = &SavedOrder{Order: *child}
		s.Sessions[digest("diagnostic-session")] = Session{Expires: now() + 14*86400000}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.diagnostic(child, "order_received", nil)
	if _, err := os.Stat(e.diagnostics.path + ".1"); err != nil {
		t.Fatal("log did not rotate", err)
	}
	// Replace the oversized synthetic archive with one valid older event.
	if err := os.WriteFile(e.diagnostics.path+".1", []byte(`{"at":1,"transactionNo":"TRX-DIAG-2","event":"order_received"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app := &App{engine: e, attempts: map[string]throttle{}}
	for _, authenticated := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/api/diagnostics?order="+root.ID, nil)
		if authenticated {
			req.AddCookie(&http.Cookie{Name: "pln_session", Value: "diagnostic-session"})
		}
		w := httptest.NewRecorder()
		app.handler().ServeHTTP(w, req)
		if !authenticated {
			if w.Code != 401 {
				t.Fatal("diagnostic endpoint is public")
			}
			continue
		}
		var report M
		if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || len(report["events"].([]any)) != 2 || len(report["orders"].([]any)) != 1 {
			t.Fatalf("retry correlation: %d %v", w.Code, report)
		}
	}
}
