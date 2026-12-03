package main

import (
	"context"
	"testing"
)

func TestPayLaterOverridePreservesExplicitOtherMethodsAndLegacyOrders(t *testing.T) {
	c := IntegrationConfig{ForceAlloPayLater: true}
	for _, method := range []string{"ALLOPAYLATER", "MOTIONPAY", "BILPAY", "CIMB", "NAGARI", "invalid"} {
		if got := integrationPaymentMethod(c, method); got != method {
			t.Errorf("changed %s to %s", method, got)
		}
	}
	e := testEngine(t)
	o := &Order{ID: "legacy-order-00001", ExternalRef: "legacy-ref", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOWALLET", Status: "payment_setup_failed"}
	if err := e.saveOrder(o); err != nil {
		t.Fatal(err)
	}
	if err := e.store.update(func(s *State) error { s.IntegrationRefs[o.ExternalRef] = o.ID; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setIntegrationAlloPayLater(true); err != nil {
		t.Fatal(err)
	}
	got, created, err := e.integrationPrepare(context.Background(), o.ExternalRef, o.Username, o.Meter, o.Amount, "ALLOWALLET", true)
	if err != nil || created || got.Method != "ALLOWALLET" || got.ID != o.ID {
		t.Fatalf("legacy order changed: %v %v", got, err)
	}
	if _, _, err = e.integrationPrepare(context.Background(), o.ExternalRef, o.Username, o.Meter, o.Amount, "ALLOPAYLATER", true); err == nil {
		t.Fatal("changed request reused reference")
	}
}
