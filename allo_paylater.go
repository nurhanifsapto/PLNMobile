package main

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"time"
)

var alloDecimal = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)

func alloNumber(value any) (*big.Rat, bool) {
	s := str(value)
	if !alloDecimal.MatchString(s) {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// The official checkout formats provider YYYYMMDD dates as YYYY-MM-DD.
func alloDueDate(value any) (string, error) {
	s := str(value)
	if len(s) != 8 {
		return "", errors.New("tanggal jatuh tempo Allo PayLater tidak valid; pembayaran belum dikirim")
	}
	d, err := time.Parse("20060102", s)
	if err != nil {
		return "", errors.New("tanggal jatuh tempo Allo PayLater tidak valid; pembayaran belum dikirim")
	}
	return d.Format("2006-01-02"), nil
}

// Follow the public Allo checkout's repayment-plan contract. Never substitute
// wallet funds, another tenure, invented fees, or the calculation nonce for the
// payment nonce. See docs/ALLO-PAYLATER.md for the protocol source.
func (e *Engine) alloOneMonthPlan(ctx context.Context, o *Order, confirmed M, amount any) (M, error) {
	if str(confirmed["isPaylaterEnabled"]) != "Y" || str(confirmed["isActivePaylater"]) != "Y" ||
		str(confirmed["isOverDue"]) != "N" || str(confirmed["auditStatus"]) != "" || str(confirmed["payMethod"]) == "00" {
		return nil, errors.New("Allo PayLater belum tersedia/aktif, sedang ditinjau, atau memiliki tunggakan; pembayaran belum dikirim")
	}
	limit, valid := alloNumber(confirmed["availableAmount"])
	if valid {
		if f, _ := limit.Float64(); f >= 0 {
			limitInt := int64(f)
			_ = e.store.update(func(s *State) error {
				if acc := s.Accounts[o.Username]; acc != nil {
					acc.LastPayLaterLimit = limitInt
					acc.LastPayLaterAt = now()
				}
				return nil
			})
		}
	}
	if !valid || limit.Cmp(new(big.Rat).SetInt64(o.Total)) < 0 {
		return nil, errors.New("limit Allo PayLater tidak cukup atau belum dapat diverifikasi; pembayaran belum dikirim")
	}
	calculationNonce := str(confirmed["nonceCodeForCalculation"])
	if calculationNonce == "" {
		return nil, errors.New("nonce penawaran Allo PayLater tidak tersedia; pembayaran belum dikirim")
	}
	o.PaymentStage = "allo_paylater_plan"
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	result, err := e.allo(ctx, "/api/v1/payment/paylater-repayment-plan", M{
		"originalReferenceNo": o.Gateway["originalReferenceNo"], "partnerReferenceNo": o.Gateway["originalPartnerReferenceNo"],
		"orderNo": o.Gateway["orderNo"], "paylaterPaymentAmount": amount, "point": "0.00", "nonceCode": calculationNonce,
	})
	if err != nil {
		return nil, err
	}
	data := object(result["data"])
	list, _ := data["calculationResultList"].([]any)
	var plan M
	for _, item := range list {
		candidate := object(item)
		if str(candidate["loanTerms"]) == "1" {
			if plan != nil {
				return nil, errors.New("penawaran tenor 1 bulan Allo PayLater ambigu; pembayaran belum dikirim")
			}
			plan = candidate
		}
	}
	if plan == nil {
		return nil, errors.New("tenor 1 bulan Allo PayLater tidak tersedia; pembayaran belum dikirim")
	}
	if _, valid := alloNumber(plan["feeRatio"]); !valid {
		return nil, errors.New("biaya Allo PayLater tidak dapat diverifikasi; pembayaran belum dikirim")
	}
	due, err := alloDueDate(plan["paymentDueDate"])
	if err != nil {
		return nil, err
	}
	firstDue, err := alloDueDate(plan["firstPaymentDueDate"])
	if err != nil {
		return nil, err
	}
	repayment, valid := alloNumber(plan["repaymentAmount"])
	if !valid || repayment.Cmp(new(big.Rat).SetInt64(o.Total)) < 0 {
		return nil, errors.New("total pelunasan Allo PayLater tidak dapat diverifikasi; pembayaran belum dikirim")
	}
	params := M{"loanTerm": "1", "feeRatio": plan["feeRatio"], "payDueDate": due, "firstPaymentDueDate": firstDue}
	o.PayLater = M{"loanTerm": "1", "feeRatio": plan["feeRatio"], "payDueDate": due, "firstPaymentDueDate": firstDue,
		"repaymentAmount": plan["repaymentAmount"], "adminFee": object(plan["adminFee"])["total"], "serviceFee": plan["fee"]}
	if o.ExternalRef != "" {
		config := e.store.read().Integration
		if !config.Enabled || !config.PayEnabled || config.MaxTotal < 5000 || repayment.Cmp(new(big.Rat).SetInt64(config.MaxTotal)) > 0 {
			return nil, errors.New("total pelunasan Allo PayLater melewati batas pembayaran API atau pembayaran API dinonaktifkan; pembayaran belum dikirim")
		}
	}
	return params, nil
}
