package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var webFiles embed.FS

type throttle struct {
	Count int
	Until int64
}
type App struct {
	engine   *Engine
	mu       sync.Mutex
	attempts map[string]throttle
}

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func passwordOK(a Admin, pw string) bool {
	salt, err := hex.DecodeString(a.Salt)
	if err != nil || a.Iters < 10000 {
		return false
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, a.Iters, 32)
	return err == nil && subtle.ConstantTimeCompare([]byte(hex.EncodeToString(key)), []byte(a.Hash)) == 1
}
func jsonResponse(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func readBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
func (a *App) allow(key string, max int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.attempts[key]
	if t.Until < now() {
		t = throttle{Until: now() + 60000}
	}
	t.Count++
	a.attempts[key] = t
	return t.Count <= max
}
func (a *App) handler() http.Handler {
	files, _ := fs.Sub(webFiles, "web")
	static := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/integrations/v1/") {
			a.integrationHandler(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if !a.webAccessAllowed(r) {
				denyWebAccess(w, r)
				return
			}
			static.ServeHTTP(w, r)
			return
		}
		fail := func(code int, err error) { jsonResponse(w, code, M{"error": err.Error()}) }
		if r.Method != "GET" && r.Method != "POST" {
			fail(405, errors.New("metode tidak didukung"))
			return
		}
		if r.Method == "POST" {
			origin := r.Header.Get("Origin")
			u, err := url.Parse(origin)
			if origin != "" && (err != nil || u.Host != r.Host) {
				fail(403, errors.New("origin tidak cocok"))
				return
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				fail(403, errors.New("request lintas situs ditolak"))
				return
			}
		}
		if r.URL.Path == "/api/health" {
			jsonResponse(w, 200, M{"ok": true, "engine": "go-direct", "version": 1, "plnAppVersion": appVersion, "checkoutRevision": checkoutRevision, "uiBuild": uiBuild()})
			return
		}
		cookie, _ := r.Cookie("pln_session")
		var sid string
		var session Session
		if cookie != nil {
			sid = digest(cookie.Value)
			session = a.engine.store.read().Sessions[sid]
		}
		if r.URL.Path == "/api/login" && r.Method == "POST" {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			if !a.allow("login:"+ip, 8) {
				fail(429, errors.New("terlalu banyak percobaan; tunggu satu menit"))
				return
			}
			var body struct {
				Password string `json:"password"`
			}
			if readBody(w, r, &body) != nil {
				fail(400, errors.New("input tidak valid"))
				return
			}
			if !passwordOK(a.engine.store.read().Admin, body.Password) {
				fail(401, errors.New("password salah"))
				return
			}
			token := randomID()
			session = Session{Expires: now() + 14*24*3600000, CSRF: randomID()}
			err := a.engine.store.update(func(s *State) error {
				for k, v := range s.Sessions {
					if v.Expires < now() {
						delete(s.Sessions, k)
					}
				}
				s.Sessions[digest(token)] = session
				return nil
			})
			if err != nil {
				fail(500, err)
				return
			}
			setCookie(w, r, token, 14*86400)
			jsonResponse(w, 200, M{"ok": true, "csrf": session.CSRF})
			return
		}
		if session.Expires < now() {
			fail(401, errors.New("silakan login dashboard"))
			return
		}
		if r.Method == "POST" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(session.CSRF)) != 1 {
			fail(403, errors.New("sesi halaman kedaluwarsa; muat ulang"))
			return
		}
		// Renew both the persisted session and browser cookie, at most once daily.
		if session.Expires < now()+13*24*3600000 {
			session.Expires = now() + 14*24*3600000
			if err := a.engine.store.update(func(s *State) error { s.Sessions[sid] = session; return nil }); err != nil {
				fail(500, err)
				return
			}
			setCookie(w, r, cookie.Value, 14*86400)
		}
		if r.Method == "GET" {
			switch r.URL.Path {
			case "/api/diagnostics":
				result, err := a.engine.diagnosticsReport(r.URL.Query().Get("order"))
				if err != nil {
					fail(404, err)
					return
				}
				jsonResponse(w, 200, result)
				return
			case "/api/me":
				s := a.engine.store.read()
				accounts := []M{}
				for _, v := range s.Accounts {
					accounts = append(accounts, M{"username": v.Username, "status": v.Status, "autoRefresh": v.AutoRefresh, "accessExpires": v.AccessExpiry, "refreshExpires": v.RefreshExpiry, "lastRefresh": v.LastRefresh, "message": v.LastError, "motionPinConfigured": v.MotionPayPIN != ""})
				}
				sort.Slice(accounts, func(i, j int) bool { return str(accounts[i]["username"]) < str(accounts[j]["username"]) })
				jsonResponse(w, 200, M{"accounts": accounts, "paymentUsername": s.Integration.PaymentUsername, "csrf": session.CSRF, "engine": "Go langsung ke PLN"})
				return
			case "/api/orders":
				list := []Order{}
				state := a.engine.store.read()
				for _, o := range state.Orders {
					if o.RetryOf != "" {
						continue
					}
					list = append(list, *orderView(state, storedOrder(o)))
				}
				sort.Slice(list, func(i, j int) bool { return list[i].Created > list[j].Created })
				if len(list) > 1000 {
					list = list[:1000]
				}
				jsonResponse(w, 200, M{"orders": list})
				return
			case "/api/orders/export":
				q := r.URL.Query()
				list := filterOrders(a.engine.store.read(), q.Get("status"), q.Get("meter"), q.Get("method"), q.Get("q"), 1000)
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				w.Header().Set("Content-Disposition", "attachment; filename=\"pln-mobile-orders.csv\"")
				_, _ = w.Write(exportOrdersCSV(list))
				return
			case "/api/gsheets/settings":
				jsonResponse(w, 200, a.engine.googleSheetsSettings())
				return
			case "/api/products":
				jsonResponse(w, 200, M{"products": []M{
					{"code": "PLN_PREPAID", "group": "PRABAYAR", "name": "Token listrik PLN", "type": "prepaid", "codeFormat": "PLN_<NOMINAL_RUPIAH>", "denominations": integrationCatalogDenominations(), "orderSupported": true},
					{"code": "PLN_POSTPAID", "group": "PASCABAYAR", "name": "Tagihan listrik PLN (cek tagihan)", "type": "postpaid", "orderSupported": false},
				}})
				return
			case "/api/webhook/settings":
				jsonResponse(w, 200, a.engine.webhookSettings())
				return
			case "/api/order/settings":
				s := a.engine.store.read()
				jsonResponse(w, 200, M{"holdFailedOrders": s.HoldFailedOrders, "accountDelaySeconds": s.AccountDelaySeconds})
				return
			case "/api/integration/settings":
				jsonResponse(w, 200, a.engine.integrationSettings())
				return
			case "/api/webhook/events":
				jsonResponse(w, 200, M{"events": a.engine.webhookEvents(r.URL.Query().Get("order"))})
				return
			case "/api/invoice":
				username := r.URL.Query().Get("username")
				hash := r.URL.Query().Get("hash")
				if orderID := r.URL.Query().Get("order"); orderID != "" {
					state := a.engine.store.read()
					saved := state.Orders[orderID]
					if saved != nil {
						saved = state.Orders[orderView(state, storedOrder(saved)).AttemptID]
					}
					if saved == nil || saved.Status != "success" || saved.Hash == "" {
						fail(404, errors.New("faktur transaksi belum tersedia"))
						return
					}
					username, hash = saved.Username, saved.Hash
				}
				pdf, err := a.engine.invoiceForHash(r.Context(), username, hash)
				if err != nil {
					fail(400, err)
					return
				}
				w.Header().Set("Content-Type", "application/pdf")
				w.Header().Set("Content-Disposition", "attachment; filename=\"faktur-pln.pdf\"")
				_, _ = w.Write(pdf)
				return
			default:
				fail(404, errors.New("endpoint tidak ditemukan"))
				return
			}
		}
		var body struct {
			Username         string `json:"username"`
			Mode             string `json:"mode"`
			Secret           string `json:"secret"`
			Channel          string `json:"channel"`
			Enabled          bool   `json:"enabled"`
			Meter            string `json:"meter"`
			Amount           int64  `json:"amount"`
			Method           string `json:"method"`
			ID               string `json:"id"`
			AttemptID        string `json:"attemptId"`
			HoldFailedOrders bool   `json:"holdFailedOrders"`
			AccountDelay     *int   `json:"accountDelaySeconds"`
			AccountFailover  *bool  `json:"accountFailover"`
			Total            int64  `json:"total"`
			Current          string `json:"current"`
			Password         string `json:"password"`
			NoDebitConfirmed bool   `json:"noDebitConfirmed"`
			PaymentPIN       string `json:"paymentPin"`
			OTP              string `json:"otp"`
			ChallengeID      string `json:"challengeId"`
			ClearPIN         bool   `json:"clearPin"`
			Name             string `json:"name"`
			Number           string `json:"number"`
			AccountID        string `json:"accountId"`
			Page             int    `json:"page"`
			Hash             string `json:"hash"`
			URL              string `json:"url"`
			EventID          string `json:"eventId"`
			PayEnabled       bool   `json:"payEnabled"`
			MaxTotal         int64  `json:"maxTotal"`
		}
		if readBody(w, r, &body) != nil {
			fail(400, errors.New("input tidak valid"))
			return
		}
		var result any = M{"ok": true}
		var err error
		switch r.URL.Path {
		case "/api/logout":
			err = a.engine.store.update(func(s *State) error { delete(s.Sessions, sid); return nil })
			setCookie(w, r, "", -1)
		case "/api/password":
			if len(body.Password) < 12 {
				err = errors.New("password baru minimal 12 karakter")
				break
			}
			if !passwordOK(a.engine.store.read().Admin, body.Current) {
				err = errors.New("password saat ini salah")
				break
			}
			salt := randomID()
			saltBytes, _ := hex.DecodeString(salt)
			key, _ := pbkdf2.Key(sha256.New, body.Password, saltBytes, 210000, 32)
			err = a.engine.store.update(func(s *State) error {
				s.Admin = Admin{Salt: salt, Hash: hex.EncodeToString(key), Iters: 210000}
				s.Sessions = map[string]Session{sid: session}
				return nil
			})
		case "/api/account/login":
			if !digits.MatchString(body.Username) {
				err = errors.New("nomor akun harus 10–15 digit")
				break
			}
			if !a.allow("pln-login:"+body.Username, 3) {
				err = errors.New("tunggu satu menit sebelum mencoba login lagi")
				break
			}
			if body.Mode != "request" && (len(body.Secret) < 4 || len(body.Secret) > 12) {
				err = errors.New("PIN / OTP tidak valid")
				break
			}
			err = a.engine.login(r.Context(), body.Username, body.Mode, body.Secret, body.Channel)
		case "/api/account/refresh":
			if !a.allow("refresh:"+body.Username, 2) {
				err = errors.New("tunggu satu menit sebelum refresh berikutnya")
				break
			}
			unlock := a.engine.lock(body.Username)
			var account *Account
			account, err = a.engine.account(body.Username)
			if err == nil {
				err = a.engine.refresh(r.Context(), account, true)
			}
			unlock()
		case "/api/account/auto":
			unlock := a.engine.lock(body.Username)
			err = a.engine.store.update(func(s *State) error {
				account := s.Accounts[body.Username]
				if account == nil {
					return errors.New("akun tidak ditemukan")
				}
				account.AutoRefresh = body.Enabled
				return nil
			})
			unlock()
		case "/api/account/motion-pin":
			err = a.engine.setMotionPIN(body.Username, body.PaymentPIN, body.ClearPIN)
		case "/api/account/disconnect":
			unlock := a.engine.lock(body.Username)
			err = a.engine.store.update(func(s *State) error {
				account := s.Accounts[body.Username]
				if account == nil {
					return errors.New("akun tidak ditemukan")
				}
				account.Access = ""
				account.Refresh = ""
				account.AccessExpiry = 0
				account.RefreshExpiry = 0
				account.Status = "needs_login"
				account.AutoRefresh = false
				return nil
			})
			unlock()
		case "/api/account/delete":
			unlock := a.engine.lock(body.Username)
			err = a.engine.store.update(func(s *State) error {
				if s.Accounts[body.Username] == nil {
					return errors.New("akun tidak ditemukan")
				}
				delete(s.Accounts, body.Username)
				if s.Integration.PaymentUsername == body.Username {
					s.Integration.PaymentUsername = ""
				}
				return nil
			})
			unlock()
			if err == nil {
				result = M{"ok": true, "deleted": body.Username}
			}
		case "/api/meter":
			unlock := a.engine.lock(body.Username)
			var account *Account
			account, err = a.engine.account(body.Username)
			if err == nil {
				result, err = a.engine.meterWithQuota(r.Context(), account, body.Meter)
			}
			unlock()
		case "/api/meter-accounts":
			result, err = a.engine.meterAccounts(r.Context(), body.Username)
		case "/api/meter-accounts/add":
			result, err = a.engine.addMeterAccount(r.Context(), body.Username, body.Number, body.Name)
		case "/api/meter-accounts/delete":
			result, err = a.engine.deleteMeterAccount(r.Context(), body.Username, body.AccountID)
		case "/api/meter-billing":
			result, err = a.engine.meterBilling(r.Context(), body.Username, body.Number)
		case "/api/pln-history":
			result, err = a.engine.plnActivity(r.Context(), body.Username, body.Number, body.Page)
		case "/api/pln-history/detail":
			result, err = a.engine.plnActivityDetail(r.Context(), body.Username, body.Hash)
		case "/api/pln-history/import":
			result, err = a.engine.importPLNHistory(r.Context(), body.Username, body.Page)
		case "/api/payment-gateways":
			result, err = a.engine.paymentGateways(r.Context(), body.Username)
		case "/api/payment-methods":
			result, err = a.engine.paymentMethods(r.Context(), body.Username)
		case "/api/balance":
			result, err = a.engine.walletBalance(r.Context(), body.Username, body.Method)
		case "/api/balance/all":
			result = a.engine.allWalletBalances(r.Context())
		case "/api/order/prepare":
			result, err = a.engine.prepare(r.Context(), &Order{ID: body.ID, Username: body.Username, Meter: body.Meter, Amount: body.Amount, Method: body.Method})
		case "/api/order/pay":
			var target *Order
			target, err = a.engine.orderAttempt(body.ID, body.AttemptID, true)
			result = target
			if err == nil {
				result, err = a.engine.pay(r.Context(), target.ID, body.Total, body.PaymentPIN)
			}
		case "/api/order/otp", "/api/order/otp/resend":
			var target *Order
			target, err = a.engine.orderAttempt(body.ID, body.AttemptID, true)
			result = target
			if err == nil {
				result, err = a.engine.alloOTPAction(r.Context(), target.ID, body.ChallengeID, body.OTP, r.URL.Path == "/api/order/otp/resend")
			}
		case "/api/order/status":
			result, err = a.engine.reconcilePublic(r.Context(), body.ID)
		case "/api/order/close-unpaid":
			var target *Order
			target, err = a.engine.getOrder(body.ID)
			if err == nil {
				result, err = a.engine.closeUnpaidOrder(a.engine.orderView(target).AttemptID, body.NoDebitConfirmed)
			}
		case "/api/order/retry":
			var target *Order
			target, err = a.engine.orderAttempt(body.ID, body.AttemptID, false)
			result = target
			if err == nil {
				result, err = a.engine.retryOrder(r.Context(), target.ID)
			}
		case "/api/order/settings":
			if body.AccountDelay != nil {
				if err = a.engine.setAccountDelay(*body.AccountDelay); err != nil {
					break
				}
			}
			err = a.engine.setOrderFailurePolicy(body.HoldFailedOrders)
			result = M{"holdFailedOrders": body.HoldFailedOrders, "accountDelaySeconds": a.engine.store.read().AccountDelaySeconds}
		case "/api/gsheets/settings":
			result, err = a.engine.saveGoogleSheetsSettings(body.URL, body.Secret, body.Enabled)
		case "/api/gsheets/test":
			result, err = a.engine.testGoogleSheets(r.Context())
		case "/api/gsheets/sync-all":
			result, err = a.engine.syncAllOrdersToGoogleSheets(r.Context())
		case "/api/webhook/settings":
			result, err = a.engine.saveWebhookSettings(body.URL, body.Enabled)
		case "/api/webhook/rotate":
			result, err = a.engine.rotateWebhookSecret()
		case "/api/webhook/test":
			var event *WebhookEvent
			event, err = a.engine.queueWebhookTest()
			if err == nil {
				result = M{"id": event.ID, "queued": true}
			}
		case "/api/webhook/replay":
			var event *WebhookEvent
			event, err = a.engine.replayOrderWebhook(body.ID)
			if err == nil {
				result = M{"id": event.ID, "queued": true}
			}
		case "/api/webhook/retry":
			var event *WebhookEvent
			event, err = a.engine.retryWebhook(body.EventID)
			if err == nil {
				result = M{"id": event.ID, "queued": true}
			}
		case "/api/integration/settings":
			result, err = a.engine.saveIntegrationSettings(body.Enabled, body.PayEnabled, body.MaxTotal)
		case "/api/integration/auto-pay":
			result, err = a.engine.setIntegrationAutoPay(body.Enabled)
		case "/api/integration/allo-paylater":
			result, err = a.engine.setIntegrationAlloPayLater(body.Enabled)
		case "/api/integration/account":
			if body.AccountFailover != nil {
				result, err = a.engine.setPaymentAccount(body.Username, *body.AccountFailover)
			} else {
				result, err = a.engine.setPaymentAccount(body.Username)
			}
		case "/api/integration/rotate":
			result, err = a.engine.rotateIntegrationCredentials()
		default:
			fail(404, errors.New("endpoint tidak ditemukan"))
			return
		}
		if order, ok := result.(*Order); ok {
			result = a.engine.orderView(order)
		}
		if err != nil {
			failure := failureResponse(err, nil)
			failure["result"] = result
			jsonResponse(w, 400, failure)
			return
		}
		jsonResponse(w, 200, result)
	})
}
func setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: "pln_session", Value: value, Path: "/", MaxAge: maxAge, Expires: time.Now().Add(time.Duration(maxAge) * time.Second), HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteLaxMode})
}
