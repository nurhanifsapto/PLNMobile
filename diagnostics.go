package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const diagnosticMaxBytes = 2 << 20

type diagnosticLog struct {
	mu        sync.Mutex
	path      string
	lastError string
}

type orderTraceKey struct{}
type orderTrace struct {
	engine *Engine
	order  *Order
}

func (e *Engine) traceOrder(ctx context.Context, o *Order) context.Context {
	return context.WithValue(ctx, orderTraceKey{}, orderTrace{e, o})
}

// All fields below are explicitly selected. Never log raw headers, request bodies,
// response bodies, URLs, provider messages, customer identifiers, or credentials.
func (e *Engine) diagnostic(o *Order, event string, fields M) {
	if e.diagnostics == nil {
		return
	}
	entry := M{"at": now(), "event": event}
	if o != nil {
		entry["attemptId"], entry["transactionNo"] = o.ID, o.TransactionNo
		entry["status"], entry["stage"] = o.Status, o.PaymentStage
		entry["method"] = o.Method
	}
	for k, v := range fields {
		entry[k] = v
	}
	e.diagnostics.append(entry)
}

func (d *diagnosticLog) append(entry M) {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := os.MkdirAll(filepath.Dir(d.path), 0700)
	if err == nil {
		if info, statErr := os.Stat(d.path); statErr == nil && info.Size() >= diagnosticMaxBytes {
			if removeErr := os.Remove(d.path + ".1"); removeErr != nil && !os.IsNotExist(removeErr) {
				err = removeErr
			}
			if err == nil {
				err = os.Rename(d.path, d.path+".1")
			}
		}
	}
	if err == nil {
		var file *os.File
		file, err = os.OpenFile(d.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			err = json.NewEncoder(file).Encode(entry)
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		if d.lastError == "" {
			log.Print("Diagnostik pembayaran tidak dapat ditulis; alur pembayaran tetap berjalan.")
		}
		d.lastError = "Catatan diagnostik tidak dapat ditulis. Periksa disk dan izin folder data."
	} else {
		d.lastError = ""
	}
}

func (d *diagnosticLog) read(transactionNo string) ([]M, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries := []M{}
	readError := d.lastError
	for _, path := range []string{d.path + ".1", d.path} {
		file, err := os.Open(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			readError = "Catatan diagnostik tidak dapat dibaca."
			continue
		}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			var entry M
			if json.Unmarshal(scanner.Bytes(), &entry) == nil && (transactionNo == "" || str(entry["transactionNo"]) == transactionNo) {
				entries = append(entries, entry)
				if len(entries) > 200 {
					entries = entries[1:]
				}
			}
		}
		if scanner.Err() != nil {
			readError = "Sebagian catatan diagnostik tidak dapat dibaca."
		}
		_ = file.Close()
	}
	return entries, readError
}

func (e *Engine) diagnosticsReport(identifier string) (M, error) {
	s := e.store.read()
	transactionNo := ""
	if identifier != "" {
		o := integrationOrderByIdentifier(s, identifier)
		if o == nil {
			return nil, errors.New("order tidak ditemukan")
		}
		transactionNo = rootOrder(s, o).TransactionNo
	}
	orders := []*Order{}
	for _, saved := range s.Orders {
		if saved.RetryOf == "" && (transactionNo == "" || saved.TransactionNo == transactionNo) {
			orders = append(orders, orderView(s, storedOrder(saved)))
		}
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].Created > orders[j].Created })
	if len(orders) > 30 {
		orders = orders[:30]
	}
	summary := []M{}
	for _, o := range orders {
		item := M{"id": o.ID, "transactionNo": o.TransactionNo, "created": o.Created, "updated": o.Updated, "status": o.Status, "stage": o.PaymentStage, "errorCode": o.ErrorCode, "total": o.Total, "method": o.Method, "source": map[bool]string{true: "h2h", false: "dashboard"}[o.ExternalRef != ""], "autoPayOnCreate": o.AutoPayOnCreate, "autoPayAttempted": o.AutoPayAttempted, "attemptCount": len(o.Attempts), "paymentTarget": diagnosticPaymentTarget(o.PaymentURL), "tokenPresent": findToken(o.Receipt) != ""}
		var latest *WebhookEvent
		for _, event := range s.WebhookEvents {
			if event.OrderID == o.ID && (latest == nil || event.Created > latest.Created) {
				latest = event
			}
		}
		if latest != nil {
			item["webhook"] = M{"created": latest.Created, "attempts": latest.Attempts, "httpStatus": latest.LastStatus, "deliveredAt": latest.DeliveredAt}
		}
		summary = append(summary, item)
	}
	entries, readError := e.diagnostics.read(transactionNo)
	return M{"checkedAt": now(), "orders": summary, "events": entries, "diagnosticError": readError, "autoPayEnabled": s.Integration.AutoPayEnabled, "forceAlloPayLater": s.Integration.ForceAlloPayLater, "maxTotal": s.Integration.MaxTotal}, nil
}

func diagnosticPaymentTarget(raw string) string {
	if raw == "" {
		return "none"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return "invalid"
	}
	if u.Host == "connect-gateway.pln.co.id" && u.RawQuery == "" && u.Fragment == "" {
		switch u.Path {
		case "/u/webview/payment-check/failed":
			return "pln_failed"
		case "/u/webview/payment-check/expired":
			return "pln_expired"
		}
	}
	if u.Host == "ipg.allobank.co.id" {
		return "allo_checkout"
	}
	return "other_https"
}

func diagnosticCheckoutRoute(path string) string {
	switch path {
	case plnPushOrderPath, plnCheckFeePath, plnConfirmPaymentPath, plnProcessPath, "/adamantium/v1/payment/secure/payment-check":
		return path
	}
	return ""
}

func diagnosticEndpoint(path string) string {
	for _, suffix := range []string{"inquiry/push-order", "inquiry/check-fee", "confirm-payment", "inquiry/process", "payment-generate", "payment-verification", "payment-order-confirm", "paylater-repayment-plan", "payment-h5", "payment-status-h5", "payment-check", "denom-list", "linkedgateway", "access-token", "/me"} {
		if strings.HasSuffix(path, suffix) {
			return strings.TrimPrefix(suffix, "/")
		}
	}
	if strings.Contains(path, "/accounts/check/") {
		return "meter_check"
	}
	if strings.Contains(path, "/transactions/detail/") || strings.HasSuffix(path, "/transaction/detail") {
		return "transaction_detail"
	}
	return "other"
}

func diagnosticResponse(data M) M {
	fields := M{}
	// Numeric protocol codes are retained; arbitrary strings and provider messages are not.
	if code := num(data["code"]); code > 0 && code < 1000000000 {
		fields["providerCode"] = code
	}
	for _, key := range []string{"success", "status"} {
		if value, ok := data[key].(bool); ok {
			fields["provider_"+key] = value
		}
	}
	d := object(data["data"])
	if raw, ok := d["url"].(string); ok && raw != "" {
		fields["paymentTarget"] = diagnosticPaymentTarget(raw)
	} else if raw, ok := data["url"].(string); ok && raw != "" {
		fields["paymentTarget"] = diagnosticPaymentTarget(raw)
	}
	for _, key := range []string{"inquiryHash", "referenceOrderId", "nonceCode", "accessToken"} {
		if _, exists := d[key]; exists {
			fields["has_"+key] = str(d[key]) != ""
		}
	}
	for _, key := range []string{"totalAmount", "totalTagihan", "transactionAmount"} {
		if value := num(d[key]); value > 0 && value <= 10000000 {
			fields[key] = value
		}
	}
	if method := object(d["paymentMethods"]); len(method) > 0 {
		fields["hasPaymentMethods"] = true
		if value := num(method["totalAmount"]); value > 0 && value <= 10000000 {
			fields["methodTotal"] = value
		}
		for _, key := range []string{"code", "paymentMethodCode"} {
			if value := diagnosticMethod(str(method[key])); value != "" {
				fields["confirmedMethod"] = value
			}
		}
	}
	message := strings.ToLower(str(data["message"]) + " " + str(data["msg"]) + " " + str(data["error"]))
	switch {
	case strings.Contains(message, "expired") || strings.Contains(message, "kedaluwarsa"):
		fields["reasonClass"] = "expired"
	case strings.Contains(message, "unauthorized") || strings.Contains(message, "token invalid"):
		fields["reasonClass"] = "authorization"
	case strings.Contains(message, "insufficient") || strings.Contains(message, "saldo tidak cukup"):
		fields["reasonClass"] = "insufficient_balance"
	}
	return fields
}

func diagnosticMethod(value string) string {
	for _, known := range methods {
		if strings.EqualFold(value, known) {
			return value
		}
	}
	return ""
}
