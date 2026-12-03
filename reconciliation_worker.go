package main

import (
	"context"
	"sort"
	"time"
)

// Status reconciliation reads payment status and PLN history; it never enters a debit path.
func (e *Engine) reconcileOpenOrders(ctx context.Context) {
	state := e.store.read()
	candidates := []*Order{}
	open := map[string]bool{}
	cutoff := now() - int64((7 * 24 * time.Hour).Milliseconds())
	for _, saved := range state.Orders {
		order := &saved.Order
		if order.Created < cutoff || saved.Hash == "" {
			continue
		}
		if order.Status != "pending" && order.Status != "unknown" && order.Status != "awaiting_payment" && order.Status != "payment_setup_failed" && order.Status != "awaiting_otp" {
			continue
		}
		open[order.ID] = true
		if next, ok := e.autoChecks.Load(order.ID); ok && next.(int64) > now() {
			continue
		}
		candidates = append(candidates, order)
	}
	e.autoChecks.Range(func(key, value any) bool {
		if !open[key.(string)] {
			e.autoChecks.Delete(key)
		}
		return true
	})
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Updated < candidates[j].Updated })
	for index, order := range candidates {
		if index >= 2 || ctx.Err() != nil {
			break
		}
		e.autoChecks.Store(order.ID, now()+2*60*1000)
		checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		_, _ = e.reconcile(checkCtx, order.ID)
		cancel()
	}
}

func (e *Engine) reconciliationWorker(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		// Leave startup free for login/session recovery before the first status read.
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.reconcileOpenOrders(ctx)
		}
	}
}
