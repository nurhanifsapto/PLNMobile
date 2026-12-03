package main

import "net/url"

// PaymentApi in PLN Mobile 8.1.1 (arm64 Flutter AOT). The secure flow mixes
// versions; push-order and confirm-payment remain v1. See docs/APK-8.1.1.md.
const (
	checkoutRevision      = "811-customer-id"
	plnPushOrderPath      = "/adamantium/v1/payment/secure/inquiry/push-order"
	plnCheckFeePath       = "/adamantium/v2/payment/secure/inquiry/check-fee"
	plnConfirmPaymentPath = "/adamantium/v1/payment/secure/confirm-payment"
	plnProcessPath        = "/adamantium/v2/payment/secure/inquiry/process"
)

func plnConfirmURL(reference string) string {
	// PaymentPage passes nullable device coordinates. Dart interpolation sends
	// the literal "null" when location is unavailable. This server has no GPS.
	return plnConfirmPaymentPath + "?orderID=" + url.QueryEscape(reference) + "&latitude=null&longitude=null"
}

func orderCustomerID(o *Order) (string, bool) {
	if o == nil {
		return "", false
	}
	if id := str(o.MeterData["meter_id"]); digits.MatchString(id) {
		return id, id != o.Meter
	}
	return o.Meter, false
}

func orderMeterIdentities(o *Order) []string {
	if o == nil {
		return nil
	}
	ids := []string{}
	add := func(v string) {
		if v == "" {
			return
		}
		for _, existing := range ids {
			if existing == v {
				return
			}
		}
		ids = append(ids, v)
	}
	add(o.Meter)
	if id := str(o.MeterData["meter_id"]); digits.MatchString(id) {
		add(id)
	}
	if no := str(o.MeterData["meter_no"]); digits.MatchString(no) {
		add(no)
	}
	return ids
}

func orderSameMeter(a, b *Order) bool {
	for _, x := range orderMeterIdentities(a) {
		for _, y := range orderMeterIdentities(b) {
			if x == y {
				return true
			}
		}
	}
	return false
}
