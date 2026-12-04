package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PLN Mobile's payment-method catalogue: PaymentApi.getGatewayMicro in APK
// 8.1.1, parsed by GatewayItemModel.fromMicroservice. The app greys a method
// out when isActive is false and shows description as the reason; fee is the
// admin fee PLN adds for that method. Reading it before push-order keeps an
// order PLN would never let the app pay from ever being quoted.
const paymentGatewayPath = "/adamantium/v1/payment/gateway/list?product=PREPAID"

const gatewayCatalogueTTL = 60 * time.Second

type gatewayMethod struct {
	Code        string
	Name        string
	Description string
	Active      bool
	ActiveKnown bool
	Linked      bool
	LinkedKnown bool
	Fee         int64
	FeeKnown    bool
}

type gatewayCacheEntry struct {
	at      int64
	methods []gatewayMethod
}

func normalizeGatewayCode(code string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), "_", "-"))
}

func gatewayCodeFor(method string) string { return normalizeGatewayCode(methods[method]) }

// methodForGatewayCode maps a PLN gateway code back to the dashboard/H2H method key.
func methodForGatewayCode(code string) string {
	code = normalizeGatewayCode(code)
	for method, known := range methods {
		if normalizeGatewayCode(known) == code {
			return method
		}
	}
	return ""
}

func gatewayNumber(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, false
		}
		return int64(f), true
	}
	return 0, false
}

func gatewayBool(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1", "yes", "y", "active":
			return true, true
		case "false", "0", "no", "n", "inactive":
			return false, true
		}
	case float64:
		return t != 0, true
	case int:
		return t != 0, true
	case int64:
		return t != 0, true
	}
	return false, false
}

func firstKey(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v, true
		}
	}
	return nil, false
}

// gatewayMethods flattens the catalogue: groups carry paymentMethods (micro
// service) or gateways (v3); a method entry is any object with a code plus an
// availability or fee field, in camelCase or snake_case.
func gatewayMethods(d map[string]any) []gatewayMethod {
	var out []gatewayMethod
	var walk func(v any)
	walk = func(v any) {
		switch item := v.(type) {
		case map[string]any:
			code := str(item["code"])
			active, hasActive := firstKey(item, "isActive", "is_active", "is_clickable", "isClickable")
			linked, hasLinked := firstKey(item, "isLinked", "is_linked")
			fee, hasFee := firstKey(item, "fee", "admin_fee", "adminFee")
			if code != "" && (hasActive || hasLinked || hasFee) {
				entry := gatewayMethod{Code: normalizeGatewayCode(code), Name: str(item["name"]), Description: strings.TrimSpace(str(item["description"]))}
				if hasActive {
					entry.Active, entry.ActiveKnown = gatewayBool(active)
				}
				if hasLinked {
					entry.Linked, entry.LinkedKnown = gatewayBool(linked)
				}
				if hasFee {
					entry.Fee, entry.FeeKnown = gatewayNumber(fee)
				}
				out = append(out, entry)
			}
			for _, key := range []string{"paymentMethods", "gateways", "data", "items", "list"} {
				if child, ok := item[key]; ok {
					walk(child)
				}
			}
		case []any:
			for _, child := range item {
				walk(child)
			}
		case []map[string]any:
			for _, child := range item {
				walk(child)
			}
		}
	}
	walk(d["data"])
	return out
}

func (e *Engine) gatewayCatalogue(ctx context.Context, a *Account) ([]gatewayMethod, error) {
	e.gatewayMu.Lock()
	cached, ok := e.gatewayCache[a.Username]
	e.gatewayMu.Unlock()
	if ok && now()-cached.at < gatewayCatalogueTTL.Milliseconds() {
		return cached.methods, nil
	}
	d, err := e.pln(ctx, a, "GET", paymentGatewayPath, nil)
	if err != nil {
		return nil, err
	}
	list := gatewayMethods(d)
	e.gatewayMu.Lock()
	if e.gatewayCache == nil {
		e.gatewayCache = map[string]gatewayCacheEntry{}
	}
	e.gatewayCache[a.Username] = gatewayCacheEntry{at: now(), methods: list}
	e.gatewayMu.Unlock()
	return list, nil
}

// paymentMethodAvailability returns the catalogue entry for method, or nil when
// PLN does not list it. The error is the catalogue request itself failing.
func (e *Engine) paymentMethodAvailability(ctx context.Context, a *Account, method string) (*gatewayMethod, error) {
	list, err := e.gatewayCatalogue(ctx, a)
	if err != nil {
		return nil, err
	}
	want := gatewayCodeFor(method)
	for i := range list {
		if list[i].Code == want {
			entry := list[i]
			return &entry, nil
		}
	}
	return nil, nil
}

func walletMethod(method string) bool {
	return method == "ALLOWALLET" || method == "ALLOPAYLATER" || method == "MOTIONPAY"
}

// paymentMethodFailure is the Failure prepare returns for a catalogue entry PLN
// Mobile would grey out, or nil when the app would let the method be used. A
// wallet that is not linked is an account matter, so failover may try the next
// account; a method PLN switched off is the same from every account.
func paymentMethodFailure(method string, entry *gatewayMethod) error {
	if entry == nil {
		return nil
	}
	name := entry.Name
	if name == "" {
		name = method
	}
	reason := entry.Description
	if entry.LinkedKnown && !entry.Linked && (walletMethod(method) || (entry.ActiveKnown && !entry.Active)) {
		msg := fmt.Sprintf("%s belum tertaut pada akun PLN ini", name)
		if reason != "" {
			msg += ": " + reason
		}
		return &Failure{Code: "PAYMENT_METHOD_NOT_LINKED", Message: msg}
	}
	if entry.ActiveKnown && !entry.Active {
		msg := fmt.Sprintf("PLN Mobile menonaktifkan %s untuk pembelian ini", name)
		if reason != "" {
			msg += ": " + reason
		}
		return &Failure{Code: "PAYMENT_METHOD_UNAVAILABLE", Message: msg}
	}
	return nil
}

// paymentMethodCatalogue is the catalogue as the dashboard and H2H /check show it.
func (e *Engine) paymentMethodCatalogue(ctx context.Context, a *Account) ([]M, error) {
	list, err := e.gatewayCatalogue(ctx, a)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, entry := range list {
		item := M{"code": entry.Code, "name": entry.Name}
		if method := methodForGatewayCode(entry.Code); method != "" {
			item["method"] = method
		}
		if entry.ActiveKnown {
			item["active"] = entry.Active
		}
		if entry.LinkedKnown {
			item["linked"] = entry.Linked
		}
		if entry.FeeKnown {
			item["fee"] = entry.Fee
		}
		if entry.Description != "" {
			item["description"] = entry.Description
		}
		out = append(out, item)
	}
	return out, nil
}

func (e *Engine) paymentMethods(ctx context.Context, username string) (M, error) {
	return e.withAccount(ctx, username, func(a *Account) (M, error) {
		list, err := e.paymentMethodCatalogue(ctx, a)
		if err != nil {
			return nil, err
		}
		return M{"checkedAt": now(), "methods": list}, nil
	})
}

// quotedGatewayCode is the gateway PLN bound to the order in a check-fee
// response; empty when the response names none, or one this app does not know.
func quotedGatewayCode(d map[string]any) string {
	pm := object(d["paymentMethods"])
	for _, v := range []string{str(pm["code"]), str(pm["paymentMethodCode"]), str(d["paymentMethodCode"]), str(d["gatewayCode"])} {
		if v != "" {
			return normalizeGatewayCode(diagnosticMethod(v))
		}
	}
	return ""
}
