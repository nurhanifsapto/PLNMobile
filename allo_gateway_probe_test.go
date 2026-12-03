package main

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// Explicit opt-in. One read-only gateway catalogue request, no refresh, quote,
// debit, or vault writes. Output only Allo method names/codes, never account data.
func TestLiveAlloGatewayCatalogue(t *testing.T) {
	if os.Getenv("PLN_LIVE_ALLO_CATALOGUE") != "1" {
		t.Skip("manual gateway catalogue check")
	}
	s, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault unavailable")
	}
	e := probeEngine(t, s)
	var account *Account
	for _, a := range s.read().Accounts {
		if a.AccessExpiry > now()+60000 {
			account = a
			break
		}
	}
	if account == nil {
		t.Skip("no unexpired access session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := e.request(ctx, account, "GET", "/adamantium/v1/payment/gateway/list?product=PREPAID", nil, "access", true)
	if err != nil {
		t.Fatal("gateway catalogue request failed")
	}
	var walk func(any)
	walk = func(v any) {
		switch item := v.(type) {
		case map[string]any:
			if strings.Contains(strings.ToLower(str(item["code"])+str(item["name"])), "allo") {
				t.Logf("gateway code=%s name=%s", str(item["code"]), str(item["name"]))
			}
			for _, child := range item {
				walk(child)
			}
		case []any:
			for _, child := range item {
				walk(child)
			}
		}
	}
	walk(result)
}

// Read-only diagnosis for an existing order. Never refreshes or processes it.
func TestLiveAlloOrderBinding(t *testing.T) {
	id := os.Getenv("PLN_LIVE_DIAG_ORDER")
	if id == "" {
		t.Skip("manual existing-order diagnosis")
	}
	s, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault unavailable")
	}
	e := probeEngine(t, s)
	o, err := e.getOrder(id)
	if err != nil {
		t.Fatal("order unavailable")
	}
	a, err := e.account(o.Username)
	if err != nil || a.AccessExpiry <= now() {
		t.Fatal("active session unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	d, err := e.request(ctx, a, "GET", "/adamantium/v1/payment/balance/linkedgateway?pspID=ALLO-WALLET", nil, "access", true)
	if err != nil {
		t.Fatal("binding read failed")
	}
	b := object(d["data"])
	t.Logf("Allo binding: isBinded=%v readableBalance=%t", b["isBinded"] == true, b["amount"] != nil)
	t.Logf("Wallet balance covers this order: %t", b["amount"] != nil && num(b["amount"]) >= o.Total)
	t.Logf("PLN response cookies retained in isolated probe: %d", len(a.PLNCookies))
}

func TestLiveFailedOrderReadOnlyStatus(t *testing.T) {
	id := os.Getenv("PLN_LIVE_DIAG_ORDER")
	if id == "" {
		t.Skip("manual read-only status check")
	}
	s, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault unavailable")
	}
	e := probeEngine(t, s)
	o, err := e.getOrder(id)
	if err != nil || !isAlloSetupFailure(o) {
		t.Fatal("not a failed checkout")
	}
	a, err := e.account(o.Username)
	if err != nil || a.AccessExpiry <= now() {
		t.Fatal("active session unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := e.request(ctx, a, "POST", "/adamantium/v1/payment/secure/payment-check", M{"va": o.VA}, "access", true)
	if err != nil {
		t.Fatal("status read failed")
	}
	var inspect func(M, string)
	inspect = func(m M, path string) {
		keys := []string{}
		for key := range m {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		t.Logf("%s fields: %v", path, keys)
		for _, key := range []string{"status", "statusCode", "isProcessed", "paymentStatus", "transactionStatus", "responseCode", "code", "isExpired", "isPaid"} {
			v, ok := m[key]
			if !ok {
				continue
			}
			switch value := v.(type) {
			case bool:
				t.Logf("%s.%s=%t", path, key, value)
			case float64:
				if value >= 0 && value < 1000000000 {
					t.Logf("%s.%s=%v", path, key, value)
				}
			case string:
				for _, allowed := range []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "00", "01", "02", "03", "04", "05", "06", "07", "09", "200", "SUCCESS", "FAILED", "PENDING", "EXPIRED", "PAID", "UNPAID"} {
					if strings.EqualFold(value, allowed) {
						t.Logf("%s.%s=%s", path, key, allowed)
						break
					}
				}
			}
		}
		for _, key := range []string{"data", "paymentMethods", "status", "error"} {
			if child := object(m[key]); len(child) > 0 {
				inspect(child, path+"."+key)
			}
		}
	}
	inspect(d, "response")
	t.Logf("issuedTokenPresent=%t", findToken(object(d["data"])) != "")
}
