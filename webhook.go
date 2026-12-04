package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"
)

const webhookMaxAttempts = 8

func validateWebhookURL(raw string, allowPrivate bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2048 {
		return "", errors.New("URL webhook terlalu panjang")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("webhook harus memakai URL HTTPS publik tanpa kredensial atau fragment")
	}
	if !allowPrivate && (u.Port() != "" && u.Port() != "443" || net.ParseIP(u.Hostname()) != nil || !strings.Contains(u.Hostname(), ".")) {
		return "", errors.New("webhook harus memakai domain publik pada port HTTPS 443")
	}
	return u.String(), nil
}

func publicWebhookIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, reserved := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32", "2001::/32"} {
		if netip.MustParsePrefix(reserved).Contains(a) {
			return false
		}
	}
	return true
}

func webhookClient(host string) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		DisableKeepAlives:     true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			requestedHost, port, err := net.SplitHostPort(addr)
			if err != nil || !strings.EqualFold(requestedHost, host) || port != "443" {
				return nil, errors.New("tujuan webhook tidak sesuai")
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			for _, candidate := range ips {
				if !publicWebhookIP(candidate.IP) {
					continue
				}
				return dialer.DialContext(ctx, "tcp", net.JoinHostPort(candidate.IP.String(), port))
			}
			return nil, errors.New("domain webhook tidak mengarah ke IP publik")
		},
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func webhookOrderData(o *Order) M {
	data := M{
		"id": o.ID, "transactionNo": o.TransactionNo, "refId": o.ExternalRef, "status": o.Status, "message": o.Message, "errorCode": o.ErrorCode,
		"paymentStage": o.PaymentStage, "username": o.Username,
		"autoPayOnCreate": o.AutoPayOnCreate, "autoPayAttempted": o.AutoPayAttempted,
		"attemptId": o.AttemptID, "attempts": o.Attempts, "canRetry": o.CanRetry || canRetryOrder(o),
		"meter": o.Meter, "productCode": integrationProductCode(o.Amount), "amount": o.Amount, "fee": o.Fee,
		"total": o.Total, "method": o.Method, "created": o.Created, "expires": o.Expires,
		"updated": o.Updated, "va": o.VA,
	}
	if o.MethodName != "" {
		data["methodName"] = o.MethodName
	}
	if o.GatewayCode != "" {
		data["gatewayCode"] = o.GatewayCode
	}
	if o.VAExpires != "" {
		data["vaExpires"] = o.VAExpires
	}
	if o.PaymentGuidance != nil {
		data["paymentGuidance"] = o.PaymentGuidance
	}
	if o.ClosedAt > 0 {
		data["closedAt"] = o.ClosedAt
		data["closedFromStatus"] = o.ClosedFromStatus
		data["resolution"] = "manual_unpaid"
	}
	if o.PayLater != nil {
		data["payLater"] = o.PayLater
	}
	if o.MethodOverridden {
		data["requestedMethod"], data["methodOverridden"] = o.RequestedMethod, true
	}
	if o.AccountOverridden {
		data["requestedUsername"], data["accountOverridden"] = o.RequestedUsername, true
	}
	if o.AlloOTP != nil {
		data["alloOtp"] = o.AlloOTP
	}
	if o.Status == "awaiting_payment" {
		data["paymentUrl"] = o.PaymentURL
	}
	if o.Status == "success" {
		data["token"] = findToken(o.Receipt)
		data["receipt"] = o.Receipt
	}
	return data
}

func enqueueWebhook(s *State, eventType, orderID string, data M) (*WebhookEvent, error) {
	id, created := randomID(), now()
	payload, err := json.Marshal(M{"id": id, "type": eventType, "createdAt": created, "data": data})
	if err != nil {
		return nil, err
	}
	if s.WebhookEvents == nil {
		s.WebhookEvents = map[string]*WebhookEvent{}
	}
	event := &WebhookEvent{ID: id, Type: eventType, OrderID: orderID, Created: created, Payload: payload, NextAt: created}
	s.WebhookEvents[id] = event
	if len(s.WebhookEvents) > 2000 {
		var old *WebhookEvent
		for _, event := range s.WebhookEvents {
			if event.DeliveredAt > 0 && (old == nil || event.Created < old.Created) {
				old = event
			}
		}
		if old != nil {
			delete(s.WebhookEvents, old.ID)
		}
	}
	return event, nil
}

func enqueueOrderWebhook(s *State, o *Order, eventType string) error {
	o = orderView(*s, o)
	_, err := enqueueWebhook(s, eventType, o.ID, M{"order": webhookOrderData(o)})
	return err
}

func (e *Engine) webhookSettings() M {
	c := e.store.read().Webhook
	return M{"url": c.URL, "enabled": c.Enabled, "secretConfigured": c.Secret != ""}
}

func (e *Engine) saveWebhookSettings(raw string, enabled bool) (M, error) {
	var clean string
	var err error
	if strings.TrimSpace(raw) != "" {
		clean, err = validateWebhookURL(raw, e.webhookAllowPrivate)
		if err != nil {
			return nil, err
		}
	}
	if enabled && clean == "" {
		return nil, errors.New("isi URL webhook sebelum mengaktifkan")
	}
	var freshSecret string
	err = e.store.update(func(s *State) error {
		if s.Webhook.Secret == "" {
			freshSecret = randomID()
			s.Webhook.Secret = freshSecret
		}
		s.Webhook.URL, s.Webhook.Enabled = clean, enabled
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := e.webhookSettings()
	if freshSecret != "" {
		result["secret"] = freshSecret
	}
	return result, nil
}

func (e *Engine) rotateWebhookSecret() (M, error) {
	secret := randomID()
	err := e.store.update(func(s *State) error {
		s.Webhook.Secret = secret
		s.Webhook.Enabled = false
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := e.webhookSettings()
	result["secret"] = secret
	return result, nil
}

func (e *Engine) queueWebhookTest() (*WebhookEvent, error) {
	var event *WebhookEvent
	err := e.store.update(func(s *State) error {
		if !s.Webhook.Enabled || s.Webhook.URL == "" {
			return errors.New("aktifkan webhook dan isi URL dahulu")
		}
		var err error
		event, err = enqueueWebhook(s, "webhook.test", "", M{"message": "Koneksi webhook PLN Mobile berhasil"})
		if err != nil {
			return err
		}
		return nil
	})
	return event, err
}

func (e *Engine) replayOrderWebhook(orderID string) (*WebhookEvent, error) {
	var event *WebhookEvent
	err := e.store.update(func(s *State) error {
		if !s.Webhook.Enabled || s.Webhook.URL == "" {
			return errors.New("aktifkan webhook dan isi URL dahulu")
		}
		saved := s.Orders[orderID]
		if saved == nil {
			return errors.New("order tidak ditemukan")
		}
		var err error
		view := orderView(*s, storedOrder(saved))
		event, err = enqueueWebhook(s, "order.snapshot", view.ID, M{"order": webhookOrderData(view)})
		if err != nil {
			return err
		}
		return nil
	})
	return event, err
}

func (e *Engine) retryWebhook(id string) (*WebhookEvent, error) {
	var result *WebhookEvent
	err := e.store.update(func(s *State) error {
		if !s.Webhook.Enabled || s.Webhook.URL == "" {
			return errors.New("aktifkan webhook dahulu")
		}
		item := s.WebhookEvents[id]
		if item == nil {
			return errors.New("pengiriman tidak ditemukan")
		}
		if item.DeliveredAt != 0 {
			return errors.New("event sudah terkirim; gunakan kirim ulang order untuk snapshot baru")
		}
		item.Attempts, item.NextAt, item.LastError, item.LastStatus, item.LastResponse = 0, now(), "", 0, ""
		result = item
		return nil
	})
	return result, err
}

func (e *Engine) webhookEvents(orderID string) []M {
	items := []*WebhookEvent{}
	for _, item := range e.store.read().WebhookEvents {
		if orderID == "" || item.OrderID == orderID {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Created > items[j].Created })
	if len(items) > 60 {
		items = items[:60]
	}
	result := make([]M, 0, len(items))
	for _, item := range items {
		status := "menunggu"
		if item.DeliveredAt > 0 {
			status = "terkirim"
		} else if item.Attempts >= webhookMaxAttempts {
			status = "gagal"
		} else if item.Attempts > 0 {
			status = "dicoba ulang"
		}
		result = append(result, M{"id": item.ID, "type": item.Type, "orderId": item.OrderID, "created": item.Created, "status": status, "attempts": item.Attempts, "nextAt": item.NextAt, "deliveredAt": item.DeliveredAt, "httpStatus": item.LastStatus, "response": item.LastResponse, "error": item.LastError, "deliveryLog": item.DeliveryLog})
	}
	return result
}

func webhookSignature(secret, timestamp string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp + "."))
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func (e *Engine) sendWebhook(ctx context.Context, config WebhookConfig, event *WebhookEvent) (int, string, error) {
	clean, err := validateWebhookURL(config.URL, e.webhookAllowPrivate)
	if err != nil {
		return 0, "", err
	}
	timestamp := fmt.Sprint(time.Now().Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, clean, bytes.NewReader(event.Payload))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gerbang-Event", event.Type)
	req.Header.Set("X-Gerbang-Delivery", event.ID)
	req.Header.Set("X-Gerbang-Timestamp", timestamp)
	req.Header.Set("X-Gerbang-Signature", "sha256="+webhookSignature(config.Secret, timestamp, event.Payload))
	client := e.webhookHTTP
	if client == nil {
		client = webhookClient(req.URL.Hostname())
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, "", errors.New("koneksi webhook gagal")
	}
	defer res.Body.Close()
	bytes, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	response := strings.Map(func(r rune) rune {
		if r < 32 && r != '\t' {
			return ' '
		}
		return r
	}, string(bytes))
	response = sensitiveText.ReplaceAllString(strings.TrimSpace(response), "[disamarkan]")
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, response, fmt.Errorf("endpoint mengembalikan HTTP %d", res.StatusCode)
	}
	return res.StatusCode, response, nil
}

func webhookBackoff(attempt int) int64 {
	delays := []int64{5000, 30000, 120000, 600000, 3600000, 21600000, 21600000, 21600000}
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(delays) {
		attempt = len(delays)
	}
	return delays[attempt-1]
}

func (e *Engine) deliverDueWebhooks(ctx context.Context) {
	e.webhookMu.Lock()
	defer e.webhookMu.Unlock()
	state := e.store.read()
	if !state.Webhook.Enabled || state.Webhook.URL == "" || state.Webhook.Secret == "" {
		return
	}
	due := []*WebhookEvent{}
	for _, item := range state.WebhookEvents {
		if item.DeliveredAt == 0 && item.Attempts < webhookMaxAttempts && item.NextAt > 0 && item.NextAt <= now() {
			due = append(due, item)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].Created < due[j].Created })
	if len(due) > 5 {
		due = due[:5]
	}
	for _, item := range due {
		if ctx.Err() != nil {
			return
		}
		status, response, sendErr := e.sendWebhook(ctx, state.Webhook, item)
		_ = e.store.update(func(s *State) error {
			current := s.WebhookEvents[item.ID]
			if current == nil {
				return nil
			}
			current.Attempts++
			current.LastStatus = status
			current.LastResponse = response
			attempt := WebhookAttempt{At: now(), HTTPStatus: status, Response: response}
			if sendErr == nil {
				current.DeliveredAt, current.NextAt, current.LastError = now(), 0, ""
			} else {
				current.LastError = sendErr.Error()
				attempt.Error = current.LastError
				if current.Attempts >= webhookMaxAttempts {
					current.NextAt = 0
				} else {
					current.NextAt = now() + webhookBackoff(current.Attempts)
				}
			}
			current.DeliveryLog = append(current.DeliveryLog, attempt)
			if len(current.DeliveryLog) > 16 {
				current.DeliveryLog = current.DeliveryLog[len(current.DeliveryLog)-16:]
			}
			return nil
		})
	}
}

func (e *Engine) webhookWorker(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		e.deliverDueWebhooks(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
