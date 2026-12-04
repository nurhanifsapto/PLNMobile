package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const plnBase = "https://connect-gateway.pln.co.id"
const appVersion = "8.1.4"

type APIError struct {
	Code         int
	Message      string
	Source       string
	UpstreamCode int
}

func (e *APIError) Error() string {
	source := e.Source
	if source == "" {
		source = "PLN"
	}
	if e.UpstreamCode != 0 {
		return fmt.Sprintf("%s HTTP %d (kode %d): %s", source, e.Code, e.UpstreamCode, e.Message)
	}
	return fmt.Sprintf("%s HTTP %d: %s", source, e.Code, e.Message)
}

type Engine struct {
	store               *Store
	http                *http.Client
	base                string
	locks               sync.Map
	webhookMu           sync.Mutex
	autoChecks          sync.Map
	webhookHTTP         *http.Client // Used only by local tests; production uses a pinned public-IP transport.
	webhookAllowPrivate bool
	diagnostics         *diagnosticLog
	gatewayMu           sync.Mutex
	gatewayCache        map[string]gatewayCacheEntry
}

func newEngine(s *Store) *Engine {
	return &Engine{store: s, base: plnBase, diagnostics: &diagnosticLog{path: filepath.Join(filepath.Dir(s.path), "payment-diagnostics.jsonl")}, http: &http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (e *Engine) lock(user string) func() {
	v, _ := e.locks.LoadOrStore(user, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}
func (e *Engine) account(user string) (*Account, error) {
	a := e.store.read().Accounts[user]
	if a == nil {
		return nil, errors.New("akun tidak ditemukan")
	}
	return a, nil
}
func marshal(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
func (e *Engine) request(ctx context.Context, a *Account, method, path string, body any, auth string, signed bool) (M, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, errors.New("path API tidak valid")
	}
	payload := []byte("{}")
	if body != nil {
		payload = marshal(body)
	}
	var reader io.Reader
	if method != "GET" {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.base+path, reader)
	if err != nil {
		return nil, err
	}
	// The native checkout wrapper sends JSON using chunked HTTP/1.1 bodies.
	if method == "POST" && (strings.HasPrefix(path, "/adamantium/v1/payment/secure/") || strings.HasPrefix(path, "/adamantium/v2/payment/secure/")) {
		req.ContentLength = -1
		req.TransferEncoding = []string{"chunked"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "Dart/3.9 (dart:io)")
	req.Header.Set("x-plnmobile-version", appVersion)
	req.Header.Set("x-plnmobile-token", a.MobileToken)
	req.Header.Set("x-device-info", fmt.Sprintf("A_%s_%s_%s_%s", str(a.Device["androidVersion"]), str(a.Device["buildNumber"]), str(a.Device["incremental"]), appVersion))
	if auth == "refresh" {
		req.Header.Set("Authorization", "Bearer "+a.Refresh)
	}
	if auth == "access" {
		token := a.Access
		if !strings.Contains(token, ".") {
			token = a.Refresh
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if signed {
		s := e.store.read()
		if s.Key == "" || s.Prefix == "" {
			return nil, errors.New("konfigurasi signature belum diimpor")
		}
		ts := fmt.Sprint(now())
		h := hmac.New(sha256.New, []byte(s.Key))
		h.Write([]byte(s.Prefix + "." + string(payload) + "." + ts))
		req.Header.Set("timestamp", ts)
		req.Header.Set("signature", hex.EncodeToString(h.Sum(nil)))
	}
	jar := newPLNCookieJar(req.URL, a.PLNCookies)
	if trace, ok := ctx.Value(orderTraceKey{}).(orderTrace); ok {
		mode := auth
		if auth == "access" && !strings.Contains(a.Access, ".") {
			mode = "refresh_fallback"
		}
		fields := M{"endpoint": diagnosticEndpoint(req.URL.Path), "appVersion": appVersion, "authMode": mode, "accessValid": a.AccessExpiry > now(), "refreshValid": a.RefreshExpiry > now()}
		if route := diagnosticCheckoutRoute(req.URL.Path); route != "" {
			fields["route"] = route
		}
		fields["sessionCookieCount"] = len(jar.Cookies(req.URL))
		fields["chunkedBody"] = req.ContentLength == -1
		if requestBody, ok := body.(M); ok {
			if selected := diagnosticMethod(str(requestBody["paymentMethodCode"])); selected != "" {
				fields["selectedMethod"] = selected
			}
		}
		e.diagnostic(trace.order, "request_auth", fields)
	}
	client := *e.http
	client.Jar = jar
	result, requestErr := doJSON(&client, req)
	if jar.changed {
		a.PLNCookies = jar.saved
		// Login may use a new account that has not been stored yet. Its caller
		// persists the whole account after successful authentication.
		if e.store.read().Accounts[a.Username] != nil {
			if err := e.store.update(func(s *State) error {
				if current := s.Accounts[a.Username]; current != nil {
					current.PLNCookies = a.PLNCookies
				}
				return nil
			}); err != nil {
				return result, errors.New("penyimpanan sesi PLN gagal; status request harus diperiksa sebelum mencoba lagi")
			}
		}
	}
	return result, requestErr
}
func doJSON(client *http.Client, req *http.Request) (result M, resultErr error) {
	return doJSONAccepted(client, req, nil)
}

// A small, endpoint-specific allowlist exposes provider control-flow responses
// (such as an OTP challenge) without treating HTTP failures as successful.
func doJSONAccepted(client *http.Client, req *http.Request, accepted map[int]bool) (result M, resultErr error) {
	started := time.Now()
	var data M
	httpStatus := 0
	trace, tracing := req.Context().Value(orderTraceKey{}).(orderTrace)
	provider := "PLN"
	if req.URL.Hostname() == "ipg.allobank.co.id" {
		provider = "Allo"
	}
	if tracing {
		trace.engine.diagnostic(trace.order, "http_start", M{"provider": provider, "endpoint": diagnosticEndpoint(req.URL.Path), "verb": req.Method})
		defer func() {
			fields := diagnosticResponse(data)
			fields["provider"], fields["endpoint"], fields["httpStatus"] = provider, diagnosticEndpoint(req.URL.Path), httpStatus
			fields["durationMs"], fields["error"] = time.Since(started).Milliseconds(), resultErr != nil
			if resultErr != nil {
				fields["errorCode"] = failureCode(resultErr, nil)
			}
			trace.engine.diagnostic(trace.order, "http_end", fields)
		}()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &Failure{Code: "UPSTREAM_UNAVAILABLE", Message: "koneksi upstream gagal atau timeout; status request belum pasti"}
	}
	defer resp.Body.Close()
	httpStatus = resp.StatusCode
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.New("respons upstream terputus")
	}
	if json.Unmarshal(b, &data) != nil {
		return nil, &APIError{Code: resp.StatusCode, Message: "respons bukan JSON"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{Code: resp.StatusCode, UpstreamCode: int(num(data["code"])), Message: upstreamMessage(data, "request ditolak")}
	}
	if accepted[int(num(data["code"]))] {
		return data, nil
	}
	if data["success"] == false || data["status"] == false {
		return nil, &APIError{Code: resp.StatusCode, UpstreamCode: int(num(data["code"])), Message: upstreamMessage(data, "upstream menolak operasi")}
	}
	if c := num(data["code"]); c != 0 && c != 200 {
		return nil, &APIError{Code: resp.StatusCode, UpstreamCode: int(c), Message: upstreamMessage(data, "operasi upstream belum berhasil")}
	}
	return data, nil
}

var sensitiveText = regexp.MustCompile(`https?://\S+|[A-Za-z0-9_-]{20,}(?:\.[A-Za-z0-9_-]+)*|\d{10,}`)

func upstreamMessage(data M, fallback string) string {
	for _, k := range []string{"message", "msg", "error"} {
		if s, ok := data[k].(string); ok && s != "" {
			s = sensitiveText.ReplaceAllString(s, "[disamarkan]")
			if len(s) > 240 {
				s = s[:240]
			}
			return s
		}
	}
	return fallback
}

func tokenExpiry(token string) int64 {
	p := strings.Split(token, ".")
	if len(p) != 3 {
		return 0
	}
	b, err := base64.RawURLEncoding.DecodeString(p[1])
	if err != nil {
		return 0
	}
	var m M
	_ = json.Unmarshal(b, &m)
	return num(m["exp"]) * 1000
}
func applyTokens(a *Account, d M) error {
	access := str(d["accessToken"])
	if access == "" {
		return errors.New("respons belum memuat sesi; selesaikan verifikasi akun di PLN")
	}
	a.Access = access
	if r := str(d["refreshToken"]); r != "" {
		a.Refresh = r
	}
	a.AccessExpiry = tokenExpiry(access)
	if n := num(d["accessTokenExpiresSec"]); n > 0 {
		a.AccessExpiry = now() + n*1000
	}
	if a.AccessExpiry == 0 {
		return errors.New("waktu kedaluwarsa access token tidak tersedia")
	}
	if n := num(d["refreshTokenExpiresMins"]); n > 0 {
		a.RefreshExpiry = now() + n*60000
	} else if r := tokenExpiry(a.Refresh); r > 0 {
		a.RefreshExpiry = r
	}
	a.Status = "ready"
	a.LastError = ""
	a.LastRefresh = now()
	a.NextRefresh = 0
	return nil
}

// Call with the account lock held. A rejected refresh never triggers PIN/OTP retries.
func (e *Engine) refresh(ctx context.Context, a *Account, force bool) error {
	if a.Status == "needs_login" || a.Refresh == "" || (a.RefreshExpiry > 0 && a.RefreshExpiry <= now()) {
		a.Status = "needs_login"
		a.LastError = "Sesi berakhir. Silakan login ulang."
		if err := e.store.update(func(s *State) error { s.Accounts[a.Username] = a; return nil }); err != nil {
			return err
		}
		return &Failure{Code: "SESSION_EXPIRED", Message: "sesi PLN habis; login PIN atau OTP diperlukan"}
	}
	if !force && a.AccessExpiry > now()+5*60000 {
		return nil
	}
	if !force && a.NextRefresh > now() {
		return errors.New("refresh sedang dijadwalkan ulang")
	}
	d, err := e.request(ctx, a, "POST", "/u/auth/v1/access-token", M{"refreshToken": a.Refresh}, "", true)
	if err == nil {
		err = applyTokens(a, object(d["data"]))
	}
	if err != nil {
		a.Status = "refresh_error"
		a.LastError = "Refresh gagal; akan dicoba lagi dalam 2 menit"
		a.NextRefresh = now() + 120000
		var api *APIError
		if errors.As(err, &api) && (api.Code == 401 || api.Code == 403) {
			a.Status = "needs_login"
			a.LastError = "Sesi ditolak. Silakan login ulang."
			err = &Failure{Code: "SESSION_EXPIRED", Message: "sesi PLN ditolak; login ulang diperlukan", Cause: err}
		}
	}
	saveErr := e.store.update(func(s *State) error { s.Accounts[a.Username] = a; return nil })
	if saveErr != nil {
		return saveErr
	}
	return err
}
func (e *Engine) pln(ctx context.Context, a *Account, method, path string, body any) (M, error) {
	auth := "access"
	if strings.Contains(path, "/auth/v1/me") || strings.HasPrefix(path, "/api/v1/meter/accounts") || strings.HasPrefix(path, "/api/v2/meter/account/") || strings.HasPrefix(path, "/api/v3/") || strings.HasPrefix(path, "/payment/api/v3/") {
		auth = "refresh"
	}
	if auth == "access" {
		if err := e.refresh(ctx, a, false); err != nil {
			return nil, err
		}
	}
	d, err := e.request(ctx, a, method, path, body, auth, true)
	// Only safe reads may be repeated automatically. Paid operations are never replayed.
	var api *APIError
	if method == "GET" && auth == "access" && errors.As(err, &api) && api.Code == 401 {
		if err = e.refresh(ctx, a, true); err == nil {
			return e.request(ctx, a, method, path, body, auth, true)
		}
	}
	return d, err
}
func (e *Engine) autoRefresh(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for user, a := range e.store.read().Accounts {
				if !a.AutoRefresh || a.Status == "needs_login" || a.AccessExpiry > now()+5*60000 || a.NextRefresh > now() {
					continue
				}
				unlock := e.lock(user)
				fresh, err := e.account(user)
				if err == nil && fresh.AutoRefresh {
					_ = e.refresh(ctx, fresh, false)
				}
				unlock()
			}
		}
	}
}
func newAccount(user string) *Account {
	return &Account{Username: user, AutoRefresh: true, Status: "needs_login", MobileToken: base64.StdEncoding.EncodeToString([]byte(randomID() + ":APA91b" + randomID() + randomID() + randomID())), Device: M{"deviceName": "Samsung SM-A525F", "androidVersion": "13", "buildNumber": "TP1A.220624.014", "incremental": randomID()[:16]}}
}
func (e *Engine) login(ctx context.Context, user, mode, secret, channel string) error {
	unlock := e.lock(user)
	defer unlock()
	a, err := e.account(user)
	if err != nil {
		a = newAccount(user)
	}
	additional := M{"fcmToken": a.MobileToken, "latitude": nil, "longitude": nil, "deviceName": a.Device["deviceName"], "devicePlatform": "android", "devicePlatformVersion": a.Device["androidVersion"], "plnMobileVersion": appVersion, "uuid": a.Device["incremental"]}
	path := "/u/user/v1/user/auth/"
	body := M{"phoneNumber": user}
	switch mode {
	case "request":
		path += "request-otp"
		if channel == "wa" {
			path += "-wa"
		}
		body["otpType"] = "LOGIN"
	case "otp":
		path += "login-otp"
		body["idToken"] = nil
		body["otp"] = secret
		body["otpType"] = "LOGIN"
		body["additional"] = additional
	case "pin":
		path += "validate-security-code"
		body["securityCode"] = secret
		body["ipAddress"] = ""
		body["additional"] = additional
	default:
		return errors.New("metode login tidak valid")
	}
	if err = e.store.update(func(s *State) error { s.Accounts[user] = a; return nil }); err != nil {
		return err
	}
	d, err := e.request(ctx, a, "POST", path, body, "", false)
	if err != nil {
		return err
	}
	if mode == "request" {
		return nil
	}
	if err = applyTokens(a, object(d["data"])); err != nil {
		return err
	}
	return e.store.update(func(s *State) error { s.Accounts[user] = a; return nil })
}
func pathEscape(v string) string { return url.PathEscape(v) }
