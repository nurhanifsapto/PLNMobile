package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
)

var motionPINPattern = regexp.MustCompile(`^[0-9]{6}$`)

func (e *Engine) setMotionPIN(user, pin string, clear bool) error {
	if !clear && !motionPINPattern.MatchString(pin) {
		return errors.New("PIN MotionPay harus 6 digit")
	}
	unlock := e.lock(user)
	defer unlock()
	return e.store.update(func(s *State) error {
		a := s.Accounts[user]
		if a == nil {
			return errors.New("akun tidak ditemukan")
		}
		if clear {
			a.MotionPayPIN = ""
		} else {
			a.MotionPayPIN = pin
		}
		return nil
	})
}

func (e *Engine) prepareCIMBTransfer(ctx context.Context, a *Account, o *Order) error {
	prepared, err := e.pln(ctx, a, "POST", "/payment/api/v3/gateway/inquiry/prepare?api_version=&bp_ewallet_code=null", M{
		"amount": o.Amount, "meter_id": o.Meter, "type": "prepaid", "gateway_code": "cimb-transfer",
		"additional_data": M{"logo_url": nil, "denom": nil},
	})
	if err != nil {
		return err
	}
	d := object(prepared["data"])
	id := d["id"]
	o.Hash = str(d["hash"])
	if str(id) == "" || o.Hash == "" {
		return errors.New("ID atau hash penawaran transfer CIMB tidak tersedia")
	}
	selected, err := e.pln(ctx, a, "POST", "/payment/api/v3/gateway/inquiry/set?api_version=&bp_ewallet_code=null", M{"inquiry_id": id, "gateway_code": "cimb-transfer", "cashback_amount": 0})
	if err != nil {
		return err
	}
	data := object(selected["data"])
	o.VA = str(data["virtual_account"])
	o.Total = num(data["total"])
	if h := str(data["hash"]); h != "" {
		o.Hash = h
	}
	if o.Total < o.Amount || o.VA == "" {
		return errors.New("total atau virtual account transfer CIMB belum dapat diverifikasi")
	}
	o.Reference = str(id)
	o.Gateway = M{"flow": "v3"}
	o.Fee = o.Total - o.Amount
	o.Expires = now() + 5*60000
	o.Status = "quoted"
	o.Message = "Periksa pelanggan dan total sebelum membuat instruksi transfer CIMB."
	return nil
}

var inputTag = regexp.MustCompile(`(?is)<input\b[^>]*>`)
var inputAttribute = regexp.MustCompile(`(?is)\b(name|value)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

func motionFields(page string) (map[string]string, error) {
	fields := map[string]string{}
	for _, tag := range inputTag.FindAllString(page, -1) {
		attrs := map[string]string{}
		for _, match := range inputAttribute.FindAllStringSubmatch(tag, -1) {
			v := match[2]
			if v == "" {
				v = match[3]
			}
			if v == "" {
				v = match[4]
			}
			attrs[strings.ToLower(match[1])] = html.UnescapeString(v)
		}
		name := attrs["name"]
		if name != "_token" && name != "total" && name != "EMONEY" {
			continue
		}
		if _, exists := fields[name]; exists {
			return nil, errors.New("form MotionPay memuat parameter ganda")
		}
		fields[name] = attrs["value"]
	}
	for _, name := range []string{"_token", "total", "EMONEY"} {
		if fields[name] == "" {
			return nil, errors.New("form konfirmasi MotionPay tidak lengkap; pembayaran belum dikirim")
		}
	}
	return fields, nil
}

// Each payment gets its own cookie jar. PIN, cookies and HTML are never persisted.
func (e *Engine) payMotion(ctx context.Context, a *Account, o *Order, u *url.URL, pin string, uncertain func(error) (*Order, error)) (*Order, error) {
	if u.Host != "landing.motionpay.id" || u.Scheme != "https" || u.User != nil {
		return uncertain(errors.New("host pembayaran MotionPay tidak sesuai"))
	}
	q := u.Query()
	if len(q["reference-no"]) != 1 || len(q["signature"]) != 1 || q.Get("reference-no") == "" || q.Get("signature") == "" {
		return uncertain(errors.New("referensi pembayaran MotionPay tidak lengkap"))
	}
	o.PaymentURL = ""
	o.PaymentStage = "motion_confirm"
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Transport: e.http.Transport, Timeout: e.http.Timeout, Jar: jar, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" || req.URL.Host != "landing.motionpay.id" || req.URL.User != nil {
			return errors.New("redirect MotionPay tidak sesuai")
		}
		// A submit redirect may itself point to the debit endpoint. We execute
		// each native stage once below, never implicitly through redirects.
		return http.ErrUseLastResponse
	}}
	base := "https://landing.motionpay.id"
	confirm := base + "/web/payment/confirmation?" + url.Values{"reference-no": {q.Get("reference-no")}, "signature": {q.Get("signature")}}.Encode()
	request := func(method, target string, form url.Values) (string, error) {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return "", errors.New("request MotionPay tidak valid")
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.Header.Set("Origin", base)
		req.Header.Set("Referer", confirm)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", errors.New("koneksi MotionPay gagal; cek status sebelum membayar lagi")
		}
		defer resp.Body.Close()
		if method == http.MethodPost && (resp.StatusCode == 302 || resp.StatusCode == 303) {
			next, err := resp.Location()
			expected := "/web/payment/submit"
			if strings.HasSuffix(target, "/submit") {
				expected = "/web/payment/process"
			}
			if err == nil && next.Scheme == "https" && next.Host == "landing.motionpay.id" && next.User == nil && next.Path == expected {
				return "", nil
			}
			return "", errors.New("MotionPay mengarahkan ke tahap yang tidak sesuai; cek status pembayaran")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("MotionPay HTTP %d: request ditolak", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
		if err != nil || len(b) > 2<<20 {
			return "", errors.New("respons MotionPay tidak lengkap")
		}
		if strings.Contains(resp.Request.URL.Path, "/failed") || strings.Contains(resp.Request.URL.Path, "/expired") {
			return "", errors.New("sesi pembayaran MotionPay ditolak atau kedaluwarsa")
		}
		return string(b), nil
	}
	page, err := request("GET", confirm, nil)
	if err != nil {
		return uncertain(err)
	}
	fields, err := motionFields(page)
	if err != nil {
		return uncertain(err)
	}
	amount, valid := new(big.Rat).SetString(fields["total"])
	if !valid || amount.Cmp(new(big.Rat).SetInt64(o.Total)) != 0 {
		return uncertain(errors.New("total MotionPay berbeda dari penawaran; pembayaran tidak dikirim"))
	}
	balance, err := e.pln(ctx, a, "GET", "/adamantium/v1/payment/balance/linkedgateway?pspID=MOTIONPAY", nil)
	if err != nil {
		return uncertain(err)
	}
	wallet := object(balance["data"])
	if wallet["isBinded"] != true || wallet["amount"] == nil || num(wallet["amount"]) < o.Total {
		return uncertain(errors.New("MotionPay belum tertaut atau saldo tidak cukup"))
	}
	stages := []struct {
		name, path, method string
		form               url.Values
	}{
		{"motion_store", "/web/payment/store", "POST", url.Values{"page_type": {"mobile"}, "_token": {fields["_token"]}, "total": {fields["total"]}, "EMONEY": {fields["EMONEY"]}, "EMONEY_CHECK": {"on"}}},
		{"motion_submit", "/web/payment/submit", "POST", url.Values{"page_type": {"mobile"}, "_token": {fields["_token"]}, "pin": {pin}}},
		{"motion_process", "/web/payment/process", "GET", nil},
	}
	for _, stage := range stages {
		o.PaymentStage = stage.name
		if err := e.saveOrder(o); err != nil {
			return nil, err
		}
		if _, err = request(stage.method, base+stage.path, stage.form); err != nil {
			return uncertain(err)
		}
	}
	o.Status = "pending"
	o.PaymentStage = "awaiting_receipt"
	o.Message = "Permintaan MotionPay terkirim. Menunggu konfirmasi dan token PLN."
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	return e.reconcileLocked(ctx, a, o)
}
