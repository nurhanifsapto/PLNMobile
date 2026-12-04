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
	"sync/atomic"
	"testing"
	"time"
)

func setupTwoAccountsEngine(t *testing.T) (*Engine, string, string) {
	t.Helper()
	e := testEngine(t)
	installTestAlloKey(t, e)
	accA, accB := "081111111111", "082222222222"
	if err := e.store.update(func(s *State) error {
		tmpl := *s.Accounts["081234567890"]
		delete(s.Accounts, "081234567890")

		a := tmpl
		a.Username = accA
		a.MobileToken = "token-A"
		a.Status = "ready"
		a.AccessExpiry = now() + 3600000

		b := tmpl
		b.Username = accB
		b.MobileToken = "token-B"
		b.Status = "ready"
		b.AccessExpiry = now() + 3600000

		s.Accounts[accA] = &a
		s.Accounts[accB] = &b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setPaymentAccount(accA, true); err != nil {
		t.Fatal(err)
	}
	return e, accA, accB
}

func TestMultiAccountFailoverWalletBalanceAndCheck(t *testing.T) {
	e, accA, accB := setupTwoAccountsEngine(t)
	if _, err := e.setPaymentAccount("", true); err != nil {
		t.Fatal(err)
	}
	settings, err := e.saveIntegrationSettings(true, true, 1000000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.setIntegrationAutoPay(true); err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)

	var debitedA, debitedB atomic.Int32
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "ipg.allobank.co.id" {
			var res M
			switch {
			case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
				res = M{"code": "0", "data": M{"nonceCode": "confirm-nonce", "transactionAmount": "50000.00"}}
			case strings.HasSuffix(r.URL.Path, "payment-h5"):
				res = M{"code": "0", "data": M{"nonceCode": "paid-nonce"}}
			case strings.HasSuffix(r.URL.Path, "payment-status-h5"):
				res = M{"code": "0", "data": M{}}
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
		}
		tok := r.Header.Get("x-plnmobile-token")
		status := 200
		var res M
		switch {
		case strings.Contains(r.URL.Path, "/balance/linkedgateway"):
			bal := int64(10000)
			if tok == "token-B" {
				bal = 100000
			}
			res = M{"data": M{"isBinded": true, "amount": bal, "balanceType": "CASH"}}
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			res = M{"code": 200, "data": []any{}}
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			if tok == "token-A" {
				status = 502
				res = M{"message": "upstream temp down"}
			} else {
				res = M{"data": M{"type": "prepaid", "name": "PELANGGAN TEST", "meter_id": "123456789012", "meter_no": "987654321012"}}
			}
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			res = M{"data": []M{{"denom": 50000, "kwh": 32.2}}, "kwhMax": 1000, "kwhSisa": 500, "kwhPakai": 500}
		case strings.HasSuffix(r.URL.Path, "/me"):
			res = M{"data": M{"name": "USER", "phone": tok, "email": "u@example.invalid"}}
		case strings.HasSuffix(r.URL.Path, "push-order"), strings.HasSuffix(r.URL.Path, "check-fee"):
			res = M{"data": M{"referenceOrderId": "ref-" + tok, "totalAmount": 50000}}
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			res = M{"data": M{"inquiryHash": "hash-" + tok + "-INQUIRY", "totalAmount": 50000}}
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			if tok == "token-A" {
				debitedA.Add(1)
			} else {
				debitedB.Add(1)
			}
			res = M{"data": M{"url": "https://ipg.allobank.co.id/#/pay?originReferenceNo=o1&originalPartnerReferenceNo=p1&orderNo=" + tok + "&nonceCode=n1"}}
		case strings.Contains(r.URL.Path, "/transactions/detail/"):
			res = M{"data": M{"token": "1111 2222 3333 4444 5555"}}
		default:
			t.Fatalf("unexpected request %s (%s)", r.URL.Path, tok)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
	})
	_ = accA

	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(path, body string) (int, M) {
		r := httptest.NewRequest("POST", path, bytes.NewBufferString(body))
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
		return w.Code, out
	}

	// Empty username + 502 on A -> fails over cleanly to B for /check.
	st, resp := call("/integrations/v1/check", `{"username":"","meter":"123456789012"}`)
	if st != 200 || object(resp["data"])["username"] != accB {
		t.Fatalf("expected failover /check to %s, got status=%d resp=%v", accB, st, resp)
	}

	// Empty username + 50,000 ALLOWALLET order -> selects B (100k >= 50k, skips A with 10k).
	st, resp = call("/integrations/v1/orders", `{"ref_id":"failover-wallet-01","username":"","meter":"123456789012","amount":50000,"method":"ALLOWALLET"}`)
	if st != 200 || object(resp["data"])["username"] != accB || object(resp["data"])["status"] != "success" {
		t.Fatalf("expected order on %s success, got status=%d resp=%v", accB, st, resp)
	}
	if debitedA.Load() != 0 || debitedB.Load() != 1 {
		t.Fatalf("expected 0 debits on A and 1 on B, got A=%d B=%d", debitedA.Load(), debitedB.Load())
	}

	// Idempotent replay with empty username must return the exact same order without another debit.
	st, replay := call("/integrations/v1/orders", `{"ref_id":"failover-wallet-01","username":"","meter":"123456789012","amount":50000,"method":"ALLOWALLET"}`)
	if st != 200 || object(replay["data"])["id"] != object(resp["data"])["id"] || debitedB.Load() != 1 {
		t.Fatalf("replay failed: %d %v", st, replay)
	}
}

func TestMultiAccountPayLaterPreDebitFailoverAndNoPostDebitFailover(t *testing.T) {
	e, accA, accB := setupTwoAccountsEngine(t)
	if _, err := e.saveIntegrationSettings(true, true, 1000000); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setIntegrationAutoPay(true); err != nil {
		t.Fatal(err)
	}

	var debitsA, debitsB atomic.Int32
	simulatePostDebitUnknown := false
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "ipg.allobank.co.id" {
			var body M
			if r.Body != nil {
				_ = json.NewDecoder(r.Body).Decode(&body)
			}
			isAccB := str(body["orderNo"]) == "ord-B" || str(body["partnerReferenceNo"]) == "part-B" || str(body["originalPartnerReferenceNo"]) == "part-B"
			switch {
			case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
				avail := "50000.00"
				if isAccB {
					avail = "300000.00"
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(M{
					"code": "0",
					"data": M{
						"nonceCode":               "pay-nonce",
						"nonceCodeForCalculation": "calc-nonce",
						"transactionAmount":       "100000.00",
						"isPaylaterEnabled":       "Y",
						"isActivePaylater":        "Y",
						"isOverDue":               "N",
						"availableAmount":         avail,
					},
				})))}, nil
			case strings.HasSuffix(r.URL.Path, "paylater-repayment-plan"):
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(M{
					"code": "0",
					"data": M{
						"nonceCode": "next-nonce",
						"calculationResultList": []M{{
							"loanTerms":           "1",
							"feeRatio":            "0.03",
							"paymentDueDate":      "20261130",
							"firstPaymentDueDate": "20261130",
							"repaymentAmount":     "103000.00",
							"adminFee":            M{"total": "3000.00"},
							"fee":                 "0.00",
						}},
					},
				})))}, nil
			case strings.HasSuffix(r.URL.Path, "payment-h5"):
				if isAccB {
					debitsB.Add(1)
				} else {
					debitsA.Add(1)
				}
				if simulatePostDebitUnknown {
					return nil, errors.New("network timeout after payment-h5")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(M{"code": "0", "data": M{"nonceCode": "paid"}})))}, nil
			case strings.HasSuffix(r.URL.Path, "payment-status-h5"):
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(M{"code": "0", "data": M{}})))}, nil
			}
		}

		tok := r.Header.Get("x-plnmobile-token")
		var res M
		switch {
		case strings.Contains(r.URL.Path, "/balance/linkedgateway"):
			res = M{"data": M{"isBinded": true, "amount": nil}}
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			res = M{"code": 200, "data": []any{}}
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			res = M{"data": M{"type": "prepaid", "name": "PELANGGAN TEST", "meter_id": "123456789012", "meter_no": "987654321012"}}
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			res = M{"data": []M{{"denom": 100000, "kwh": 64.5}}, "kwhMax": 1000, "kwhSisa": 500, "kwhPakai": 500}
		case strings.HasSuffix(r.URL.Path, "/me"):
			res = M{"data": M{"name": "USER", "phone": tok, "email": "u@example.invalid"}}
		case strings.HasSuffix(r.URL.Path, "push-order"), strings.HasSuffix(r.URL.Path, "check-fee"):
			res = M{"data": M{"referenceOrderId": "ref-" + tok, "totalAmount": 100000}}
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			res = M{"data": M{"inquiryHash": "hash-" + tok + "-INQUIRY", "totalAmount": 100000}}
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			tag := "A"
			if tok == "token-B" {
				tag = "B"
			}
			res = M{"data": M{"url": "https://ipg.allobank.co.id/#/pay?originReferenceNo=orig-" + tag + "&originalPartnerReferenceNo=part-" + tag + "&orderNo=ord-" + tag + "&nonceCode=n-" + tag}}
		case strings.Contains(r.URL.Path, "/transactions/detail/"):
			if simulatePostDebitUnknown {
				return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
			res = M{"data": M{"token": "9999 8888 7777 6666 5555"}}
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
	})

	// 1) Pre-debit PayLater limit failure on A (50k < 100k) fails over safely to B (300k >= 100k) with 0 payment-h5 debits on A.
	o, err := e.integrationExecuteOrder(context.Background(), "ref-paylater-failover", accA, "123456789012", 100000, "ALLOPAYLATER", true)
	if err != nil || o == nil || o.Username != accB || o.Status != "success" {
		t.Fatalf("expected paylater failover to %s success, got order=%+v err=%v", accB, o, err)
	}
	if debitsA.Load() != 0 || debitsB.Load() != 1 {
		t.Fatalf("expected 0 payment-h5 on A and 1 on B, got A=%d B=%d", debitsA.Load(), debitsB.Load())
	}
	// Cached PayLater limit on A was saved during the attempt too.
	if gotLimit := e.store.read().Accounts[accA].LastPayLaterLimit; gotLimit != 50000 {
		t.Fatalf("expected cached LastPayLaterLimit 50000 on A, got %d", gotLimit)
	}

	// 2) Post-debit failure (timeout on payment-h5) must NEVER fail over to another account.
	simulatePostDebitUnknown = true
	_, _ = e.setPaymentAccount(accA, true)
	// Clear cached limit on A so it starts on A again, then simulates timeout during payment-h5.
	_ = e.store.update(func(s *State) error {
		s.Accounts[accA].LastPayLaterLimit = 0
		s.Accounts[accA].LastPayLaterAt = 0
		return nil
	})
	if err := e.store.update(func(s *State) error {
		// Make A have sufficient PayLater limit so it enters payment-h5 on A, then fails on payment-h5.
		s.Accounts[accB].Status = "needs_login"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Restore A limit high by using a fresh order directly when both are ready, testing post-debit stop.
	_ = e.store.update(func(s *State) error {
		s.Accounts[accB].Status = "ready"
		s.Accounts[accA].LastPayLaterLimit = 500000
		s.Accounts[accA].LastPayLaterAt = now()
		s.Accounts[accB].LastPayLaterLimit = 500000
		s.Accounts[accB].LastPayLaterAt = now()
		return nil
	})
	o2, err2 := e.integrationExecuteOrder(context.Background(), "ref-postdebit-stop", accB, "222222222222", 100000, "ALLOPAYLATER", true)
	if err2 == nil || o2 == nil || o2.Status != "unknown" || debitsB.Load() != 2 || debitsA.Load() != 0 {
		t.Fatalf("post-debit failure must stop as unknown without failover: order=%+v err=%v debitsA=%d debitsB=%d", o2, err2, debitsA.Load(), debitsB.Load())
	}
}

// A PLN verdict on the customer number is the same from every account: one
// failed record, no second account tried, and the H2H /check stops as well.
func TestMeterRejectedByPLNDoesNotFailOverToNextAccount(t *testing.T) {
	e, accA, accB := setupTwoAccountsEngine(t)
	if _, err := e.setPaymentAccount("", true); err != nil {
		t.Fatal(err)
	}
	settings, err := e.saveIntegrationSettings(true, true, 1000000)
	if err != nil {
		t.Fatal(err)
	}
	key, secret := settings["apiKey"].(string), settings["secret"].(string)

	var checksA, checksB atomic.Int32
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		tok := r.Header.Get("x-plnmobile-token")
		status := 200
		var res M
		switch {
		case strings.Contains(r.URL.Path, "/balance/linkedgateway"):
			res = M{"data": M{"isBinded": true, "amount": 100000, "balanceType": "CASH"}}
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			res = M{"code": 200, "data": []any{}}
		case strings.Contains(r.URL.Path, "/accounts/check/"):
			if tok == "token-A" {
				checksA.Add(1)
			} else {
				checksB.Add(1)
			}
			status = 400
			res = M{"code": 400, "message": "Nomor yang Anda masukkan salah, silakan periksa kembali."}
		default:
			t.Fatalf("unexpected request %s (%s)", r.URL.Path, tok)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(res)))}, nil
	})

	a := &App{engine: e, attempts: map[string]throttle{}}
	call := func(path, body string) (int, M) {
		r := httptest.NewRequest("POST", path, bytes.NewBufferString(body))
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
		return w.Code, out
	}

	st, resp := call("/integrations/v1/orders", `{"ref_id":"meter-rejected-01","username":"","meter":"860165913220","amount":5000,"method":"ALLOWALLET"}`)
	if st == 200 || resp["errorCode"] != "UPSTREAM_REJECTED" {
		t.Fatalf("expected UPSTREAM_REJECTED, got status=%d resp=%v", st, resp)
	}
	if checksA.Load()+checksB.Load() != 1 {
		t.Fatalf("meter check must run on one account only, got A=%d B=%d", checksA.Load(), checksB.Load())
	}
	orders := e.store.read().Orders
	if len(orders) != 1 {
		t.Fatalf("expected one failed record, got %d", len(orders))
	}
	for _, saved := range orders {
		if saved.Status != "prepare_failed" || strings.Contains(saved.Message, "dialihkan") {
			t.Fatalf("unexpected record: status=%s message=%q", saved.Status, saved.Message)
		}
	}
	_ = accA
	_ = accB

	checksA.Store(0)
	checksB.Store(0)
	st, resp = call("/integrations/v1/check", `{"username":"","meter":"860165913220"}`)
	if st == 200 || resp["errorCode"] != "UPSTREAM_REJECTED" {
		t.Fatalf("expected /check UPSTREAM_REJECTED, got status=%d resp=%v", st, resp)
	}
	if checksA.Load()+checksB.Load() != 1 {
		t.Fatalf("/check must stop at the first account, got A=%d B=%d", checksA.Load(), checksB.Load())
	}
}
