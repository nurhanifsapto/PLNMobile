package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestUnpaidResolutionReleasesBlockWithoutReplayingPayment(t *testing.T) {
	e := testEngine(t)
	old := &Order{ID: "blocked-order-00001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "unknown", Created: now() - 3600000, Hash: "old-INQUIRY", Message: "Allo Wallet HTTP 401: Invalid signature"}
	if err := e.saveOrder(old); err != nil {
		t.Fatal(err)
	}
	candidate := &Order{ID: "new-quote-00000001", Username: old.Username, Meter: old.Meter, Amount: old.Amount, Method: old.Method}
	got, err := e.prepare(context.Background(), candidate)
	if !errors.Is(err, errBlockedOrder) || got == nil || got.ID != old.ID {
		t.Fatal("blocker not returned for popup")
	}
	quoted := *candidate
	quoted.ID = "old-quote-00000001"
	quoted.Status = "quoted"
	quoted.Expires = now() + 60000
	quoted.Total = 20000
	_ = e.saveOrder(&quoted)
	got, err = e.pay(context.Background(), quoted.ID, 20000)
	if !errors.Is(err, errBlockedOrder) || got.ID != old.ID {
		t.Fatal("old quote bypassed blocker")
	}
	if _, err = e.closeUnpaidOrder(old.ID, false); err == nil {
		t.Fatal("closure must require user review")
	}
	got, err = e.closeUnpaidOrder(old.ID, true)
	if err != nil || got.Status != "closed" || got.ClosedAt == 0 || got.Message != old.Message || got.ClosedFromStatus != "unknown" {
		t.Fatal("resolution audit missing")
	}
	s, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	e = newEngine(s)
	if e.blockingOrder(candidate) != nil {
		t.Fatal("closure did not survive restart")
	}
	_ = e.store.update(func(s *State) error { s.Accounts[old.Username].AccessExpiry = now() + 3600000; return nil })
	calls := 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		calls++
		jsonResponse(w, 400, M{"message": "fixture stops at meter check"})
	})
	got, err = e.prepare(context.Background(), candidate)
	if calls != 1 || got == nil || got.ID != candidate.ID || got.Status != "prepare_failed" || errors.Is(err, errBlockedOrder) {
		t.Fatal("new preparation was still blocked")
	}
	got, err = e.pay(context.Background(), old.ID, 20000)
	if err != nil || got.Status != "closed" || calls != 1 {
		t.Fatal("closed order replayed")
	}
	// A later real receipt must still be able to settle a manually closed order.
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"data": M{"token": "1111 2222 3333 4444 5555"}})
	})
	got, err = e.reconcile(context.Background(), old.ID)
	if err != nil || got.Status != "success" || got.ClosedAt == 0 {
		t.Fatal("later receipt or manual audit lost")
	}
}

func TestCloseUnpaidProtectsPaidAndActiveOrders(t *testing.T) {
	for _, status := range []string{"success", "quoted", "processing", "pending", "awaiting_payment"} {
		t.Run(status, func(t *testing.T) {
			e := testEngine(t)
			o := &Order{ID: "cannot-close-00001", Username: "081234567890", Status: status, Created: now()}
			_ = e.saveOrder(o)
			if _, err := e.closeUnpaidOrder(o.ID, true); err == nil {
				t.Fatal("active/paid order closed")
			}
		})
	}
	e := testEngine(t)
	o := &Order{ID: "token-present-00001", Username: "081234567890", Status: "unknown", Receipt: M{"token": "1111 2222 3333 4444 5555"}}
	_ = e.saveOrder(o)
	if _, err := e.closeUnpaidOrder(o.ID, true); err == nil {
		t.Fatal("order with token closed as unpaid")
	}
}
