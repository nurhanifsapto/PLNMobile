package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestLiveExtrasReadOnlyProbe(t *testing.T) {
	if os.Getenv("PLN_LIVE_EXTRA") != "1" {
		t.Skip("manual read-only integration probe")
	}
	s, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault tidak dapat dibuka")
	}
	e := probeEngine(t, s)
	var a *Account
	for _, item := range s.read().Accounts {
		if item.RefreshExpiry > now() && item.AccessExpiry > now() {
			a = item
			break
		}
	}
	if a == nil {
		t.Skip("tidak ada sesi aktif")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()
	checks := []struct {
		name, method, path, auth string
		body                     any
	}{
		{"meters", "GET", "/api/v1/meter/accounts?include=users%2Cbilling&resync=false", "refresh", nil},
		{"activity", "POST", "/u/activity/v1/activity/transaction/activity", "access", M{"page": 0, "includes": "status", "is_active": false}},
		{"gateways", "GET", "/adamantium/v1/payment/gateway/list?product=PREPAID", "access", nil},
	}
	for _, check := range checks {
		result, err := e.request(ctx, a, check.method, check.path, check.body, check.auth, true)
		if err != nil {
			var api *APIError
			if errors.As(err, &api) {
				t.Logf("%s: HTTP %d / code %d", check.name, api.Code, api.UpstreamCode)
			} else {
				t.Logf("%s: transport error", check.name)
			}
			continue
		}
		keys := make([]string, 0, len(result))
		for key := range result {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		t.Logf("%s: HTTP 200, keys=%v, data-type=%s", check.name, keys, reflect.TypeOf(result["data"]))
		if items, ok := result["data"].([]any); ok {
			if len(items) == 0 {
				t.Logf("%s: data-items=0", check.name)
				continue
			}
			itemKeys := make([]string, 0)
			for key := range object(items[0]) {
				itemKeys = append(itemKeys, key)
			}
			sort.Strings(itemKeys)
			t.Logf("%s: data-items=%d, first-item-keys=%v", check.name, len(items), itemKeys)
			if check.name == "meters" {
				meter := str(object(items[0])["meter_id"])
				if meter != "" {
					quota, quotaErr := e.request(ctx, a, "GET", "/u/pp/v1/meter/denom-list?meterID="+url.QueryEscape(meter), nil, "access", true)
					if quotaErr != nil {
						t.Log("denom kWh: request gagal")
					} else if denoms, ok := quota["data"].([]any); ok && len(denoms) > 0 {
						t.Logf("denom kWh: items=%d, field-type=%T, has-value=%t", len(denoms), object(denoms[0])["kwh"], object(denoms[0])["kwh"] != nil)
					}
				}
			}
			if check.name == "activity" {
				hash := str(object(items[0])["hash"])
				if hash != "" {
					q := url.Values{"hash": {hash}, "include": {"status"}}
					detail, detailErr := e.request(ctx, a, "GET", "/u/activity/v1/activity/transaction/detail?"+q.Encode(), nil, "access", true)
					if detailErr != nil {
						var api *APIError
						if errors.As(detailErr, &api) {
							t.Logf("activity detail: HTTP %d / code %d", api.Code, api.UpstreamCode)
						} else {
							t.Log("activity detail: transport error")
						}
					} else {
						detailKeys := make([]string, 0)
						for key := range object(detail["data"]) {
							detailKeys = append(detailKeys, key)
						}
						sort.Strings(detailKeys)
						t.Logf("activity detail: HTTP 200, data-keys=%v", detailKeys)
					}
					invoiceHash := strings.ReplaceAll(hash, "-INQUIRY", "-TRANSACTION")
					invoiceURL := "https://connect-gateway.pln.co.id/api/v1/download/invoice-token?data=" + url.QueryEscape(invoiceHash)
					_, invoiceErr := e.invoicePDF(ctx, a.Username, invoiceURL)
					if invoiceErr != nil {
						t.Logf("invoice: %v", invoiceErr)
					} else {
						t.Log("invoice: PDF tersedia")
					}
				}
			}
			if check.name == "gateways" {
				codes := make([]string, 0, len(items))
				for _, item := range items {
					codes = append(codes, str(object(item)["code"]))
				}
				t.Logf("gateways: codes=%v", codes)
				methodKeys := make([]string, 0)
				if methods, ok := object(items[0])["paymentMethods"].([]any); ok && len(methods) > 0 {
					for key := range object(methods[0]) {
						methodKeys = append(methodKeys, key)
					}
					sort.Strings(methodKeys)
				}
				t.Logf("gateways: payment-method-keys=%v", methodKeys)
			}
		}
	}
}
