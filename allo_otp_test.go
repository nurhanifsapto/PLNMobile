package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAlloOTPContinuation(t *testing.T) {
	for _, scenario := range []string{"success", "wrong_then_correct", "send_first", "resend", "timeout", "expired", "locked", "send_limit", "send_timeout", "late_token"} {
		t.Run(scenario, func(t *testing.T) {
			e := testEngine(t)
			installTestAlloKey(t, e)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			o := &Order{ID: "allo-otp-test-0001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOPAYLATER", Hash: "test-INQUIRY", Status: "quoted", Expires: now() + 60000}
			if err := e.saveOrder(o); err != nil {
				t.Fatal(err)
			}
			processes, debits, verifies, sends := 0, 0, 0, 0
			historyReady := false
			expectedNonce := "nonce-private-initial"
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body M
				if r.Body != nil {
					_ = json.NewDecoder(r.Body).Decode(&body)
				}
				code := 200
				var response M
				switch {
				case strings.HasSuffix(r.URL.Path, "inquiry/process"):
					processes++
					response = M{"data": M{"url": "https://ipg.allobank.co.id/#/pay?originReferenceNo=origin&originalPartnerReferenceNo=partner&orderNo=order&nonceCode=first"}}
				case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
					response = M{"code": "0", "data": M{"nonceCode": "pay-nonce", "nonceCodeForCalculation": "calculation", "transactionAmount": "20000.00", "isPaylaterEnabled": "Y", "isActivePaylater": "Y", "isOverDue": "N", "availableAmount": "100000"}}
				case strings.HasSuffix(r.URL.Path, "paylater-repayment-plan"):
					response = M{"data": M{"calculationResultList": []M{{"loanTerms": "1", "feeRatio": "0.03", "paymentDueDate": "20261030", "firstPaymentDueDate": "20261030", "repaymentAmount": "20600"}}}}
				case strings.HasSuffix(r.URL.Path, "payment-h5"):
					debits++
					challengeCode := "82491214"
					if scenario == "send_first" {
						challengeCode = "82491210"
					}
					response = M{"code": challengeCode, "data": M{"chargeToken": "charge-private", "nonceCode": expectedNonce, "originReferenceNo": "origin", "partnerReferenceNo": "partner", "orderNo": "order"}}
				case strings.HasSuffix(r.URL.Path, "payment-generate"), strings.HasSuffix(r.URL.Path, "payment-verification"):
					if body["referenceNo"] != "origin" || body["partnerReferenceNo"] != "partner" || body["orderNo"] != "order" || body["chargeToken"] != "charge-private" || body["nonceCode"] != expectedNonce {
						t.Errorf("incorrect OTP context: %v", body)
					}
					persisted, err := openStore(e.store.path)
					if err != nil || persisted.read().Orders[o.ID].Status != "processing" || persisted.read().Orders[o.ID].AlloOTP != nil {
						t.Fatal("OTP boundary not durable")
					}
					if strings.HasSuffix(r.URL.Path, "payment-generate") {
						sends++
						if body["otp"] != nil {
							t.Fatal("resend included an OTP")
						}
						if scenario == "send_timeout" {
							return nil, errors.New("timeout")
						}
						if scenario == "send_limit" {
							response = M{"code": "82490435"}
							break
						}
						expectedNonce = "nonce-private-generated"
						response = M{"code": "0", "data": M{"chargeToken": "charge-private", "nonceCodeVerifyOtp": expectedNonce, "referenceNo": "origin", "partnerReferenceNo": "partner", "orderNo": "order"}}
					} else {
						verifies++
						if body["otp"] != "543219" {
							t.Error("OTP not forwarded")
						}
						if scenario == "timeout" {
							return nil, errors.New("timeout after verify")
						}
						if scenario == "expired" {
							response = M{"code": "82490424"}
							break
						}
						if scenario == "locked" {
							response = M{"code": "82490430"}
							break
						}
						if scenario == "wrong_then_correct" && verifies == 1 {
							expectedNonce = "nonce-private-rotated"
							response = M{"code": "82490425", "data": M{"nonceCode": expectedNonce}}
							break
						}
						response = M{"code": "0", "data": M{"nonceCode": "paid-nonce"}}
					}
				case strings.HasSuffix(r.URL.Path, "payment-status-h5"):
					response = M{"code": "0", "data": M{}}
				case strings.Contains(r.URL.Path, "/transactions/detail/"):
					if historyReady {
						response = M{"data": M{"token": "1111 2222 3333 4444 5555"}}
					} else {
						response = M{"data": M{"status": "pending"}}
					}
				case strings.HasSuffix(r.URL.Path, "denom-list"):
					response = M{"data": []M{{"denom": 20000}}}
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
				return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(response)))}, nil
			})
			e.http.Transport = transport
			got, err := e.pay(context.Background(), o.ID, o.Total)
			if err != nil || got.Status != "awaiting_otp" || got.AlloOTP == nil || canRetryOrder(got) {
				t.Fatalf("challenge missing: %v %v", got, err)
			}
			if e.blockingOrder(&Order{ID: "another-order-0001", Username: o.Username, Meter: o.Meter, Amount: o.Amount}) == nil {
				t.Fatal("OTP order failed to block another payment")
			}
			challenge := str(got.AlloOTP["challengeId"])
			if _, err = e.alloOTPAction(context.Background(), o.ID, challenge, "abc", false); err == nil {
				t.Fatal("invalid OTP accepted")
			}
			if _, err = e.alloOTPAction(context.Background(), o.ID, "stale", "543219", false); err == nil {
				t.Fatal("stale challenge accepted")
			}
			if scenario != "send_first" {
				if _, err = e.alloOTPAction(context.Background(), o.ID, challenge, "", true); err == nil {
					t.Fatal("resend cooldown ignored")
				}
			}
			// A normal restart retains only encrypted provider context, never an OTP.
			s, err := openStore(e.store.path)
			if err != nil {
				t.Fatal(err)
			}
			e = newEngine(s)
			e.http.Transport = transport
			got, err = e.reconcile(context.Background(), o.ID)
			if err != nil || got.Status != "awaiting_otp" || !strings.Contains(got.Message, "OTP") {
				t.Fatal("status check lost OTP prompt")
			}
			if scenario == "send_first" || scenario == "resend" || scenario == "send_limit" || scenario == "send_timeout" {
				_ = e.store.update(func(s *State) error { s.Orders[o.ID].AlloOTP["resendAt"] = 0; return nil })
				got, err = e.alloOTPAction(context.Background(), o.ID, challenge, "", true)
				if scenario == "send_limit" {
					if err == nil || got.AlloOTP["canResend"] != false {
						t.Fatal("resend limit not handled")
					}
				} else if scenario == "send_timeout" {
					if err == nil || got.Status != "unknown" {
						t.Fatal("send timeout not preserved")
					}
				} else {
					if err != nil || got.Status != "awaiting_otp" || got.AlloOTP["sendRequired"] != false {
						t.Fatal("resend failed", err)
					}
					if _, err = e.alloOTPAction(context.Background(), o.ID, challenge, "543219", false); err == nil {
						t.Fatal("old challenge accepted after resend")
					}
					challenge = str(got.AlloOTP["challengeId"])
				}
			}
			if scenario == "late_token" {
				historyReady = true
			}
			if scenario != "send_limit" && scenario != "send_timeout" {
				got, err = e.alloOTPAction(context.Background(), o.ID, challenge, "543219", false)
				if scenario == "wrong_then_correct" {
					if err == nil || got.Status != "awaiting_otp" || got.ErrorCode != "ALLO_OTP_INVALID" {
						t.Fatal("wrong OTP not retryable")
					}
					if _, err = e.alloOTPAction(context.Background(), o.ID, challenge, "543219", false); err == nil {
						t.Fatal("duplicate incorrect submission replayed")
					}
					challenge = str(got.AlloOTP["challengeId"])
					got, err = e.alloOTPAction(context.Background(), o.ID, challenge, "543219", false)
				}
				if scenario == "timeout" || scenario == "expired" || scenario == "locked" {
					if err == nil || got.Status != "unknown" || got.AlloOTP != nil {
						t.Fatal("uncertain OTP result replayable")
					}
				} else if err != nil || (got.Status != "pending" && got.Status != "success") {
					t.Fatal("OTP failed", err)
				}
			}
			beforeVerify, beforeSend := verifies, sends
			var wg sync.WaitGroup
			for i := 0; i < 3; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, _ = e.alloOTPAction(context.Background(), o.ID, challenge, "543219", false)
					_, _ = e.pay(context.Background(), o.ID, o.Total)
				}()
			}
			wg.Wait()
			if verifies != beforeVerify || sends != beforeSend || debits != 1 || processes != 1 {
				t.Fatal("OTP/payment replayed")
			}
			if scenario == "late_token" && verifies != 0 {
				t.Fatal("verified an already paid order")
			}
			if strings.Contains(string(marshal(e.store.read())), "543219") {
				t.Fatal("OTP stored")
			}
			public := string(marshal(webhookOrderData(got))) + string(marshal(e.orderView(got)))
			if strings.Contains(public, "charge-private") || strings.Contains(public, "nonce-private") {
				t.Fatal("challenge credentials exposed")
			}
			entries, _ := e.diagnostics.read("")
			if strings.Contains(string(marshal(entries)), "543219") || strings.Contains(string(marshal(entries)), "charge-private") {
				t.Fatal("secret logged")
			}
		})
	}
}

func TestAlloOTPDashboardRouteRequiresCSRF(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error {
		s.Sessions[digest("test-session")] = Session{Expires: now() + 60000, CSRF: "test-csrf"}
		return nil
	})
	o := &Order{ID: "otp-api-order-001", Username: "081234567890", Method: "ALLOPAYLATER", Status: "awaiting_otp", AlloOTP: M{"challengeId": "current"}}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	app := &App{engine: e, attempts: map[string]throttle{}}
	for _, path := range []string{"/api/order/otp", "/api/order/otp/resend"} {
		for _, authorized := range []bool{false, true} {
			r := httptest.NewRequest("POST", path, strings.NewReader(`{"id":"otp-api-order-001","challengeId":"old","otp":"123456"}`))
			r.AddCookie(&http.Cookie{Name: "pln_session", Value: "test-session"})
			if authorized {
				r.Header.Set("X-CSRF-Token", "test-csrf")
			}
			w := httptest.NewRecorder()
			app.handler().ServeHTTP(w, r)
			want := 403
			if authorized {
				want = 400
			}
			if w.Code != want {
				t.Fatalf("%s got %d want %d", path, w.Code, want)
			}
			if authorized && !strings.Contains(w.Body.String(), "sesi OTP berubah") {
				t.Fatal("OTP route not reached")
			}
		}
	}
}

func TestAlloOTPH2HRoutesAndPaymentGate(t *testing.T) {
	e := testEngine(t)
	settings, err := e.saveIntegrationSettings(true, true, 100000)
	if err != nil {
		t.Fatal(err)
	}
	o := &Order{ID: "otp-h2h-order-001", ExternalRef: "otp-external", Username: "081234567890", Method: "ALLOPAYLATER", Status: "awaiting_otp", AlloOTP: M{"challengeId": "current"}}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	app := &App{engine: e, attempts: map[string]throttle{}}
	for _, path := range []string{"/integrations/v1/orders/otp-h2h-order-001/otp", "/integrations/v1/orders/otp-h2h-order-001/otp/resend"} {
		for _, enabled := range []bool{false, true} {
			_, _ = e.saveIntegrationSettings(true, enabled, 100000)
			body := `{"challengeId":"stale","otp":"123456"}`
			r := httptest.NewRequest("POST", path, strings.NewReader(body))
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			r.Header.Set("Authorization", "Bearer "+str(settings["apiKey"]))
			r.Header.Set("X-Gerbang-Timestamp", ts)
			r.Header.Set("X-Gerbang-Signature", integrationSignature(str(settings["secret"]), ts, "POST", path, []byte(body)))
			w := httptest.NewRecorder()
			app.handler().ServeHTTP(w, r)
			want := 403
			if enabled {
				want = 400
			}
			if w.Code != want {
				t.Fatalf("%s got %d want %d: %s", path, w.Code, want, w.Body.String())
			}
			if enabled && !strings.Contains(w.Body.String(), "sesi OTP berubah") {
				t.Fatal("signed OTP route not reached")
			}
		}
	}
}
