package main

import (
	"context"
	"errors"
	"net/url"
)

// Only the exact PLN failure page, before either Allo call, proves this
// application's direct debit was never submitted. Timeouts are not retryable.
func isAlloSetupFailure(o *Order) bool {
	if !isAlloMethod(o.Method) || o.PaymentStage != "pln_process" || len(o.Gateway) != 0 || findToken(o.Receipt) != "" {
		return false
	}
	u, err := url.Parse(o.PaymentURL)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Host == "connect-gateway.pln.co.id" && (u.Path == "/u/webview/payment-check/failed" || u.Path == "/u/webview/payment-check/expired") && u.RawQuery == "" && u.Fragment == ""
}

func markAlloSetupFailure(o *Order) {
	o.Status = "payment_setup_failed"
	o.ErrorCode = "PAYMENT_SETUP_FAILED"
	o.Message = "PLN gagal menyiapkan pembayaran Allo. Aplikasi belum mengirim debit. Gunakan Order ulang untuk mengecek status dan membuat penawaran pengganti."
	u, _ := url.Parse(o.PaymentURL)
	if u != nil && u.Path == "/u/webview/payment-check/expired" {
		o.ErrorCode = "PAYMENT_SETUP_EXPIRED"
		o.Message = "PLN menyatakan sesi pembayaran Allo kedaluwarsa sebelum aplikasi mengirim debit. Gunakan Order ulang untuk mendapatkan penawaran dan sesi pembayaran baru."
	}
}

func canRetryOrder(o *Order) bool {
	if o.Status == "success" || findToken(o.Receipt) != "" {
		return false
	}
	if o.Status == "closed" && o.ClosedAt > 0 {
		return true
	}
	return o.Status == "prepare_failed" || (o.Status == "quoted" && o.Expires < now()) ||
		((o.Status == "unknown" || o.Status == "payment_setup_failed") && isAlloSetupFailure(o))
}

// Recheck every ancestor before making a replacement or sending its payment.
// A late receipt wins; lookup failures must never be treated as nonpayment.
func (e *Engine) checkRetryAncestors(ctx context.Context, o *Order) (*Order, error) {
	seen := map[string]bool{o.ID: true}
	for id := o.RetryOf; id != ""; {
		if seen[id] {
			return nil, errors.New("rantai order ulang tidak valid")
		}
		seen[id] = true
		parent, err := e.getOrder(id)
		if err != nil {
			return nil, err
		}
		a, err := e.account(parent.Username)
		if err != nil {
			return nil, err
		}
		parent, err = e.reconcileLocked(ctx, a, parent)
		if err != nil {
			return nil, err
		}
		if parent.Status == "success" || findToken(parent.Receipt) != "" {
			return parent, nil
		}
		id = parent.RetryOf
	}
	return nil, nil
}

func (e *Engine) retryOrder(ctx context.Context, id string) (*Order, error) {
	first, err := e.getOrder(id)
	if err != nil {
		return nil, err
	}
	unlock := e.lock(first.Username)
	defer unlock()
	o, err := e.getOrder(id)
	if err != nil {
		return nil, err
	}
	if o.RetryOrderID != "" {
		return e.getOrder(o.RetryOrderID)
	}
	if o.Status == "success" {
		return o, nil
	}
	if !canRetryOrder(o) {
		return o, &Failure{Code: "ORDER_RETRY_UNSAFE", Message: "Order ini belum aman untuk diulang. Cek status dan riwayat pembayaran dahulu."}
	}
	a, err := e.account(o.Username)
	if err != nil {
		return o, err
	}
	o, err = e.reconcileLocked(ctx, a, o)
	if err != nil || o.Status == "success" {
		return o, err
	}
	if settled, err := e.checkRetryAncestors(ctx, o); err != nil || settled != nil {
		if settled != nil {
			return settled, nil
		}
		return o, err
	}
	// Older builds left the same pre-debit failure as unknown. Reconcile these
	// siblings before releasing their blocks; never close ambiguous payments.
	for _, saved := range e.store.read().Orders {
		if saved.ID == o.ID || saved.Username != o.Username || saved.Meter != o.Meter || saved.Amount != o.Amount || saved.Status != "unknown" {
			continue
		}
		peer, err := e.getOrder(saved.ID)
		if err != nil {
			return o, err
		}
		if !isAlloSetupFailure(peer) {
			continue
		}
		peer, err = e.reconcileLocked(ctx, a, peer)
		if err != nil {
			return o, err
		}
		if peer.Status == "success" {
			return peer, nil
		}
	}
	next := &Order{ID: randomID(), RetryOf: o.ID, Username: o.Username, Meter: o.Meter, Amount: o.Amount, Method: o.Method}
	return e.prepareLocked(ctx, next)
}
