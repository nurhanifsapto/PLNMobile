package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// Optional live read-only probe. It logs only counts, HTTP status and field names.
func TestLivePostpaidReadOnlyProbe(t *testing.T) {
	if os.Getenv("PLN_LIVE_POSTPAID") != "1" {
		t.Skip("manual read-only postpaid probe")
	}
	store, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault tidak dapat dibuka")
	}
	e := newEngine(store)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for _, account := range store.read().Accounts {
		if account.Refresh == "" || account.RefreshExpiry <= now() {
			continue
		}
		meters, err := e.request(ctx, account, "GET", "/api/v1/meter/accounts?include=users%2Cbilling&resync=false", nil, "refresh", true)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				t.Logf("daftar meter: HTTP %d", apiErr.Code)
			} else {
				t.Log("daftar meter: request gagal")
			}
			continue
		}
		items, ok := meters["data"].([]any)
		if !ok {
			t.Log("daftar meter: bentuk data tidak dikenali")
			continue
		}
		postpaid := 0
		firstNumber := ""
		for _, item := range items {
			m := object(item)
			kind := strings.ToLower(str(m["type"]) + " " + str(m["meter_type"]))
			if !strings.Contains(kind, "postpaid") && !strings.Contains(kind, "pasca") {
				continue
			}
			postpaid++
			keys := make([]string, 0, len(m))
			for key := range m {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			t.Logf("field meter pascabayar=%v", keys)
			t.Logf("tipe identitas meter: id=%T, master_id=%T, meter_id=%T, number=%T", m["id"], m["master_id"], m["meter_id"], m["number"])
			number := str(m["number"])
			if !digits.MatchString(number) {
				number = str(m["meter_id"])
			}
			if digits.MatchString(number) && firstNumber == "" {
				firstNumber = number
			}
		}
		if firstNumber != "" {
			result, billErr := e.integrationPostpaidCheck(ctx, account.Username, firstNumber)
			if billErr != nil {
				var apiErr *APIError
				if errors.As(billErr, &apiErr) {
					t.Logf("cek tagihan via Go: HTTP %d", apiErr.Code)
				} else {
					t.Log("cek tagihan via Go: request gagal")
				}
			} else {
				keys := make([]string, 0, len(object(result["billing"])))
				for key := range object(result["billing"]) {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				t.Logf("cek tagihan via Go: HTTP 200, billing-keys=%v", keys)
				inner := object(result["billing"])["billing_data"]
				t.Logf("billing_data type=%T", inner)
				if values, ok := inner.([]any); ok && len(values) > 0 {
					itemKeys := make([]string, 0, len(object(values[0])))
					for key := range object(values[0]) {
						itemKeys = append(itemKeys, key)
					}
					sort.Strings(itemKeys)
					t.Logf("billing_data first-item-keys=%v", itemKeys)
				} else if values, ok := inner.(map[string]any); ok {
					itemKeys := make([]string, 0, len(values))
					for key := range values {
						itemKeys = append(itemKeys, key)
					}
					sort.Strings(itemKeys)
					t.Logf("billing_data keys=%v", itemKeys)
				}
			}
		}
		t.Logf("meter tersimpan=%d, terdeteksi pascabayar=%d", len(items), postpaid)
		return
	}
	t.Skip("tidak ada sesi PLN aktif")
}

// Optional read-only check of the actual prepaid denominations for one saved order.
func TestLivePrepaidDenominationsReadOnlyProbe(t *testing.T) {
	if os.Getenv("PLN_LIVE_DENOMINATIONS") != "1" {
		t.Skip("manual read-only denomination probe")
	}
	store, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault tidak dapat dibuka")
	}
	e := newEngine(store)
	state := store.read()
	for _, saved := range state.Orders {
		order := saved.Order
		account := state.Accounts[order.Username]
		if account == nil || account.AccessExpiry <= now() || !digits.MatchString(order.Meter) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		response, probeErr := e.request(ctx, account, "GET", "/u/pp/v1/meter/denom-list?meterID="+url.QueryEscape(order.Meter), nil, "access", true)
		cancel()
		if probeErr != nil {
			var apiErr *APIError
			if errors.As(probeErr, &apiErr) {
				t.Logf("daftar nominal PLN: HTTP %d", apiErr.Code)
			} else {
				t.Log("daftar nominal PLN: request gagal")
			}
			return
		}
		amounts := []int64{}
		limited := []int64{}
		if entries, ok := response["data"].([]any); ok {
			for _, item := range entries {
				entry := object(item)
				if amount := num(entry["denom"]); amount > 0 {
					amounts = append(amounts, amount)
					if entry["isOnlySplu"] == true {
						limited = append(limited, amount)
					}
				}
			}
		}
		sort.Slice(amounts, func(i, j int) bool { return amounts[i] < amounts[j] })
		t.Logf("nominal dari PLN untuk satu meter prabayar: %v; khusus SPLU: %v", amounts, limited)
		return
	}
	t.Skip("tidak ada sesi aktif dengan meter order yang valid")
}
