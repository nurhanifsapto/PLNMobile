package main

import (
	"context"
	"errors"
	"math/big"
	"regexp"
)

var alloOTPPattern = regexp.MustCompile(`^[0-9]{6}$`)

func alloFlowCodes(path string) map[int]bool {
	codes := map[int]bool{}
	switch path {
	case "/api/v1/payment/payment-h5":
		codes[82491214], codes[82491210] = true, true
	case "/api/v1/otp/payment-verification":
		for _, code := range []int{82490424, 82500426, 82490425, 82506004, 82490426, 82490427, 82506005, 82490428, 82506006, 82490429, 82506007, 82490430,
			82491119, 82491120, 82491121, 82491114, 82491122, 82491123, 82491125, 82491126, 82491127} {
			codes[code] = true
		}
	case "/api/v1/otp/payment-generate":
		codes[82490435] = true
	}
	return codes
}

func clearAlloOTP(o *Order) {
	o.AlloOTP = nil
	for _, key := range []string{"otpNonce", "chargeToken", "otpSendStatus"} {
		delete(o.Gateway, key)
	}
}

func (e *Engine) beginAlloOTP(o *Order, data M, sent bool) error {
	if str(data["chargeToken"]) == "" || str(data["nonceCode"]) == "" {
		return errors.New("Allo meminta OTP tetapi sesi verifikasinya tidak lengkap; cek status transaksi")
	}
	o.Gateway["chargeToken"], o.Gateway["otpNonce"] = data["chargeToken"], data["nonceCode"]
	o.Gateway["nonceCode"] = data["nonceCode"]
	for target, source := range map[string]string{"originalReferenceNo": "originReferenceNo", "originalPartnerReferenceNo": "partnerReferenceNo", "orderNo": "orderNo"} {
		if str(data[source]) != "" {
			o.Gateway[target] = data[source]
		}
	}
	if str(o.Gateway["otpSendStatus"]) == "" {
		o.Gateway["otpSendStatus"] = "01"
		if sent {
			o.Gateway["otpSendStatus"] = "00"
		}
	}
	resendAt := int64(0)
	if sent {
		resendAt = now() + 180000
	}
	o.AlloOTP = M{"challengeId": randomID(), "sendRequired": !sent, "resendAt": resendAt, "canResend": true}
	o.Status, o.PaymentStage, o.ErrorCode = "awaiting_otp", "allo_otp", "ALLO_OTP_REQUIRED"
	o.PaymentURL = ""
	o.Message = "Masukkan OTP 6 digit dari Allo untuk melanjutkan pembayaran transaksi ini."
	if !sent {
		o.Message = "Allo meminta OTP. Klik Kirim OTP, lalu masukkan kode yang diterima."
	}
	return e.saveOrder(o)
}

// The per-account lock and one-use challengeId prevent parallel, delayed, or
// retried requests from submitting the same verification twice. Neither OTP
// values nor provider challenge tokens are exposed in public order responses.
func (e *Engine) alloOTPAction(ctx context.Context, id, challengeID, otp string, resend bool) (*Order, error) {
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
	if o.Status != "awaiting_otp" {
		return o, nil
	}
	if !isAlloMethod(o.Method) || challengeID == "" || challengeID != str(o.AlloOTP["challengeId"]) {
		return o, errors.New("sesi OTP berubah; muat ulang detail transaksi sebelum mengirim kode")
	}
	if !resend && (!alloOTPPattern.MatchString(otp) || o.AlloOTP["sendRequired"] == true) {
		return o, errors.New("kirim OTP terlebih dahulu lalu masukkan 6 digit kode dari Allo")
	}
	if resend && (o.AlloOTP["canResend"] != true || now() < num(o.AlloOTP["resendAt"])) {
		return o, errors.New("tunggu hingga jeda kirim ulang OTP selesai")
	}
	if str(o.Gateway["chargeToken"]) == "" || str(o.Gateway["otpNonce"]) == "" {
		return o, errors.New("sesi OTP tidak tersedia; cek status transaksi")
	}
	if o.ExternalRef != "" {
		config := e.store.read().Integration
		limitAmount := new(big.Rat).SetInt64(o.Total)
		if o.Method == "ALLOPAYLATER" {
			var valid bool
			limitAmount, valid = alloNumber(o.PayLater["repaymentAmount"])
			if !valid {
				return o, errors.New("total pelunasan tidak tersedia")
			}
		}
		if !config.Enabled || !config.PayEnabled || config.MaxTotal < 5000 || limitAmount.Cmp(new(big.Rat).SetInt64(config.MaxTotal)) > 0 {
			return o, errors.New("pembayaran API dinonaktifkan atau total melewati batas API")
		}
	}
	a, err := e.account(o.Username)
	if err != nil {
		return o, err
	}
	// A token arriving before OTP submission is authoritative and ends this flow.
	o, err = e.reconcileLocked(ctx, a, o)
	if err != nil || o.Status != "awaiting_otp" {
		return o, err
	}
	ctx = e.traceOrder(ctx, o)
	previous := o.AlloOTP
	body := M{"partnerReferenceNo": o.Gateway["originalPartnerReferenceNo"], "referenceNo": o.Gateway["originalReferenceNo"],
		"chargeToken": o.Gateway["chargeToken"], "orderNo": o.Gateway["orderNo"], "nonceCode": o.Gateway["otpNonce"]}
	path := "/api/v1/otp/payment-verification"
	o.PaymentStage = "allo_otp_verify"
	if resend {
		path, o.PaymentStage = "/api/v1/otp/payment-generate", "allo_otp_send"
		body["otpSendStatus"] = o.Gateway["otpSendStatus"]
	} else {
		body["otp"] = otp
	}
	o.Status, o.AlloOTP, o.ErrorCode = "processing", nil, ""
	o.Message = "Verifikasi OTP Allo sedang diproses."
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	uncertain := func(message string) (*Order, error) {
		o.Status, o.ErrorCode, o.Message = "unknown", "PAYMENT_STATUS_UNKNOWN", message
		if err := e.saveOrder(o); err != nil {
			return nil, err
		}
		return o, errors.New(message)
	}
	result, err := e.allo(ctx, path, body)
	delete(body, "otp")
	otp = ""
	if err != nil {
		return uncertain("Respons verifikasi Allo belum pasti. Cek status sebelum melanjutkan; pembayaran awal tidak diulang.")
	}
	data, code := object(result["data"]), num(result["code"])
	if resend {
		if code == 82490435 {
			previous["challengeId"], previous["canResend"] = randomID(), false
			o.AlloOTP, o.Status, o.PaymentStage = previous, "awaiting_otp", "allo_otp"
			o.ErrorCode, o.Message = "ALLO_OTP_RESEND_LIMIT", "Batas kirim ulang OTP dari Allo tercapai. Gunakan kode terakhir yang masih berlaku."
			if err := e.saveOrder(o); err != nil {
				return nil, err
			}
			return o, errors.New(o.Message)
		}
		if code != 0 || str(data["chargeToken"]) == "" || str(data["nonceCodeVerifyOtp"]) == "" || str(data["isRequireCaptcha"]) == "Y" {
			return uncertain("Allo belum menyiapkan sesi OTP yang dapat diverifikasi. Cek status transaksi di Allo/PLN.")
		}
		data["nonceCode"] = data["nonceCodeVerifyOtp"]
		if str(data["referenceNo"]) != "" {
			data["originReferenceNo"] = data["referenceNo"]
		}
		if err := e.beginAlloOTP(o, data, true); err != nil {
			return nil, err
		}
		return o, nil
	}
	nonce := str(data["nonceCode"])
	if nonce == "" {
		nonce = str(data["nonceCodeForOtp"])
	}
	switch code {
	case 82490425, 82506004, 82490426, 82490427, 82506005, 82490428, 82506006, 82490429:
		if nonce == "" {
			return uncertain("OTP ditolak dan sesi lanjutan belum tersedia. Cek status transaksi.")
		}
		o.Gateway["otpNonce"], o.Gateway["nonceCode"] = nonce, nonce
		previous["challengeId"] = randomID()
		o.AlloOTP, o.Status, o.PaymentStage = previous, "awaiting_otp", "allo_otp"
		o.ErrorCode, o.Message = "ALLO_OTP_INVALID", "OTP tidak sesuai. Masukkan kembali kode yang benar dari Allo."
		if err := e.saveOrder(o); err != nil {
			return nil, err
		}
		return o, &Failure{Code: o.ErrorCode, Message: o.Message}
	case 82490424, 82500426:
		return uncertain("Sesi OTP Allo kedaluwarsa. Cek status transaksi di Allo/PLN sebelum membuat pembayaran baru.")
	case 82506007, 82490430:
		return uncertain("Batas percobaan OTP Allo tercapai. Cek status transaksi di Allo/PLN.")
	}
	if nonce != "" {
		o.Gateway["nonceCode"] = nonce
	}
	clearAlloOTP(o)
	o.Status, o.PaymentStage, o.ErrorCode = "pending", "awaiting_receipt", ""
	o.Message = "Verifikasi OTP terkirim. Menunggu konfirmasi dan token PLN."
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	return e.reconcileLocked(ctx, a, o)
}
