package main

import (
	"context"
	"errors"
	"net/url"
	"sort"
)

// The denomination endpoint supplies the monthly purchase quota, not meter credit.
func (e *Engine) purchaseQuota(ctx context.Context, a *Account, meter string) (M, error) {
	d, err := e.pln(ctx, a, "GET", "/u/pp/v1/meter/denom-list?meterID="+url.QueryEscape(meter), nil)
	if err != nil {
		return nil, err
	}
	list, ok := d["data"].([]any)
	if !ok {
		return nil, errors.New("daftar nominal PLN tidak tersedia")
	}
	denoms := []M{}
	for _, item := range list {
		m := object(item)
		amount := num(m["denom"])
		if amount > 0 {
			denoms = append(denoms, M{"code": integrationProductCode(amount), "amount": amount, "kwh": m["kwh"], "onlySplu": m["isOnlySplu"] == true})
		}
	}
	q := M{"available": true, "checkedAt": now(), "denominations": denoms}
	for _, key := range []string{"kwhMax", "kwhPakai", "kwhSisa", "messageLimit", "messageDenom"} {
		if d[key] != nil {
			q[key] = d[key]
		}
	}
	return q, nil
}

func (e *Engine) meterWithQuota(ctx context.Context, a *Account, meter string) (M, error) {
	m, err := e.meter(ctx, a, meter)
	if err != nil {
		return nil, err
	}
	canonical := str(m["meter_id"])
	if !digits.MatchString(canonical) {
		canonical = meter
	}
	q, err := e.purchaseQuota(ctx, a, canonical)
	if err != nil {
		q = M{"available": false, "message": "Limit pembelian belum dapat dibaca. Coba cek pelanggan lagi.", "checkedAt": now()}
	} else {
		filterQuota(q, m["is_splu"] == true)
	}
	m["purchaseQuota"] = q
	return m, nil
}

func filterQuota(q M, isSplu bool) {
	filtered := []M{}
	seen := map[int64]bool{}
	for _, d := range q["denominations"].([]M) {
		amount := num(d["amount"])
		if (isSplu || d["onlySplu"] != true) && !seen[amount] {
			filtered = append(filtered, d)
			seen[amount] = true
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return num(filtered[i]["amount"]) < num(filtered[j]["amount"]) })
	var largest int64
	if len(filtered) > 0 {
		largest = num(filtered[len(filtered)-1]["amount"])
	}
	q["denominations"], q["maxDenomination"] = filtered, largest
}

func (e *Engine) updatePostPurchaseQuota(ctx context.Context, a *Account, o *Order) {
	meter := str(o.MeterData["meter_id"])
	if !digits.MatchString(meter) {
		meter = o.Meter
	}
	q, err := e.purchaseQuota(ctx, a, meter)
	if err != nil {
		o.PostPurchaseQuota = M{"available": false, "checkedAt": now(), "message": "Pembelian berhasil. Limit terbaru belum dapat dibaca; klik Perbarui limit."}
		return
	}
	filterQuota(q, o.MeterData["is_splu"] == true)
	o.PostPurchaseQuota = q
}
