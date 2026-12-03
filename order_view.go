package main

import (
	"context"
	"errors"
)

func storedOrder(s *SavedOrder) *Order {
	if s == nil {
		return nil
	}
	o := s.Order
	o.Hash, o.Reference, o.Gateway = s.Hash, s.Reference, s.Gateway
	return &o
}

func rootOrder(s State, o *Order) *Order {
	seen := map[string]bool{}
	for o.RetryOf != "" && !seen[o.ID] {
		seen[o.ID] = true
		parent := storedOrder(s.Orders[o.RetryOf])
		if parent == nil {
			break
		}
		o = parent
	}
	return o
}

func visibleOrderStatus(s State, o *Order) string {
	if o.Status == "closed" && o.ClosedAt > 0 {
		return "failed"
	}
	if o.Status == "prepare_failed" || o.Status == "payment_setup_failed" || (o.Status == "unknown" && isAlloSetupFailure(o)) {
		if s.HoldFailedOrders {
			return "pending"
		}
		return "failed"
	}
	return o.Status
}

// A retry has its own durable attempt internally. Public identity always stays
// on the original transaction, including H2H lookups and webhook payloads.
func orderView(s State, input *Order) *Order {
	if input == nil {
		return nil
	}
	root := rootOrder(s, input)
	current := root
	var success *Order
	attempts := []M{}
	seen := map[string]bool{}
	for !seen[current.ID] {
		seen[current.ID] = true
		attempts = append(attempts, M{"id": current.ID, "number": len(attempts) + 1, "status": visibleOrderStatus(s, current), "message": current.Message, "errorCode": current.ErrorCode, "paymentStage": current.PaymentStage, "created": current.Created, "updated": current.Updated})
		if current.Status == "success" {
			success = current
		}
		next := storedOrder(s.Orders[current.RetryOrderID])
		if next == nil {
			break
		}
		current = next
	}
	if success != nil {
		current = success
	}
	view := *current
	view.ID, view.TransactionNo, view.ExternalRef, view.Created = root.ID, root.TransactionNo, root.ExternalRef, root.Created
	view.RequestedUsername, view.AccountOverridden = root.RequestedUsername, root.AccountOverridden
	view.AttemptID, view.Attempts = current.ID, attempts
	view.RetryOf, view.RetryOrderID = "", ""
	view.CanRetry = canRetryOrder(current)
	if current.Status == "closed" && current.ClosedAt > 0 {
		view.ErrorCode = "MANUALLY_CLOSED_UNPAID"
		view.Message = "Transaksi ditutup manual setelah saldo dan riwayat diperiksa serta dinyatakan tidak terbayar."
	}
	if current.Status == "unknown" && isAlloSetupFailure(current) {
		markAlloSetupFailure(&view)
	}
	view.Status = visibleOrderStatus(s, current)
	if view.CanRetry && s.HoldFailedOrders && view.Status == "pending" {
		view.Message += " Status ditahan pending untuk Order ulang manual."
	}
	return &view
}

func (e *Engine) orderView(o *Order) *Order { return orderView(e.store.read(), o) }

func (e *Engine) reconcilePublic(ctx context.Context, id string) (*Order, error) {
	o, err := e.getOrder(id)
	if err != nil {
		return nil, err
	}
	view := e.orderView(o)
	return e.reconcile(ctx, view.AttemptID)
}

// attemptId prevents a delayed /pay request for an older attempt from paying a
// freshly retried quote. A repeated /retry for an old attempt stays idempotent.
func (e *Engine) orderAttempt(id, attemptID string, paying bool) (*Order, error) {
	s := e.store.read()
	o := storedOrder(s.Orders[id])
	if o == nil {
		return nil, errors.New("order tidak ditemukan")
	}
	root := rootOrder(s, o)
	if attemptID == "" {
		if paying && (root.RetryOrderID != "" || o.RetryOf != "") {
			return o, &Failure{Code: "ATTEMPT_REQUIRED", Message: "Kirim attemptId dari penawaran terbaru sebelum membayar order ulang."}
		}
		return root, nil
	}
	attempt := storedOrder(s.Orders[attemptID])
	if attempt == nil || rootOrder(s, attempt).ID != root.ID {
		return o, &Failure{Code: "ATTEMPT_MISMATCH", Message: "attemptId tidak sesuai dengan transaksi."}
	}
	if paying && attempt.RetryOrderID != "" {
		return attempt, &Failure{Code: "ATTEMPT_MISMATCH", Message: "Percobaan ini sudah diganti. Ambil penawaran terbaru dan periksa totalnya."}
	}
	return attempt, nil
}

func (e *Engine) setOrderFailurePolicy(hold bool) error {
	return e.store.update(func(s *State) error {
		if s.HoldFailedOrders == hold {
			return nil
		}
		s.HoldFailedOrders = hold
		if s.Webhook.Enabled && s.Webhook.URL != "" {
			for _, saved := range s.Orders {
				if saved.RetryOf != "" {
					continue
				}
				view := orderView(*s, storedOrder(saved))
				if view.CanRetry && (view.Status == "pending" || view.Status == "failed") {
					if err := enqueueOrderWebhook(s, storedOrder(saved), "order.status_changed"); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}
