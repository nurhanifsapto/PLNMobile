package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAlloPayLaterOneMonthPayment(t *testing.T) {
	for _, scenario := range []string{"success", "inactive", "overdue", "audit", "wallet_only", "limit", "missing_nonce", "missing_tenor", "duplicate_tenor", "bad_fee", "bad_date", "bad_repayment", "api_cap", "plan_timeout", "debit_timeout", "otp", "wrong_host", "changed_total"} {
		t.Run(scenario, func(t *testing.T) {
			e := testEngine(t)
			installTestAlloKey(t, e)
			_ = e.store.update(func(s *State) error { s.Accounts["081234567890"].AccessExpiry = now() + 3600000; return nil })
			o := &Order{ID: "paylater-order-001", Username: "081234567890", Meter: "123456789012", Amount: 20000, Total: 20000, Method: "ALLOPAYLATER", Hash: "test-INQUIRY", Status: "quoted", Expires: now() + 60000}
			if scenario == "api_cap" {
				o.ExternalRef = "test-ref"
				_, _ = e.saveIntegrationSettings(true, true, 20000)
			}
			if err := e.saveOrder(o); err != nil {
				t.Fatal(err)
			}
			processes, confirmations, plans, debits := 0, 0, 0, 0
			historyReady := false
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body M
				if r.Body != nil {
					_ = json.NewDecoder(r.Body).Decode(&body)
				}
				status := 200
				var response M
				switch {
				case strings.HasSuffix(r.URL.Path, "inquiry/process"):
					processes++
					checkout := "https://ipg.allobank.co.id/#/pay?originReferenceNo=origin&originalPartnerReferenceNo=partner&orderNo=order&nonceCode=initial"
					if scenario == "wrong_host" {
						checkout = strings.Replace(checkout, "ipg.allobank.co.id", "ipg.allobank.co.id:444", 1)
					}
					response = M{"data": M{"url": checkout}}
				case strings.HasSuffix(r.URL.Path, "payment-order-confirm"):
					confirmations++
					data := M{"nonceCode": "payment-nonce", "nonceCodeForCalculation": "calculation-nonce", "transactionAmount": "20000.00", "isPaylaterEnabled": "Y", "isActivePaylater": "Y", "isOverDue": "N", "availableAmount": "100000.00"}
					switch scenario {
					case "inactive":
						data["isActivePaylater"] = "N"
					case "overdue":
						data["isOverDue"] = "Y"
					case "audit":
						data["auditStatus"] = "01"
					case "wallet_only":
						data["payMethod"] = "00"
					case "limit":
						data["availableAmount"] = "19999.99"
					case "missing_nonce":
						delete(data, "nonceCodeForCalculation")
					case "changed_total":
						data["transactionAmount"] = "20000.01"
					}
					response = M{"code": "0", "data": data}
				case strings.HasSuffix(r.URL.Path, "paylater-repayment-plan"):
					plans++
					if body["nonceCode"] != "calculation-nonce" || body["paylaterPaymentAmount"] != "20000.00" || body["point"] != "0.00" || body["partnerReferenceNo"] != "partner" {
						t.Error("invalid repayment request")
					}
					if scenario == "plan_timeout" {
						return nil, errors.New("timeout")
					}
					plan := M{"loanTerms": "1", "feeRatio": "0.03", "paymentDueDate": "20261030", "firstPaymentDueDate": "20261030", "repaymentAmount": "20600.00", "adminFee": M{"total": "600.00"}, "fee": "0.00"}
					switch scenario {
					case "bad_fee":
						delete(plan, "feeRatio")
					case "bad_date":
						plan["paymentDueDate"] = "20260230"
					case "bad_repayment":
						plan["repaymentAmount"] = "19999.99"
					}
					list := []M{{"loanTerms": "3"}, plan}
					if scenario == "missing_tenor" {
						list = list[:1]
					}
					if scenario == "duplicate_tenor" {
						list = append(list, plan)
					}
					response = M{"code": "0", "data": M{"nonceCode": "next-calculation-nonce", "calculationResultList": list}}
				case strings.HasSuffix(r.URL.Path, "payment-h5"):
					debits++
					params := object(body["paylaterParam"])
					options := object(body["payOptionDetails"])
					if body["nonceCode"] != "payment-nonce" || body["transactionAmount"] != "20000.00" || options["payMethod"] != "01" || params["loanTerm"] != "1" || params["feeRatio"] != "0.03" || params["payDueDate"] != "2026-10-30" || params["firstPaymentDueDate"] != "2026-10-30" {
						t.Errorf("incorrect one-month payment: %v", body)
					}
					persisted, err := openStore(e.store.path)
					if err != nil || persisted.read().Orders[o.ID].PaymentStage != "allo_debit" || persisted.read().Orders[o.ID].PayLater["loanTerm"] != "1" {
						t.Fatal("payment plan not durable before debit")
					}
					if scenario == "debit_timeout" {
						return nil, errors.New("timeout after debit")
					}
					if scenario == "otp" {
						response = M{"code": "82491214", "message": "verification required"}
					} else {
						response = M{"code": "0", "data": M{"nonceCode": "paid-nonce"}}
					}
				case strings.HasSuffix(r.URL.Path, "payment-status-h5"):
					response = M{"code": "0", "data": M{}}
				case strings.Contains(r.URL.Path, "/transactions/detail/"):
					if historyReady {
						response = M{"data": M{"token": "1111 2222 3333 4444 5555"}}
					} else {
						status = 404
						response = M{}
					}
				case strings.HasSuffix(r.URL.Path, "denom-list"):
					response = M{"data": []M{{"denom": 20000}}, "kwhMax": 1584, "kwhSisa": 200, "kwhPakai": 1384}
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(marshal(response)))}, nil
			})
			e.http.Transport = transport
			got, err := e.pay(context.Background(), o.ID, o.Total)
			wantDebits := 0
			if scenario == "success" || scenario == "debit_timeout" || scenario == "otp" {
				wantDebits = 1
			}
			if got == nil || debits != wantDebits {
				t.Fatalf("result missing or debit count: %d, err %v", debits, err)
			}
			if scenario == "success" {
				if err != nil || got.Status != "pending" || got.PaymentURL != "" {
					t.Fatalf("payment failed: %v", err)
				}
				if object(webhookOrderData(got)["payLater"])["repaymentAmount"] != "20600.00" {
					t.Fatal("repayment terms missing in H2H/webhook")
				}
			} else if err == nil || got.Status != "unknown" {
				t.Fatal("failure not retained")
			}
			if scenario == "otp" && !strings.Contains(got.Message, "OTP") {
				t.Fatal("OTP requirement not reported")
			}
			beforeConfirm, beforePlan := confirmations, plans
			s, err := openStore(e.store.path)
			if err != nil {
				t.Fatal(err)
			}
			restarted := newEngine(s)
			restarted.http.Transport = transport
			_, _ = restarted.pay(context.Background(), o.ID, o.Total)
			_, _ = restarted.reconcile(context.Background(), o.ID)
			if scenario == "success" {
				historyReady = true
				settled, err := restarted.reconcile(context.Background(), o.ID)
				if err != nil || settled.Status != "success" || findToken(settled.Receipt) == "" {
					t.Fatal("token reconciliation failed")
				}
			}
			if processes != 1 || confirmations != beforeConfirm || plans != beforePlan || debits != wantDebits {
				t.Fatal("payment replayed after restart/status check")
			}
		})
	}
}
