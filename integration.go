package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var externalRefPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,80}$`)
var integrationProductPattern = regexp.MustCompile(`^PLN_([1-9][0-9]*)$`)

// Product codes are stable Gerbang PLN aliases for a nominal, not PLN-issued SKUs.
func integrationProductCode(amount int64) string {
	return "PLN_" + strconv.FormatInt(amount, 10)
}

// Reference denominations seen in PLN's catalog. Availability is checked per meter.
func integrationCatalogDenominations() []M {
	amounts := []int64{5000, 10000, 15000, 20000, 25000, 50000, 100000, 150000, 200000, 300000, 400000, 500000, 750000, 1000000, 1500000}
	products := make([]M, 0, len(amounts))
	for _, amount := range amounts {
		products = append(products, M{"code": integrationProductCode(amount), "amount": amount, "requiresCheck": true})
	}
	return products
}

func integrationProductAmount(code string) (int64, error) {
	parts := integrationProductPattern.FindStringSubmatch(code)
	if len(parts) != 2 {
		return 0, errors.New("product_code tidak valid; gunakan kode dari hasil /check")
	}
	amount, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || amount < 5000 || amount > 10000000 {
		return 0, errors.New("product_code di luar nominal yang didukung")
	}
	return amount, nil
}

func (e *Engine) integrationPostpaidCheck(ctx context.Context, username, meter string) (M, error) {
	customer, billing, err := e.postpaidBilling(ctx, username, meter)
	if err != nil {
		return nil, err
	}
	billCount := 0
	if bills, ok := object(billing["data"])["billing_data"].([]any); ok {
		billCount = len(bills)
	}
	name := customer["consumer_name"]
	if str(name) == "" {
		name = customer["name"]
	}
	return M{
		"group": "PASCABAYAR", "productCode": "PLN_POSTPAID", "meter": meter,
		"meterNo": customer["meter_no"], "name": name,
		"tariff": customer["energy_type"], "powerVA": customer["energy"],
		"billCount": billCount, "billing": billing["data"],
	}, nil
}

func integrationSignature(secret, timestamp, method, requestURI string, body []byte) string {
	checksum := sha256.Sum256(body)
	message := timestamp + "\n" + method + "\n" + requestURI + "\n" + hex.EncodeToString(checksum[:])
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(message))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (e *Engine) integrationSettings() M {
	c := e.store.read().Integration
	return M{"enabled": c.Enabled, "payEnabled": c.PayEnabled, "maxTotal": c.MaxTotal, "autoPayEnabled": c.AutoPayEnabled, "forceAlloPayLater": c.ForceAlloPayLater, "paymentUsername": c.PaymentUsername, "keyConfigured": c.KeyHash != "" && c.Secret != ""}
}

func (e *Engine) setPaymentAccount(username string) (M, error) {
	err := e.store.update(func(s *State) error {
		if username != "" && s.Accounts[username] == nil {
			return errors.New("akun pembayaran tidak ditemukan")
		}
		s.Integration.PaymentUsername = username
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e.integrationSettings(), nil
}

func integrationUsername(config IntegrationConfig, requested string) string {
	if config.PaymentUsername != "" {
		return config.PaymentUsername
	}
	return requested
}

func (e *Engine) setIntegrationAlloPayLater(enabled bool) (M, error) {
	err := e.store.update(func(s *State) error { s.Integration.ForceAlloPayLater = enabled; return nil })
	if err != nil {
		return nil, err
	}
	return e.integrationSettings(), nil
}

func integrationPaymentMethod(config IntegrationConfig, requested string) string {
	if config.ForceAlloPayLater && (requested == "" || requested == "ALLOWALLET") {
		return "ALLOPAYLATER"
	}
	return requested
}

func (e *Engine) saveIntegrationSettings(enabled, payEnabled bool, maxTotal int64) (M, error) {
	if maxTotal < 0 || maxTotal > 10000000 {
		return nil, errors.New("batas pembayaran API harus Rp0–10.000.000")
	}
	if payEnabled && (!enabled || maxTotal < 5000) {
		return nil, errors.New("aktifkan API dan atur batas minimal Rp5.000 sebelum mengizinkan pembayaran")
	}
	var apiKey, secret string
	err := e.store.update(func(s *State) error {
		if s.Integration.KeyHash == "" || s.Integration.Secret == "" {
			apiKey, secret = randomID()+randomID(), randomID()
			s.Integration.KeyHash = digest(apiKey)
			s.Integration.Secret = secret
		}
		s.Integration.Enabled, s.Integration.PayEnabled, s.Integration.MaxTotal = enabled, payEnabled, maxTotal
		if !enabled || !payEnabled {
			s.Integration.AutoPayEnabled = false
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := e.integrationSettings()
	if apiKey != "" {
		result["apiKey"], result["secret"] = apiKey, secret
	}
	return result, nil
}

func (e *Engine) rotateIntegrationCredentials() (M, error) {
	apiKey, secret := randomID()+randomID(), randomID()
	err := e.store.update(func(s *State) error {
		s.Integration.KeyHash = digest(apiKey)
		s.Integration.Secret = secret
		s.Integration.Enabled, s.Integration.PayEnabled = false, false
		s.Integration.AutoPayEnabled = false
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := e.integrationSettings()
	result["apiKey"], result["secret"] = apiKey, secret
	return result, nil
}

func integrationOrderByIdentifier(s State, identifier string) *Order {
	if id := s.IntegrationRefs[identifier]; id != "" {
		identifier = id
	}
	if saved := s.Orders[identifier]; saved != nil {
		o := saved.Order
		return &o
	}
	for _, saved := range s.Orders {
		if saved.RetryOf == "" && saved.TransactionNo == identifier {
			o := saved.Order
			return &o
		}
	}
	return nil
}

func (e *Engine) integrationPrepare(ctx context.Context, refID, username, meter string, amount int64, method string, autoPayOnCreate bool) (*Order, bool, error) {
	if !externalRefPattern.MatchString(refID) {
		return nil, false, errors.New("ref_id harus 1–80 karakter: huruf, angka, titik, garis, titik dua, atau underscore")
	}
	resolve := func() (*Order, error) {
		order := integrationOrderByIdentifier(e.store.read(), refID)
		if order == nil || order.ExternalRef != refID {
			return nil, errExternalRefExists
		}
		requested := order.Method
		if order.MethodOverridden {
			requested = order.RequestedMethod
		}
		requestedUsername := order.Username
		if order.AccountOverridden {
			requestedUsername = order.RequestedUsername
		}
		if requestedUsername != username || order.Meter != meter || order.Amount != amount || requested != method {
			return nil, errors.New("ref_id sudah dipakai untuk parameter order lain")
		}
		e.diagnostic(order, "h2h_repeated", nil)
		return order, nil
	}
	if e.store.read().IntegrationRefs[refID] != "" {
		order, err := resolve()
		return order, false, err
	}
	config := e.store.read().Integration
	effective := integrationPaymentMethod(config, method)
	account := integrationUsername(config, username)
	o := &Order{ID: randomID(), ExternalRef: refID, Username: account, RequestedUsername: username, AccountOverridden: account != username, Meter: meter, Amount: amount, Method: effective, AutoPayOnCreate: autoPayOnCreate, RequestedMethod: method, MethodOverridden: effective != method}
	result, err := e.prepare(ctx, o)
	if errors.Is(err, errExternalRefExists) {
		order, err := resolve()
		return order, false, err
	}
	return result, err == nil, err
}

func integrationReadBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	return io.ReadAll(r.Body)
}

func integrationDecode(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return errors.New("body JSON tidak valid")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return errors.New("body JSON tidak valid")
	}
	return nil
}

func (a *App) integrationHandler(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, message string) {
		code := "INVALID_REQUEST"
		switch status {
		case 401:
			code = "AUTH_FAILED"
		case 403:
			code = "PAYMENT_NOT_ENABLED"
		case 404:
			code = "NOT_FOUND"
		case 405:
			code = "METHOD_NOT_ALLOWED"
		case 429:
			code = "RATE_LIMITED"
		case 503:
			code = "INTEGRATION_DISABLED"
		}
		jsonResponse(w, status, M{"ok": false, "error": message, "errorCode": code})
	}
	failErr := func(status int, err error, order *Order) {
		response := failureResponse(err, order)
		response["ok"] = false
		if order != nil {
			response["data"] = integrationOrderResponse(a.engine.orderView(order))
		}
		jsonResponse(w, status, response)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		fail(405, "metode tidak didukung")
		return
	}
	config := a.engine.store.read().Integration
	if !config.Enabled || config.KeyHash == "" || config.Secret == "" {
		fail(503, "API integrasi belum aktif")
		return
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == "" || subtle.ConstantTimeCompare([]byte(digest(key)), []byte(config.KeyHash)) != 1 {
		fail(401, "autentikasi gagal")
		return
	}
	if !a.allow("integration:"+config.KeyHash, 60) {
		fail(429, "batas 60 request per menit tercapai")
		return
	}
	raw, err := integrationReadBody(w, r)
	if err != nil {
		fail(400, "body terlalu besar atau tidak valid")
		return
	}
	timestamp := r.Header.Get("X-Gerbang-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || seconds < time.Now().Unix()-300 || seconds > time.Now().Unix()+300 {
		fail(401, "timestamp tidak valid")
		return
	}
	want := integrationSignature(config.Secret, timestamp, r.Method, r.URL.RequestURI(), raw)
	if subtle.ConstantTimeCompare([]byte(want), []byte(r.Header.Get("X-Gerbang-Signature"))) != 1 {
		fail(401, "signature tidak valid")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/integrations/v1")
	switch {
	case r.Method == http.MethodGet && path == "/products":
		jsonResponse(w, 200, M{"ok": true, "data": []M{
			{"code": "PLN_PREPAID", "group": "PRABAYAR", "name": "Token listrik PLN", "type": "prepaid", "codeFormat": "PLN_<NOMINAL_RUPIAH>", "denominations": integrationCatalogDenominations(), "availability": "daftar ini referensi; nominal yang dapat dibeli untuk tiap meter ada di /check", "orderSupported": true},
			{"code": "PLN_POSTPAID", "group": "PASCABAYAR", "name": "Tagihan listrik PLN", "type": "postpaid", "availability": "tagihan dibaca lewat /check-postpaid", "orderSupported": false},
		}})
	case r.Method == http.MethodGet && path == "/error-codes":
		jsonResponse(w, 200, M{"ok": true, "data": integrationFailureCatalog()})
	case r.Method == http.MethodGet && path == "/accounts":
		accounts := []M{}
		for _, account := range a.engine.store.read().Accounts {
			accounts = append(accounts, M{"username": account.Username, "status": account.Status})
		}
		sort.Slice(accounts, func(i, j int) bool { return str(accounts[i]["username"]) < str(accounts[j]["username"]) })
		jsonResponse(w, 200, M{"ok": true, "data": accounts})
	case r.Method == http.MethodPost && path == "/balance":
		var input struct {
			Username string `json:"username"`
			Method   string `json:"method"`
		}
		if integrationDecode(raw, &input) != nil {
			fail(400, "body JSON tidak valid")
			return
		}
		input.Username = integrationUsername(a.engine.store.read().Integration, input.Username)
		balance, balanceErr := a.engine.walletBalance(r.Context(), input.Username, input.Method)
		if balanceErr != nil {
			failErr(400, balanceErr, nil)
			return
		}
		jsonResponse(w, 200, M{"ok": true, "data": balance})
	case r.Method == http.MethodPost && path == "/check":
		var input struct{ Username, Meter string }
		if integrationDecode(raw, &input) != nil {
			fail(400, "body JSON tidak valid")
			return
		}
		input.Username = integrationUsername(a.engine.store.read().Integration, input.Username)
		unlock := a.engine.lock(input.Username)
		account, accountErr := a.engine.account(input.Username)
		var meter M
		if accountErr == nil {
			meter, accountErr = a.engine.meterWithQuota(r.Context(), account, input.Meter)
		}
		unlock()
		if accountErr != nil {
			failErr(400, accountErr, nil)
			return
		}
		jsonResponse(w, 200, M{"ok": true, "data": M{"group": "PRABAYAR", "productCode": "PLN_PREPAID", "meter": input.Meter, "meterNo": meter["meter_no"], "name": meter["name"], "tariff": meter["energy_type"], "powerVA": meter["energy"], "subsidized": meter["is_subsidized"], "purchaseQuota": meter["purchaseQuota"]}})
	case r.Method == http.MethodPost && path == "/check-postpaid":
		var input struct{ Username, Meter string }
		if integrationDecode(raw, &input) != nil {
			fail(400, "body JSON tidak valid")
			return
		}
		input.Username = integrationUsername(a.engine.store.read().Integration, input.Username)
		result, checkErr := a.engine.integrationPostpaidCheck(r.Context(), input.Username, input.Meter)
		if checkErr != nil {
			failErr(400, checkErr, nil)
			return
		}
		jsonResponse(w, 200, M{"ok": true, "data": result})
	case r.Method == http.MethodPost && path == "/orders":
		var input struct {
			RefID       string `json:"ref_id"`
			Username    string `json:"username"`
			Meter       string `json:"meter"`
			Amount      int64  `json:"amount"`
			ProductCode string `json:"product_code"`
			Method      string `json:"method"`
		}
		if integrationDecode(raw, &input) != nil {
			fail(400, "body JSON tidak valid")
			return
		}
		if input.ProductCode != "" {
			productAmount, codeErr := integrationProductAmount(input.ProductCode)
			if codeErr != nil {
				fail(400, codeErr.Error())
				return
			}
			if input.Amount != 0 && input.Amount != productAmount {
				fail(400, "product_code dan amount harus menunjukkan nominal yang sama")
				return
			}
			input.Amount = productAmount
		}
		config = a.engine.store.read().Integration
		o, created, prepareErr := a.engine.integrationPrepare(r.Context(), input.RefID, input.Username, input.Meter, input.Amount, input.Method, config.Enabled && config.PayEnabled && config.AutoPayEnabled && isAlloMethod(integrationPaymentMethod(config, input.Method)))
		if prepareErr != nil {
			code := 400
			if errors.Is(prepareErr, errBlockedOrder) || errors.Is(prepareErr, errExternalRefExists) || strings.Contains(prepareErr.Error(), "ref_id sudah") {
				code = 409
			}
			failErr(code, prepareErr, o)
			return
		}
		if created {
			o, prepareErr = a.engine.autoPayCreatedOrder(r.Context(), o)
			if prepareErr != nil {
				failErr(400, prepareErr, o)
				return
			}
		}
		jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
	case r.Method == http.MethodGet && path == "/summary":
		jsonResponse(w, 200, M{"ok": true, "data": a.engine.integrationSummary()})
	case r.Method == http.MethodGet && path == "/balances":
		jsonResponse(w, 200, M{"ok": true, "data": a.engine.allWalletBalances(r.Context())})
	case r.Method == http.MethodGet && path == "/orders/export":
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 || limit > 200 {
			limit = 100
		}
		list := filterOrders(a.engine.store.read(), q.Get("status"), q.Get("meter"), q.Get("method"), q.Get("q"), limit)
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"pln-mobile-orders.csv\"")
		_, _ = w.Write(exportOrdersCSV(list))
	case r.Method == http.MethodGet && path == "/orders":
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 || limit > 200 {
			limit = 100
		}
		list := filterOrders(a.engine.store.read(), q.Get("status"), q.Get("meter"), q.Get("method"), q.Get("q"), limit)
		items := make([]M, 0, len(list))
		for _, order := range list {
			items = append(items, integrationOrderResponse(order))
		}
		jsonResponse(w, 200, M{"ok": true, "data": items})
	case strings.HasPrefix(path, "/orders/"):
		identifier := strings.TrimPrefix(path, "/orders/")
		action := ""
		if strings.HasSuffix(identifier, "/otp/resend") {
			identifier, action = strings.TrimSuffix(identifier, "/otp/resend"), "otp_resend"
		} else if strings.HasSuffix(identifier, "/otp") {
			identifier, action = strings.TrimSuffix(identifier, "/otp"), "otp"
		}
		if strings.HasSuffix(identifier, "/pay") {
			identifier, action = strings.TrimSuffix(identifier, "/pay"), "pay"
		}
		if strings.HasSuffix(identifier, "/refresh") {
			identifier, action = strings.TrimSuffix(identifier, "/refresh"), "refresh"
		}
		if strings.HasSuffix(identifier, "/retry") {
			identifier, action = strings.TrimSuffix(identifier, "/retry"), "retry"
		}
		if identifier == "" || strings.Contains(identifier, "/") {
			fail(404, "order tidak ditemukan")
			return
		}
		o := integrationOrderByIdentifier(a.engine.store.read(), identifier)
		if o == nil {
			fail(404, "order tidak ditemukan")
			return
		}
		if r.Method == http.MethodGet && action == "" {
			jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
			return
		}
		if r.Method == http.MethodPost && action == "refresh" {
			o, err = a.engine.reconcilePublic(r.Context(), o.ID)
			if err != nil {
				failErr(400, err, o)
				return
			}
			jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
			return
		}
		if r.Method == http.MethodPost && action == "retry" {
			var input struct {
				AttemptID string `json:"attemptId"`
			}
			if integrationDecode(raw, &input) != nil {
				fail(400, "body JSON tidak valid")
				return
			}
			o, err = a.engine.orderAttempt(o.ID, input.AttemptID, false)
			if err == nil {
				o, err = a.engine.retryOrder(r.Context(), o.ID)
			}
			if err != nil {
				failErr(409, err, o)
				return
			}
			jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
			return
		}
		if r.Method == http.MethodPost && (action == "otp" || action == "otp_resend") {
			var input struct {
				AttemptID   string `json:"attemptId"`
				ChallengeID string `json:"challengeId"`
				OTP         string `json:"otp"`
			}
			if integrationDecode(raw, &input) != nil {
				fail(400, "body JSON tidak valid")
				return
			}
			if !config.PayEnabled || config.MaxTotal < 5000 {
				fail(403, "pembayaran lewat API belum diaktifkan di dashboard")
				return
			}
			o, err = a.engine.orderAttempt(o.ID, input.AttemptID, true)
			if err == nil {
				o, err = a.engine.alloOTPAction(r.Context(), o.ID, input.ChallengeID, input.OTP, action == "otp_resend")
			}
			if err != nil {
				failErr(400, err, o)
				return
			}
			jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
			return
		}
		if r.Method == http.MethodPost && action == "pay" {
			var input struct {
				Total     int64  `json:"total"`
				AttemptID string `json:"attemptId"`
			}
			if integrationDecode(raw, &input) != nil {
				fail(400, "body JSON tidak valid")
				return
			}
			o, err = a.engine.orderAttempt(o.ID, input.AttemptID, true)
			if err != nil {
				failErr(409, err, o)
				return
			}
			if !config.PayEnabled || config.MaxTotal < 5000 {
				fail(403, "pembayaran lewat API belum diaktifkan di dashboard")
				return
			}
			if o.Method == "MOTIONPAY" {
				fail(403, "MotionPay memerlukan konfirmasi PIN di dashboard")
				return
			}
			if o.Total > config.MaxTotal {
				fail(403, fmt.Sprintf("total melewati batas pembayaran API Rp%d", config.MaxTotal))
				return
			}
			o, err = a.engine.pay(r.Context(), o.ID, input.Total)
			if err != nil {
				failErr(400, err, o)
				return
			}
			jsonResponse(w, 200, M{"ok": true, "data": integrationOrderResponse(a.engine.orderView(o))})
			return
		}
		fail(405, "metode tidak didukung")
	default:
		fail(404, "endpoint tidak ditemukan")
	}
}

func integrationOrderResponse(o *Order) M {
	if o == nil {
		return nil
	}
	data := webhookOrderData(o)
	if o.Status == "quoted" {
		data["expires"] = o.Expires
	}
	return data
}
