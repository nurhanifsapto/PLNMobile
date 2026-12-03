package main

import (
	"context"
	"errors"
)

func (e *Engine) setIntegrationAutoPay(enabled bool) (M, error) {
	err := e.store.update(func(s *State) error {
		if enabled && (!s.Integration.Enabled || !s.Integration.PayEnabled || s.Integration.MaxTotal < 5000) {
			return errors.New("aktifkan API dan pembayaran dengan batas minimal Rp5.000 sebelum bayar otomatis")
		}
		s.Integration.AutoPayEnabled = enabled
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e.integrationSettings(), nil
}

// Claim the initial payment before entering the payment flow. A repeated H2H
// create with the same ref_id must never start a second wallet debit.
func (e *Engine) autoPayCreatedOrder(ctx context.Context, order *Order) (*Order, error) {
	if order == nil {
		return nil, nil
	}
	claimed := false
	total := int64(0)
	err := e.store.update(func(s *State) error {
		saved := s.Orders[order.ID]
		if saved == nil {
			return errors.New("order tidak ditemukan")
		}
		config := s.Integration
		if !saved.AutoPayOnCreate || saved.AutoPayAttempted || saved.Status != "quoted" || !isAlloMethod(saved.Method) ||
			!config.Enabled || !config.PayEnabled || !config.AutoPayEnabled || saved.Total < 5000 || saved.Total > config.MaxTotal {
			return nil
		}
		saved.AutoPayAttempted = true
		claimed, total = true, saved.Total
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !claimed {
		e.diagnostic(order, "auto_pay_skipped", M{"autoPayOnCreate": order.AutoPayOnCreate})
		return e.getOrder(order.ID)
	}
	e.diagnostic(order, "auto_pay_started", M{"total": total})
	result, err := e.pay(ctx, order.ID, total)
	if result == nil {
		result, _ = e.getOrder(order.ID)
	}
	return result, err
}
