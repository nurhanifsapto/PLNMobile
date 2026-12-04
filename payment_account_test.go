package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPaymentAccountSavedAndReferencesStayOnOriginalAccount(t *testing.T) {
	e := testEngine(t)
	oldUser, newUser := "081234567890", "081234569909"
	if err := e.store.update(func(s *State) error {
		s.Accounts[oldUser].AccessExpiry = now() + 3600000
		copy := *s.Accounts[oldUser]
		copy.Username = newUser
		copy.MobileToken = "second-account"
		s.Accounts[newUser] = &copy
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setPaymentAccount("not-an-account"); err == nil {
		t.Fatal("unknown account accepted")
	}
	if _, err := e.setPaymentAccount(newUser); err != nil {
		t.Fatal(err)
	}
	reopened, err := openStore(e.store.path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.read().Integration.PaymentUsername != newUser {
		t.Fatal("selection not persisted")
	}
	requests := 0
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("x-plnmobile-token") != "second-account" {
			t.Error("request used sender's account")
		}
		switch {
		case strings.Contains(r.URL.Path, "/payment/gateway/list"):
			jsonResponse(w, 200, M{"code": 200, "data": []any{}})
		case strings.Contains(r.URL.Path, "accounts/check/"):
			jsonResponse(w, 200, M{"data": M{"type": "prepaid"}})
		case strings.HasSuffix(r.URL.Path, "denom-list"):
			jsonResponse(w, 200, M{"data": []M{{"denom": 20000}}})
		case strings.HasSuffix(r.URL.Path, "/me"):
			jsonResponse(w, 200, M{"data": M{"name": "TEST", "phone": newUser, "email": "test@example.invalid"}})
		case strings.HasSuffix(r.URL.Path, "push-order"), strings.HasSuffix(r.URL.Path, "check-fee"):
			jsonResponse(w, 200, M{"data": M{"referenceOrderId": "ref", "totalAmount": 20000}})
		case strings.HasSuffix(r.URL.Path, "confirm-payment"):
			jsonResponse(w, 200, M{"data": M{"inquiryHash": "hash", "totalAmount": 20000}})
		default:
			t.Error("unexpected upstream operation")
			jsonResponse(w, 400, M{})
		}
	})
	o, created, err := e.integrationPrepare(context.Background(), "switch-ref", oldUser, "123456789012", 20000, "ALLOWALLET", false)
	if err != nil || !created || o.Username != newUser || !o.AccountOverridden || o.RequestedUsername != oldUser {
		t.Fatalf("wrong account: %+v %v", o, err)
	}
	count := requests
	if _, err := e.setPaymentAccount(oldUser); err != nil {
		t.Fatal(err)
	}
	again, created, err := e.integrationPrepare(context.Background(), "switch-ref", oldUser, o.Meter, o.Amount, o.Method, false)
	if err != nil || created || again.ID != o.ID || again.Username != newUser || requests != count {
		t.Fatal("account switch replayed or changed order", err)
	}
	if _, _, err := e.integrationPrepare(context.Background(), "switch-ref", newUser, o.Meter, o.Amount, o.Method, false); err == nil {
		t.Fatal("reference accepted changed sender parameters")
	}
	data := webhookOrderData(e.orderView(o))
	if data["username"] != newUser || data["requestedUsername"] != oldUser || data["accountOverridden"] != true {
		t.Fatal("account selection not visible to caller")
	}
	if _, err := e.setPaymentAccount(""); err != nil {
		t.Fatal(err)
	}
	if integrationUsername(e.store.read().Integration, oldUser) != oldUser {
		t.Fatal("request account mode not restored")
	}
}
