package main

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"
)

// Read-only probe for the endpoints PLN Mobile 8.1.4 carries that this app
// does not call yet (see docs/APK-8.1.4.md). Run from the app folder with the
// server stopped:
//
//	PLN_LIVE_814=1 go test -run TestLiveAPK814ReadOnlyProbe -v .
//
// It only sends GETs with an existing session: no order, no debit, no refresh.
// Catalogue entries are logged with code, active, linked and fee; nothing from
// the account or the customer is printed.
func TestLiveAPK814ReadOnlyProbe(t *testing.T) {
	if os.Getenv("PLN_LIVE_814") != "1" {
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
	checks := []struct{ name, path string }{
		{"payment-version", "/adamantium/v1/payment/payment-version?product=PREPAID"},
		{"harga-coret", "/adamantium/v1/payment/harga-coret?pspID=ALLO-WALLET"},
		{"gateways", paymentGatewayPath},
	}
	for _, check := range checks {
		result, err := e.request(ctx, a, "GET", check.path, nil, "access", true)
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
		if check.name == "payment-version" {
			dataKeys := make([]string, 0)
			for key := range object(result["data"]) {
				dataKeys = append(dataKeys, key)
			}
			sort.Strings(dataKeys)
			t.Logf("%s: data-keys=%v", check.name, dataKeys)
		}
		if check.name == "gateways" {
			for _, m := range gatewayMethods(result) {
				t.Logf("gateway %s: activeKnown=%t active=%t linkedKnown=%t linked=%t feeKnown=%t fee=%d description=%q", m.Code, m.ActiveKnown, m.Active, m.LinkedKnown, m.Linked, m.FeeKnown, m.Fee, m.Description)
			}
		}
	}
}
