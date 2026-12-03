package main

import (
	"context"
	"net/mail"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// Explicit diagnostic opt-in: only profile, balance and catalogue reads. The
// probe's cookie writes go to a temporary vault, never the running server vault.
func TestLiveCompareAlloAccounts(t *testing.T) {
	if os.Getenv("PLN_COMPARE_ALLO_ACCOUNTS") != "1" {
		t.Skip("manual account comparison")
	}
	s, err := openStore("data/go/state.enc")
	if err != nil {
		t.Fatal("vault unavailable")
	}
	e := probeEngine(t, s)
	ids := []string{"9289be4b-85c7-4fcf-8bc4-3cf475e9157f", "26d35618-20eb-4c80-91e3-c70be5bd2b4a"}
	var previous *Account
	for _, id := range ids {
		o, err := e.getOrder(id)
		if err != nil {
			t.Fatal("comparison order unavailable")
		}
		a, err := e.account(o.Username)
		if err != nil {
			t.Fatal("comparison account unavailable")
		}
		label := "account ending " + a.Username[len(a.Username)-4:]
		t.Logf("%s: accessUnexpired=%t refreshUnexpired=%t cookieCount=%d", label, a.AccessExpiry > now(), a.RefreshExpiry > now(), len(a.PLNCookies))
		if previous != nil {
			t.Logf("accounts share mobile token=%t device profile=%t", a.MobileToken == previous.MobileToken, string(marshal(a.Device)) == string(marshal(previous.Device)))
		}
		previous = a
		if a.AccessExpiry <= now() || a.RefreshExpiry <= now() {
			t.Log("skip: no refresh permitted")
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		for _, check := range []struct{ name, path, auth string }{
			{"profile", "/u/auth/v1/me", "refresh"},
			{"balance", "/adamantium/v1/payment/balance/linkedgateway?pspID=ALLO-WALLET", "access"},
			{"catalogue", "/adamantium/v1/payment/gateway/list?product=PREPAID", "access"},
		} {
			r, err := e.request(ctx, a, "GET", check.path, nil, check.auth, true)
			if err != nil {
				t.Logf("%s %s failed, code=%s", label, check.name, failureCode(err, nil))
				continue
			}
			d := object(r["data"])
			if check.name == "profile" {
				normalize := func(v string) string {
					v = strings.TrimPrefix(v, "+")
					if strings.HasPrefix(v, "62") {
						return "0" + v[2:]
					}
					return v
				}
				t.Logf("%s profile: phonePresent=%t phoneMatchesAccount=%t", label, str(d["phone"]) != "", normalize(str(d["phone"])) == normalize(a.Username))
				for _, key := range []string{"email", "name"} {
					t.Logf("%s profile has_%s=%t", label, key, str(d[key]) != "")
				}
				_, emailErr := mail.ParseAddress(str(d["email"]))
				t.Logf("%s email syntax valid=%t email has outer whitespace=%t", label, emailErr == nil, str(d["email"]) != strings.TrimSpace(str(d["email"])))
				probeSafeFields(t, label+" profile", d)
			} else if check.name == "balance" {
				t.Logf("%s balance: linked=%t readable=%t covers5000=%t covers20000=%t", label, d["isBinded"] == true, d["amount"] != nil, d["amount"] != nil && num(d["amount"]) >= 5000, d["amount"] != nil && num(d["amount"]) >= 20000)
				probeSafeFields(t, label+" balance", d)
				phone := strings.TrimPrefix(str(d["phoneNumber"]), "+")
				if strings.HasPrefix(phone, "62") {
					phone = "0" + phone[2:]
				}
				t.Logf("%s Allo phone present=%t matches PLN account=%t", label, phone != "", phone == a.Username)
			} else {
				var walk func(any)
				walk = func(v any) {
					switch x := v.(type) {
					case map[string]any:
						code := strings.ToLower(str(x["code"]))
						if code == "allo-wallet" || code == "allo-paylater" {
							probeSafeFields(t, label+" "+code, x)
						}
						for _, child := range x {
							walk(child)
						}
					case []any:
						for _, child := range x {
							walk(child)
						}
					}
				}
				walk(r["data"])
			}
		}
		cancel()
	}
}

func probeSafeFields(t *testing.T, label string, m M) {
	keys := []string{}
	flags := M{}
	for k, v := range m {
		keys = append(keys, k)
		if b, ok := v.(bool); ok {
			flags[k] = b
		}
	}
	sort.Strings(keys)
	t.Logf("%s fields=%v flags=%s", label, keys, marshal(flags))
	for _, key := range []string{"verification_status", "verification_status_reason", "userVerificationStatus", "balanceType"} {
		if value, exists := m[key]; exists {
			text := str(value)
			if text == "" || regexp.MustCompile(`^[a-zA-Z0-9_ -]{1,60}$`).MatchString(text) {
				t.Logf("%s %s=%q", label, key, text)
			}
		}
	}
	if nested := object(m["detail"]); len(nested) > 0 {
		probeSafeFields(t, label+" detail", nested)
	}
}
