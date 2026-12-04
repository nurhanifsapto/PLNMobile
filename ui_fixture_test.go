package main

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

// Opt-in UI fixture. Fake accounts, temporary vault, local upstream only.
func TestUIFixture(t *testing.T) {
	if os.Getenv("PLN_UI_FIXTURE") != "1" {
		t.Skip("opt-in browser fixture")
	}
	e := testEngine(t)
	_ = e.saveOrder(&Order{ID: "demo-expired-00001", Username: "081234567890", Meter: "111111111111", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "quoted", Hash: "missing-INQUIRY", Created: now(), Expires: now() - 1000})
	_ = e.saveOrder(&Order{ID: "demo-retry-0000001", Username: "081234567890", Meter: "222222222222", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "unknown", Hash: "missing-INQUIRY", PaymentStage: "pln_process", PaymentURL: plnBase + "/u/webview/payment-check/failed", Created: now()})
	fixtureAmount := int64(20000)
	fixtureMethod := "allo-wallet"
	fixturePaid := false
	installTestAlloKey(t, e)
	e.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "landing.motionpay.id" {
			page := "<html>processing</html>"
			if strings.HasSuffix(r.URL.Path, "/confirmation") {
				page = fmt.Sprintf(`<input name="_token" value="test-csrf"><input name="total" value="%d"><input name="EMONEY" value="%d">`, fixtureAmount, fixtureAmount)
			}
			if strings.HasSuffix(r.URL.Path, "/process") {
				fixturePaid = true
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(page)), Request: r}, nil
		}
		if r.URL.Host == "ipg.allobank.co.id" {
			var data M
			switch {
			case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
				data = M{"nonceCode": "fixture-confirmed", "transactionAmount": fmt.Sprintf("%d.00", fixtureAmount)}
			case strings.HasSuffix(r.URL.Path, "payment-h5"), strings.HasSuffix(r.URL.Path, "payment-status-h5"):
				data = M{"nonceCode": "fixture-paid"}
				fixturePaid = true
			default:
				return nil, fmt.Errorf("unexpected fixture request")
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(M{"data": data})))}, nil
		}
		if r.URL.Hostname() != "127.0.0.1" {
			return nil, fmt.Errorf("fixture blocks external requests")
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	salt := []byte("preview-fixture-salt")
	key, _ := pbkdf2.Key(sha256.New, "preview-only-123", salt, 120000, 32)
	_ = e.store.update(func(s *State) error {
		s.Admin = Admin{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(key), Iters: 120000}
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		return nil
	})
	_ = e.saveOrder(&Order{ID: "demo-receipt-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Created: now(), Status: "success", Receipt: M{"informations": []any{
		M{"label": "Detail Transaksi", "data": []any{M{"code": "status", "label": "Status", "value": "Lunas"}, M{"code": "created_at", "label": "Tanggal Transaksi", "value": "26 Sep 2026 19:38"}}},
		M{"label": "Detail Pembelian", "data": []any{M{"code": "consumer_name", "label": "Nama Pelanggan", "value": "PELANGGAN DEMO"}, M{"code": "meter_no", "label": "Nomor Meter", "value": "987654321012"}, M{"code": "token", "label": "Token / Stroom", "value": "1111 2222 3333 4444 5555"}, M{"code": "kwh", "label": "kWh", "value": "12,9"}, M{"code": "energy", "label": "Tarif / Daya", "value": "R1 / 2200 VA"}}},
		M{"label": "Informasi Pembayaran", "data": []any{M{"code": "payment_gateway", "label": "Metode Pembayaran", "value": "Allo Wallet"}, M{"code": "amount", "label": "Listrik PLN", "value": 20000}, M{"code": "tax", "label": "Biaya Layanan", "value": 0}, M{"code": "discount", "label": "Voucher & Diskon", "value": 0}, M{"code": "total", "label": "Total Pembayaran", "value": 20000}}},
	}}})
	_ = e.saveOrder(&Order{ID: "demo-blocker-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "unknown", Created: now() - 3600000, Hash: "missing-INQUIRY", Message: "Hasil belum pasti. Allo Wallet HTTP 401: Invalid signature"})
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "accounts/check"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid", "name": "PELANGGAN DEMO", "meter_id": "123456789012", "meter_no": "987654321012", "energy_type": "R1T", "energy": 2200, "is_subsidized": false, "address": "Alamat contoh", "nama_kab": "BEKASI", "nama_prov": "JAWA BARAT"}})
		case r.URL.Path == "/api/v1/meter/accounts":
			jsonResponse(w, 200, M{"data": []any{M{"id": "fixture-meter-1", "number": "123456789012", "name": "Rumah demo", "meter_no": "987654321012", "meter_type": "prepaid"}, M{"id": "fixture-meter-2", "number": "123456789013", "name": "Toko demo", "meter_type": "postpaid"}}})
		case r.URL.Path == "/api/v2/meter/account/fixture-meter-2/billing":
			jsonResponse(w, 200, M{"data": M{"status": "Belum dibayar", "amount": 150000}})
		case r.URL.Path == "/u/activity/v1/activity/transaction/activity":
			jsonResponse(w, 200, M{"code": 200, "data": []any{M{"hash": "demo-TRANSACTION", "title": "Token PLN", "total": 20000, "createdAt": now(), "paymentGateway": "Allo Wallet"}}})
		case r.URL.Path == "/u/activity/v1/activity/transaction/detail":
			jsonResponse(w, 200, M{"code": 200, "data": M{"hash": "demo-TRANSACTION", "title": "Token PLN", "status": "Lunas", "informations": []any{M{"data": []any{M{"code": "token", "label": "Token", "value": "1111 2222 3333 4444 5555"}}}}}})
		case r.URL.Path == "/adamantium/v1/payment/gateway/list":
			jsonResponse(w, 200, M{"code": 200, "success": true, "data": []any{M{"code": "linked_emoney", "name": "Dompet tertaut", "paymentMethods": []any{M{"code": "ALLO-WALLET", "name": "Allo Wallet", "isActive": true, "isLinked": true}}}}})
		case r.URL.Path == "/api/v1/download/invoice-token":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7\nfixture"))
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			denoms := []M{{"denom": 5000, "kwh": 3.2}, {"denom": 10000, "kwh": 6.4}, {"denom": 15000, "kwh": 9.6}, {"denom": 20000, "kwh": 12.9}, {"denom": 50000, "kwh": 32.25}, {"denom": 200000, "kwh": 129.0}}
			left, used := "450.50", "1133.50"
			if !fixturePaid {
				denoms = append(denoms, M{"denom": 500000, "kwh": 322.5})
				left, used = "800.50", "783.50"
			}
			jsonResponse(w, 200, M{"data": denoms, "kwhMax": 1584, "kwhPakai": used, "kwhSisa": left})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "DEMO", "phone": "081234567890", "email": "demo@example.invalid"}})
		case strings.HasSuffix(r.URL.Path, "push-order"), strings.HasSuffix(r.URL.Path, "check-fee"):
			var b M
			_ = json.NewDecoder(r.Body).Decode(&b)
			if ds, ok := b["transactionDetails"].([]any); ok && len(ds) > 0 {
				fixtureAmount = num(object(ds[0])["amount"])
			}
			if b["paymentMethodCode"] != nil {
				fixtureMethod = str(b["paymentMethodCode"])
			}
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "demo-ref", "totalAmount": fixtureAmount}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "demo-INQUIRY", "totalAmount": fixtureAmount}})
		case strings.HasSuffix(r.URL.Path, "inquiry/process"):
			if fixtureMethod == "motionpay" {
				jsonResponse(w, 200, M{"data": M{"url": "https://landing.motionpay.id/web/payment/confirmation?reference-no=demo&signature=fixture"}})
				return
			}
			jsonResponse(w, 200, M{"data": M{"url": "https://ipg.allobank.co.id/ipg-payment/#/pay?originReferenceNo=demo&originalPartnerReferenceNo=demo&orderNo=demo&nonceCode=demo"}})
		case strings.HasSuffix(r.URL.Path, "balance/linkedgateway"):
			jsonResponse(w, 200, M{"success": true, "data": M{"amount": 800004, "isBinded": true, "balanceType": "balance"}})
		case strings.HasSuffix(r.URL.Path, "/missing-TRANSACTION"):
			jsonResponse(w, 404, M{"message": "not found"})
		case strings.Contains(r.URL.Path, "/transactions/detail/"):
			jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
		default:
			jsonResponse(w, 400, M{"message": "Fixture: pembayaran tidak dijalankan"})
		}
	})
	app := &App{engine: e, attempts: map[string]throttle{}}
	t.Log("Fixture UI http://127.0.0.1:8790")
	t.Fatal(http.ListenAndServe("127.0.0.1:8790", app.handler()))
}
