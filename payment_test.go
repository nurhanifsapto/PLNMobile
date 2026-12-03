package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestMissingHistoryPreservesPaymentError(t *testing.T) {
	e := testEngine(t)
	if err := e.saveOrder(&Order{
		ID: "missing-history-00001", Username: "081234567890", Meter: "123456789012",
		Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "unknown",
		Hash: "demo-INQUIRY", Message: "Hasil belum pasti. Allo Wallet HTTP 401: Invalid signature",
	}); err != nil {
		t.Fatal(err)
	}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/demo-TRANSACTION") {
			t.Errorf("unexpected status request %s %s", r.Method, r.URL.Path)
		}
		jsonResponse(w, http.StatusNotFound, M{"error": "not found"})
	})
	o, err := e.reconcile(context.Background(), "missing-history-00001")
	if err != nil || o.Status != "unknown" || !strings.Contains(o.Message, "Invalid signature") || len(o.Receipt) != 0 {
		t.Fatalf("status=%s message=%q receipt=%t err=%v", o.Status, o.Message, len(o.Receipt) > 0, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLinkedWalletBalance(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	})
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/adamantium/v1/payment/balance/linkedgateway" || r.URL.Query().Get("pspID") != "ALLO-WALLET" {
			t.Errorf("unexpected balance request %s %s", r.Method, r.URL.String())
		}
		jsonResponse(w, 200, M{"success": true, "data": M{"amount": 80004, "isBinded": true, "balanceType": "balance", "phoneNumber": "private"}})
	})
	b, err := e.walletBalance(context.Background(), "081234567890", "ALLOWALLET")
	if err != nil || b["amount"] != int64(80004) || b["isBinded"] != true || b["readable"] != true || b["phoneNumber"] != nil {
		t.Fatalf("balance shape invalid: %v, err=%v", b, err)
	}
}

func installTestAlloKey(t *testing.T, e *Engine) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.update(func(s *State) error {
		s.AlloKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAlloNativeSignatureFormat(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signAllo(key, []byte("{}"), "aB3dE6gH", "1790439304173")
	if err != nil {
		t.Fatal(err)
	}
	// Independent SHA256 fixture; recover the encoded block using public RSA.
	digest, _ := hex.DecodeString("9fed1ee37cf5f8c4f80d79babb3f94b1de09051053c4e17b1df818f5b66aea88")
	decoded := new(big.Int).Exp(new(big.Int).SetBytes(sig), big.NewInt(int64(key.E)), key.N).FillBytes(make([]byte, key.Size()))
	want := append([]byte{0, 1}, bytes.Repeat([]byte{255}, key.Size()-len(digest)-3)...)
	want = append(want, 0)
	want = append(want, digest...)
	if !bytes.Equal(decoded, want) {
		t.Fatal("native type-1 padding/raw digest mismatch")
	}
}

func TestAlloDirectPaymentAndHistoryFlow(t *testing.T) {
	e := testEngine(t)
	installTestAlloKey(t, e)
	_ = e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	})
	var processCalls, confirmCalls, debitCalls int
	var historyAvailable bool
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "ipg.allobank.co.id" {
			ts, err := strconv.ParseInt(r.Header.Get("timestamp"), 10, 64)
			if err != nil || ts < now()-5000 || ts > now()+5000 {
				t.Error("timestamp must be current milliseconds")
			}
			if len(r.Header.Get("nonce")) != 8 || len(r.Header.Get("sign")) != 512 {
				t.Error("missing signing headers")
			}
		}
		status := http.StatusOK
		var response M
		switch {
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			processCalls++
			response = M{"data": M{"url": "https://ipg.allobank.co.id/ipg-payment/#/pay?originReferenceNo=origin&originalPartnerReferenceNo=partner&orderNo=order&nonceCode=first"}}
		case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
			confirmCalls++
			var body M
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["nonceCode"] != "first" || body["partnerReferenceNo"] != "partner" {
				t.Error("invalid confirmation fields")
			}
			response = M{"data": M{"nonceCode": "confirmed", "transactionAmount": "20000.00"}}
		case strings.HasSuffix(r.URL.Path, "payment-h5"):
			debitCalls++
			var body M
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["nonceCode"] != "confirmed" || body["transactionAmount"] != "20000.00" || object(body["payOptionDetails"])["payMethod"] != "00" {
				t.Error("invalid debit fields")
			}
			persisted, _ := openStore(e.store.path)
			if persisted.read().Orders["allo-fixture-00001"].PaymentStage != "allo_debit" {
				t.Error("debit stage not durable")
			}
			response = M{"data": M{"nonceCode": "paid", "originReferenceNo": "origin", "partnerReferenceNo": "partner", "orderNo": "order"}}
		case strings.HasSuffix(r.URL.Path, "payment-status-h5"):
			response = M{"data": M{}}
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			response = M{"data": []M{{"denom": 200000}}, "kwhMax": 1584, "kwhSisa": 200, "kwhPakai": 1384}
		case strings.HasSuffix(r.URL.Path, "payment-check"):
			response = M{"success": true}
		case strings.HasSuffix(r.URL.Path, "/demo-TRANSACTION"):
			if historyAvailable {
				response = M{"data": M{"informations": []any{M{"label": "Token", "data": []any{M{"label": "Token / Stroom", "value": "1111 2222 3333 4444 5555"}}}}}}
			} else {
				status, response = http.StatusNotFound, M{"error": "not found"}
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			response = M{}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(response)))}, nil
	})
	o := &Order{ID: "allo-fixture-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Hash: "demo-INQUIRY", VA: "test", Status: "quoted", Expires: now() + 60000}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	result, err := e.pay(context.Background(), o.ID, 20000)
	if err != nil || result.Status != "pending" || result.PaymentURL != "" || processCalls != 1 || confirmCalls != 1 || debitCalls != 1 {
		t.Fatalf("status=%s url=%t calls=%d err=%v", result.Status, result.PaymentURL != "", processCalls, err)
	}
	_, _ = e.pay(context.Background(), o.ID, 20000)
	before, err := e.reconcile(context.Background(), o.ID)
	if err != nil || before.Status != "pending" || processCalls != 1 || debitCalls != 1 {
		t.Fatalf("before checkout status=%s calls=%d err=%v", before.Status, processCalls, err)
	}
	historyAvailable = true // PLN publishes the token after the debit request.
	after, err := e.reconcile(context.Background(), o.ID)
	if err != nil || after.Status != "success" || findToken(after.Receipt) == "" || processCalls != 1 || debitCalls != 1 {
		t.Fatalf("after checkout status=%s token=%t calls=%d err=%v", after.Status, findToken(after.Receipt) != "", processCalls, err)
	}
}

func TestAlloPaymentFailuresCannotReplay(t *testing.T) {
	for _, scenario := range []string{"changed_total", "confirm_rejected", "debit_timeout"} {
		t.Run(scenario, func(t *testing.T) {
			e := testEngine(t)
			installTestAlloKey(t, e)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			debits, confirmations, processes := 0, 0, 0
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body M
				status := 200
				switch {
				case strings.HasSuffix(r.URL.Path, "inquiry/process"):
					processes++
					body = M{"data": M{"url": "https://ipg.allobank.co.id/?originReferenceNo=o&originalPartnerReferenceNo=p&orderNo=n&nonceCode=c"}}
				case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
					confirmations++
					amount := "20000.00"
					if scenario == "changed_total" {
						amount = "20000.50"
					}
					body = M{"data": M{"nonceCode": "next", "transactionAmount": amount}}
					if scenario == "confirm_rejected" {
						status = 401
						body = M{"message": "Invalid signature"}
					}
				case strings.HasSuffix(r.URL.Path, "payment-h5"):
					debits++
					return nil, errors.New("simulated lost response after debit")
				case strings.Contains(r.URL.Path, "/transactions/detail/"):
					status = 404
					body = M{}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(body)))}, nil
			})
			e.http.Transport = transport
			o := &Order{ID: "failure-fixture-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Hash: "demo-INQUIRY", Status: "quoted", Expires: now() + 60000}
			_ = e.saveOrder(o)
			got, err := e.pay(context.Background(), o.ID, 20000)
			if err == nil || got.Status != "unknown" || got.PaymentURL != "" {
				t.Fatal("uncertain result was not retained")
			}
			s, err := openStore(e.store.path)
			if err != nil {
				t.Fatal(err)
			}
			restarted := newEngine(s)
			restarted.http.Transport = transport
			_, _ = restarted.pay(context.Background(), o.ID, 20000)
			_, _ = restarted.reconcile(context.Background(), o.ID)
			wantDebits := 0
			if scenario == "debit_timeout" {
				wantDebits = 1
			}
			if processes != 1 || confirmations != 1 || debits != wantDebits {
				t.Fatalf("unexpected replay: process=%d confirm=%d debit=%d", processes, confirmations, debits)
			}
		})
	}
}

func TestAlloApplicationCodeRetainsHTTPStatus(t *testing.T) {
	e := testEngine(t)
	installTestAlloKey(t, e)
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":82490424,"message":"NonceCode is invalid or expired, security verify failed."}`))}, nil
	})
	_, err := e.allo(context.Background(), "/api/v1/debit/payment-status-h5", M{})
	var api *APIError
	if !errors.As(err, &api) || api.Code != 200 || api.UpstreamCode != 82490424 || api.Source != "Allo" || !strings.Contains(err.Error(), "HTTP 200 (kode 82490424)") {
		t.Fatalf("misleading error: %v", err)
	}
}
