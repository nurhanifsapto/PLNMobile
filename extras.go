package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var meterAccountID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func (e *Engine) withAccount(ctx context.Context, username string, fn func(*Account) (M, error)) (M, error) {
	unlock := e.lock(username)
	defer unlock()
	a, err := e.account(username)
	if err != nil {
		return nil, err
	}
	return fn(a)
}

func (e *Engine) meterAccounts(ctx context.Context, username string) (M, error) {
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		return e.pln(ctx, a, "GET", "/api/v1/meter/accounts?include=users%2Cbilling&resync=false", nil)
	})
}

func (e *Engine) addMeterAccount(ctx context.Context, username, number, name string) (M, error) {
	if !digits.MatchString(number) {
		return nil, errors.New("nomor meter harus 10–15 digit")
	}
	if len(name) > 80 {
		return nil, errors.New("nama meter terlalu panjang")
	}
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		return e.pln(ctx, a, "POST", "/api/v1/meter/accounts", M{"number": number, "name": strings.TrimSpace(name), "latitude": nil, "longitude": nil})
	})
}

func (e *Engine) deleteMeterAccount(ctx context.Context, username, id string) (M, error) {
	if !meterAccountID.MatchString(id) {
		return nil, errors.New("ID meter tidak valid")
	}
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		return e.pln(ctx, a, "DELETE", "/api/v1/meter/accounts/"+url.PathEscape(id), nil)
	})
}

func (e *Engine) meterBilling(ctx context.Context, username, number string) (M, error) {
	_, billing, err := e.postpaidBilling(ctx, username, number)
	return billing, err
}

// PLN billing uses the saved meter account's ID, not its customer number.
func (e *Engine) postpaidBilling(ctx context.Context, username, number string) (M, M, error) {
	if !digits.MatchString(number) {
		return nil, nil, &Failure{Code: "METER_INVALID", Message: "nomor meter tidak valid"}
	}
	unlock := e.lock(username)
	defer unlock()
	account, err := e.account(username)
	if err != nil {
		return nil, nil, err
	}
	list, err := e.pln(ctx, account, "GET", "/api/v1/meter/accounts?include=users%2Cbilling&resync=false", nil)
	if err != nil {
		return nil, nil, err
	}
	items, ok := list["data"].([]any)
	if !ok {
		return nil, nil, errors.New("daftar meter PLN belum tersedia")
	}
	for _, item := range items {
		meter := object(item)
		if str(meter["number"]) != number && str(meter["meter_id"]) != number {
			continue
		}
		kind := strings.ToLower(str(meter["meter_type"]) + " " + str(meter["type"]))
		if !strings.Contains(kind, "postpaid") && !strings.Contains(kind, "pasca") {
			return nil, nil, &Failure{Code: "METER_TYPE_MISMATCH", Message: "meter ini bukan pascabayar"}
		}
		id := str(meter["id"])
		if numericID := num(meter["id"]); numericID > 0 {
			id = strconv.FormatInt(numericID, 10)
		}
		if !meterAccountID.MatchString(id) {
			return nil, nil, errors.New("ID meter tersimpan tidak tersedia")
		}
		billing, err := e.pln(ctx, account, "GET", "/api/v2/meter/account/"+url.PathEscape(id)+"/billing", nil)
		return meter, billing, err
	}
	return nil, nil, &Failure{Code: "POSTPAID_METER_NOT_SAVED", Message: "meter belum tersimpan di akun PLN; tambahkan melalui Data PLN dahulu"}
}

func (e *Engine) plnActivity(ctx context.Context, username, number string, page int) (M, error) {
	if number != "" && !digits.MatchString(number) {
		return nil, errors.New("nomor meter tidak valid")
	}
	if page < 0 || page > 100 {
		return nil, errors.New("halaman riwayat tidak valid")
	}
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		p := page + 1
		body := M{"page": p, "limit": 10, "includes": "status", "is_active": false}
		if number != "" {
			body["number"] = number
		}
		path := fmt.Sprintf("/u/activity/v1/activity/transaction/activity?page=%d&limit=10", p)
		res, err := e.pln(ctx, a, "POST", path, body)
		if err != nil {
			// Fallback to PLN Mobile 8.1.1 v2 activity history endpoint.
			v2Body := M{"page": p, "number": 10, "isEnded": true}
			if number != "" {
				v2Body["number"] = number
			}
			if v2Res, v2Err := e.pln(ctx, a, "POST", "/u/activity/v2/activity/history", v2Body); v2Err == nil {
				return v2Res, nil
			}
			return nil, err
		}
		return res, nil
	})
}

func (e *Engine) plnActivityDetail(ctx context.Context, username, hash string) (M, error) {
	if hash == "" || len(hash) > 180 || strings.ContainsAny(hash, "\\/?&#") {
		return nil, errors.New("hash transaksi tidak valid")
	}
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		q := url.Values{"hash": {hash}, "include": {"status"}}
		return e.pln(ctx, a, "GET", "/u/activity/v1/activity/transaction/detail?"+q.Encode(), nil)
	})
}

func (e *Engine) paymentGateways(ctx context.Context, username string) (M, error) {
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		return e.pln(ctx, a, "GET", "/adamantium/v1/payment/gateway/list?product=PREPAID", nil)
	})
}

// Invoice URLs originate from PLN activity data. Restrict every download to the
// known invoice endpoint and never follow redirects carrying account headers.
func invoicePath(raw string) (string, error) {
	if len(raw) > 4096 {
		return "", errors.New("tautan faktur terlalu panjang")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != "connect-gateway.pln.co.id" || u.Port() != "" || u.User != nil || u.Path != "/api/v1/download/invoice-token" {
		return "", errors.New("tautan faktur bukan dari PLN")
	}
	if u.Query().Get("data") == "" {
		return "", errors.New("data faktur belum tersedia")
	}
	return u.RequestURI(), nil
}

func (e *Engine) invoiceForHash(ctx context.Context, username, hash string) ([]byte, error) {
	if hash == "" || len(hash) > 180 || strings.ContainsAny(hash, "\\/?&#") {
		return nil, errors.New("hash transaksi tidak valid")
	}
	transactionHash := strings.ReplaceAll(hash, "-INQUIRY", "-TRANSACTION")
	link := plnBase + "/api/v1/download/invoice-token?data=" + url.QueryEscape(transactionHash)
	return e.invoicePDF(ctx, username, link)
}

func (e *Engine) invoicePDF(ctx context.Context, username, rawURL string) ([]byte, error) {
	path, err := invoicePath(rawURL)
	if err != nil {
		return nil, err
	}
	unlock := e.lock(username)
	defer unlock()
	a, err := e.account(username)
	if err != nil {
		return nil, err
	}
	if err = e.refresh(ctx, a, false); err != nil {
		return nil, err
	}
	// This endpoint serves PDF bytes, so the JSON request helper cannot be used.
	req, err := http.NewRequestWithContext(ctx, "GET", e.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/pdf")
	req.Header.Set("User-Agent", "Dart/3.9 (dart:io)")
	req.Header.Set("x-plnmobile-version", appVersion)
	req.Header.Set("x-plnmobile-token", a.MobileToken)
	req.Header.Set("Authorization", "Bearer "+a.Access)
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, errors.New("unduh faktur gagal atau timeout")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("PLN belum menyediakan faktur (HTTP %d)", resp.StatusCode)
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "pdf") {
		return nil, errors.New("respons faktur bukan PDF")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(b) > 8<<20 || len(b) < 5 || string(b[:5]) != "%PDF-" {
		return nil, errors.New("file faktur tidak valid atau terlalu besar")
	}
	return b, nil
}
