package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMotionPaymentSessionAndNoReplay(t *testing.T) {
	for _, scenario := range []string{"success", "saved_pin", "wrong_total", "timeout", "redirect", "stage_redirect"} {
		t.Run(scenario, func(t *testing.T) {
			e := testEngine(t)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			o := &Order{ID: "motion-test-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "MOTIONPAY", Status: "quoted", Hash: "test-INQUIRY", Expires: now() + 60000}
			_ = e.saveOrder(o)
			var calls []string
			submit := 0
			e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls = append(calls, r.URL.Path)
				status := 200
				header := make(http.Header)
				var data M
				page := ""
				switch {
				case strings.HasSuffix(r.URL.Path, "inquiry/process"):
					data = M{"data": M{"url": "https://landing.motionpay.id/web/payment/confirmation?reference-no=test&signature=demo"}}
				case strings.HasSuffix(r.URL.Path, "/confirmation"):
					header.Set("Set-Cookie", "session=fixture; Secure; HttpOnly; Path=/")
					amount := "20000.00"
					if scenario == "wrong_total" {
						amount = "20000.50"
					}
					page = `<input value='csrf-fixture' name='_token'><input name="total" value="` + amount + `"><input value="20000" name="EMONEY">`
				case strings.HasSuffix(r.URL.Path, "linkedgateway"):
					data = M{"data": M{"isBinded": true, "amount": 80004}}
				case strings.HasSuffix(r.URL.Path, "/store"), strings.HasSuffix(r.URL.Path, "/submit"), strings.HasSuffix(r.URL.Path, "/process"):
					if r.URL.Host != "landing.motionpay.id" {
						t.Fatal("unexpected host")
					}
					cookie, err := r.Cookie("session")
					if err != nil || cookie.Value != "fixture" {
						t.Error("session cookie missing")
					}
					if r.Method == "POST" {
						_ = r.ParseForm()
						if r.Form.Get("_token") != "csrf-fixture" {
							t.Error("CSRF token missing")
						}
					}
					if strings.HasSuffix(r.URL.Path, "/submit") {
						submit++
						if r.Form.Get("pin") != "123456" {
							t.Error("PIN not submitted")
						}
						if scenario == "timeout" {
							return nil, errors.New("connection lost")
						}
						if scenario == "redirect" {
							status = 307
							header.Set("Location", "https://other.invalid/collect")
						}
						if scenario == "stage_redirect" {
							status = 302
							header.Set("Location", "/web/payment/process")
						}
					}
					page = "<html>processing</html>"
				case strings.Contains(r.URL.Path, "/transactions/detail/"):
					data = M{"data": M{"token": "1111 2222 3333 4444 5555"}}
				case strings.HasSuffix(r.URL.Path, "denom-list"):
					data = M{"data": []M{{"denom": 200000}}, "kwhMax": 1584, "kwhSisa": 200, "kwhPakai": 1384}
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
				body := marshal(data)
				if page != "" {
					body = []byte(page)
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
			})
			if _, err := e.pay(context.Background(), o.ID, o.Total); err == nil || len(calls) != 0 {
				t.Fatal("missing PIN sent a request")
			}
			pin := "123456"
			if scenario == "saved_pin" {
				if err := e.setMotionPIN(o.Username, pin, false); err != nil {
					t.Fatal(err)
				}
				pin = ""
			}
			got, err := e.pay(context.Background(), o.ID, o.Total, pin)
			if scenario == "success" || scenario == "stage_redirect" || scenario == "saved_pin" {
				if err != nil || got.Status != "success" || submit != 1 {
					t.Fatalf("flow failed: %v", err)
				}
			} else {
				if err == nil || got.Status != "unknown" {
					t.Fatal("failure not recorded")
				}
			}
			if scenario == "wrong_total" && submit != 0 {
				t.Fatal("changed total reached PIN submission")
			}
			before := len(calls)
			processes := 0
			for _, path := range calls {
				if path == "/web/payment/process" {
					processes++
				}
			}
			if processes > 1 {
				t.Fatal("redirect triggered a second payment process")
			}
			_, _ = e.pay(context.Background(), o.ID, o.Total, "123456")
			if len(calls) != before {
				t.Fatal("payment replayed")
			}
			serialized := string(marshal(e.store.read().Orders[o.ID]))
			if strings.Contains(serialized, "csrf-fixture") || strings.Contains(serialized, "\"pin\"") {
				t.Fatal("secret persisted")
			}
		})
	}
}

func TestOtherProviderCheckoutMethods(t *testing.T) {
	for _, method := range []string{"BILPAY", "CIMB", "CIMB_TF", "NAGARI"} {
		t.Run(method, func(t *testing.T) {
			e := testEngine(t)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			o := &Order{ID: "provider-test-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 22500, VA: "123000000001", Method: method, Status: "quoted", Hash: "provider-INQUIRY", Expires: now() + 60000}
			if method == "CIMB_TF" {
				o.Gateway = M{"flow": "v3"}
			}
			_ = e.saveOrder(o)
			processes := 0
			mock(t, e, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "inquiry/process") {
					processes++
					if method == "CIMB_TF" && !strings.HasPrefix(r.URL.Path, "/payment/api/v3/") {
						t.Error("wrong transfer flow")
					}
					jsonResponse(w, 200, M{"data": M{"url": "https://provider.example.invalid/pay"}})
					return
				}
				jsonResponse(w, 404, M{})
			})
			got, err := e.pay(context.Background(), o.ID, o.Total)
			if err != nil || got.Status != "awaiting_payment" || got.PaymentURL == "" || got.VA != o.VA {
				t.Fatalf("checkout failed: %v", err)
			}
			_, _ = e.pay(context.Background(), o.ID, o.Total)
			if processes != 1 {
				t.Fatal("checkout replayed")
			}
		})
	}
}

func TestCIMBTransferQuoteSchema(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
	a, _ := e.account("081234567890")
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		var body M
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.Contains(r.URL.Path, "/prepare") {
			if body["gateway_code"] != "cimb-transfer" || object(body["additional_data"])["denom"] != nil {
				t.Error("prepare payload mismatch")
			}
			jsonResponse(w, 200, M{"data": M{"id": "inquiry", "hash": "bank-INQUIRY"}})
		} else if strings.Contains(r.URL.Path, "/set") {
			if body["inquiry_id"] != "inquiry" || body["gateway_code"] != "cimb-transfer" {
				t.Error("set payload mismatch")
			}
			jsonResponse(w, 200, M{"data": M{"virtual_account": "123000000001", "total": 22500}})
		} else {
			t.Fatal("unexpected endpoint")
		}
	})
	o := &Order{Amount: 20000, Meter: "123456789012"}
	if err := e.prepareCIMBTransfer(context.Background(), a, o); err != nil || o.Status != "quoted" || o.Total != 22500 || o.VA == "" || o.Hash != "bank-INQUIRY" {
		t.Fatalf("invalid quote: %v", err)
	}
}

func TestQuotaUnavailableIsNotZero(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
	a, _ := e.account("081234567890")
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "accounts/check") {
			jsonResponse(w, 200, M{"data": M{"type": "prepaid"}})
		} else {
			jsonResponse(w, 503, M{})
		}
	})
	m, err := e.meterWithQuota(context.Background(), a, "123456789012")
	if err != nil || object(m["purchaseQuota"])["available"] != false || object(m["purchaseQuota"])["kwhSisa"] != nil {
		t.Fatal("unavailable quota incorrectly became zero")
	}
}
