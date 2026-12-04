package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var digits = regexp.MustCompile(`^[0-9]{10,15}$`)
var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)
var methods = map[string]string{"ALLOWALLET": "allo-wallet", "ALLOPAYLATER": "allo-paylater", "MOTIONPAY": "motionpay", "BILPAY": "bilpay-webview", "CIMB": "cimb-doku", "CIMB_TF": "cimb-transfer", "NAGARI": "nagari-finnet"}

func isAlloMethod(method string) bool { return method == "ALLOWALLET" || method == "ALLOPAYLATER" }

// Caller holds the account lock, including when paying an older quote.
func (e *Engine) blockingOrder(o *Order) *Order {
	var blocker *Order
	for _, saved := range e.store.read().Orders {
		p := saved.Order
		if p.ID == o.ID || p.Username != o.Username || !orderSameMeter(&p, o) || p.Amount != o.Amount {
			continue
		}
		if p.Status != "processing" && p.Status != "pending" && p.Status != "unknown" && p.Status != "awaiting_payment" && p.Status != "awaiting_otp" {
			continue
		}
		if blocker == nil || p.Created > blocker.Created || (p.Created == blocker.Created && p.ID < blocker.ID) {
			p.Hash, p.Reference, p.Gateway = saved.Hash, saved.Reference, saved.Gateway
			blocker = &p
		}
	}
	return blocker
}

var errBlockedOrder = errors.New("Selesaikan transaksi sebelumnya di popup ini. Cek status, atau tutup catatannya setelah memastikan saldo tidak terpotong.")
var errExternalRefExists = errors.New("ref_id sudah digunakan")

// prepareStageError keeps the prepare stage on the error so callers can tell a
// failure that depends on the account (session, connectivity) from one that
// depends on the customer data, which every account would reproduce.
type prepareStageError struct {
	Stage string
	Err   error
}

func (e *prepareStageError) Error() string { return e.Stage + ": " + e.Err.Error() }
func (e *prepareStageError) Unwrap() error { return e.Err }

const prepareStageMeterCheck = "cek meter"

const prepareStageMethodCheck = "cek metode pembayaran"

func canCloseOrder(o *Order) bool {
	return o.Status == "unknown" || ((o.Status == "pending" || o.Status == "awaiting_payment") && o.Created > 0 && now()-o.Created >= 5*60000)
}

// Manual accounting resolution only: this neither cancels nor retries upstream payment.
func (e *Engine) closeUnpaidOrder(id string, confirmed bool) (*Order, error) {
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
	if o.Status == "closed" {
		return o, nil
	}
	if !confirmed {
		return o, errors.New("pastikan saldo tidak terpotong dan transaksi tidak terbayar di riwayat PLN/Allo, lalu centang konfirmasi")
	}
	if !canCloseOrder(o) || findToken(o.Receipt) != "" {
		return o, errors.New("transaksi ini belum dapat ditutup manual; cek statusnya dahulu")
	}
	o.ClosedFromStatus, o.ClosedAt = o.Status, now()
	o.Status = "closed"
	o.PaymentURL = ""
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	return o, nil
}

func (e *Engine) saveOrder(o *Order) error {
	o.CanRetry = canRetryOrder(o)
	o.Updated = now()
	changed := false
	err := e.store.update(func(s *State) error {
		previous := s.Orders[o.ID]
		changed = previous == nil || previous.Status != o.Status || previous.PaymentStage != o.PaymentStage
		if o.TransactionNo == "" && previous != nil {
			o.TransactionNo = previous.TransactionNo
		}
		if o.TransactionNo == "" {
			o.TransactionNo = nextTransactionNo(s, o.Created)
		}
		s.Orders[o.ID] = &SavedOrder{Order: *o, Hash: o.Hash, Reference: o.Reference, Gateway: o.Gateway}
		if s.Webhook.Enabled && s.Webhook.URL != "" && (previous == nil || previous.Status != o.Status) {
			if err := enqueueOrderWebhook(s, o, "order.status_changed"); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && changed {
		e.diagnostic(o, "order_state", M{"errorCode": o.ErrorCode, "paymentTarget": diagnosticPaymentTarget(o.PaymentURL)})
		e.syncOrderToGoogleSheetsAsync(o)
	}
	return err
}
func (e *Engine) getOrder(id string) (*Order, error) {
	s := e.store.read().Orders[id]
	if s == nil {
		return nil, errors.New("order tidak ditemukan")
	}
	o := s.Order
	o.Hash = s.Hash
	o.Reference = s.Reference
	o.Gateway = s.Gateway
	o.CanRetry = canRetryOrder(&o)
	return &o, nil
}
func (e *Engine) meter(ctx context.Context, a *Account, meter string) (M, error) {
	if !digits.MatchString(meter) {
		return nil, &Failure{Code: "METER_INVALID", Message: "ID pelanggan / meter harus 10–15 digit"}
	}
	d, err := e.pln(ctx, a, "GET", "/api/v1/meter/accounts/check/"+pathEscape(meter), nil)
	if err != nil {
		return nil, err
	}
	m := object(d["data"])
	if len(m) == 0 {
		return nil, &Failure{Code: "METER_INVALID", Message: "data meter tidak ditemukan"}
	}
	if str(m["type"]) != "prepaid" {
		return nil, &Failure{Code: "METER_TYPE_MISMATCH", Message: "meter ini bukan prabayar"}
	}
	return m, nil
}
func (e *Engine) walletBalance(ctx context.Context, user, method string) (M, error) {
	psp := map[string]string{"ALLOWALLET": "ALLO-WALLET", "ALLOPAYLATER": "ALLO-PAYLATER", "MOTIONPAY": "MOTIONPAY"}[method]
	if psp == "" {
		return nil, errors.New("cek saldo hanya tersedia untuk Allo Wallet, Allo PayLater, dan MotionPay")
	}
	unlock := e.lock(user)
	defer unlock()
	a, err := e.account(user)
	if err != nil {
		return nil, err
	}
	d, err := e.pln(ctx, a, "GET", "/adamantium/v1/payment/balance/linkedgateway?pspID="+url.QueryEscape(psp), nil)
	if err != nil {
		if method == "ALLOPAYLATER" && a.LastPayLaterAt > 0 {
			return M{"method": method, "isBinded": true, "readable": true, "amount": a.LastPayLaterLimit, "balanceType": "cached_limit", "cachedAt": a.LastPayLaterAt}, nil
		}
		return nil, err
	}
	data := object(d["data"])
	if len(data) == 0 {
		if method == "ALLOPAYLATER" && a.LastPayLaterAt > 0 {
			return M{"method": method, "isBinded": true, "readable": true, "amount": a.LastPayLaterLimit, "balanceType": "cached_limit", "cachedAt": a.LastPayLaterAt}, nil
		}
		return nil, errors.New("respons saldo tidak tersedia")
	}
	_, readable := data["amount"]
	isReadable := readable && data["amount"] != nil
	amt := num(data["amount"])
	if method == "ALLOPAYLATER" && !isReadable && a.LastPayLaterAt > 0 {
		return M{"method": method, "isBinded": data["isBinded"] == true || a.LastPayLaterLimit > 0, "readable": true, "amount": a.LastPayLaterLimit, "balanceType": "cached_limit", "cachedAt": a.LastPayLaterAt}, nil
	}
	return M{"method": method, "isBinded": data["isBinded"] == true, "readable": isReadable, "amount": amt, "balanceType": str(data["balanceType"])}, nil
}

func (e *Engine) allWalletBalances(ctx context.Context) M {
	state := e.store.read()
	usernames := make([]string, 0, len(state.Accounts))
	for u := range state.Accounts {
		usernames = append(usernames, u)
	}
	sort.Strings(usernames)

	var totalAllo, totalPayLater, totalMotion int64
	readableAllo, readablePayLater, readableMotion := 0, 0, 0
	// A single order is always paid from one account with one method, so the
	// sums describe stock on hand while these maxima describe what can still
	// go through. Ranking enforces the same rule: see rankCandidatesByBalance.
	var maxAllo, maxPayLater int64
	var maxAlloUser, maxPayLaterUser string
	items := make([]M, 0, len(usernames))

	for idx, u := range usernames {
		acc := state.Accounts[u]
		if idx > 0 && state.AccountDelaySeconds > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(state.AccountDelaySeconds) * time.Second):
			}
		}
		entry := M{"username": u, "status": acc.Status}
		if acc.Status != "ready" {
			entry["alloWallet"] = M{"isBinded": false, "readable": false, "amount": int64(0), "error": "sesi akun belum aktif"}
			entry["alloPayLater"] = M{"isBinded": false, "readable": false, "amount": int64(0), "error": "sesi akun belum aktif"}
			entry["motionPay"] = M{"isBinded": false, "readable": false, "amount": int64(0), "error": "sesi akun belum aktif"}
			items = append(items, entry)
			continue
		}
		check := func(method string) M {
			res, err := e.walletBalance(ctx, u, method)
			if err != nil {
				return M{"method": method, "isBinded": false, "readable": false, "amount": int64(0), "error": err.Error()}
			}
			return res
		}
		allo := check("ALLOWALLET")
		paylater := check("ALLOPAYLATER")
		motion := check("MOTIONPAY")
		if allo["readable"] == true {
			amount := num(allo["amount"])
			totalAllo += amount
			readableAllo++
			if amount > maxAllo {
				maxAllo, maxAlloUser = amount, u
			}
		}
		if paylater["readable"] == true {
			amount := num(paylater["amount"])
			totalPayLater += amount
			readablePayLater++
			if amount > maxPayLater {
				maxPayLater, maxPayLaterUser = amount, u
			}
		}
		if motion["readable"] == true {
			totalMotion += num(motion["amount"])
			readableMotion++
		}
		entry["alloWallet"] = allo
		entry["alloPayLater"] = paylater
		entry["motionPay"] = motion
		items = append(items, entry)
	}

	// The largest order any single account can still absorb, whichever method
	// it would use.
	maxOrder, maxOrderMethod, maxOrderUser := maxAllo, "ALLOWALLET", maxAlloUser
	if maxPayLater > maxOrder {
		maxOrder, maxOrderMethod, maxOrderUser = maxPayLater, "ALLOPAYLATER", maxPayLaterUser
	}
	if maxOrder == 0 {
		maxOrderMethod, maxOrderUser = "", ""
	}
	return M{
		"checkedAt":              now(),
		"totalAlloWallet":        totalAllo,
		"totalAlloPayLater":      totalPayLater,
		"totalMotionPay":         totalMotion,
		"totalCombinedAllo":      totalAllo + totalPayLater,
		"maxAlloWallet":          maxAllo,
		"maxAlloWalletAccount":   maxAlloUser,
		"maxAlloPayLater":        maxPayLater,
		"maxAlloPayLaterAccount": maxPayLaterUser,
		"maxSingleOrder":         maxOrder,
		"maxSingleOrderMethod":   maxOrderMethod,
		"maxSingleOrderAccount":  maxOrderUser,
		"totalAll":               totalAllo + totalPayLater + totalMotion,
		"readableAlloCount":      readableAllo,
		"readablePayLater":       readablePayLater,
		"readableMotion":         readableMotion,
		"accountCount":           len(usernames),
		"accounts":               items,
	}
}
func (e *Engine) prepare(ctx context.Context, o *Order) (*Order, error) {
	if !idPattern.MatchString(o.ID) || !digits.MatchString(o.Meter) || o.Amount < 5000 || o.Amount > 10000000 || !validOrderMethod(o.Method) {
		return nil, errors.New("parameter order tidak valid")
	}
	unlock := e.lock(o.Username)
	defer unlock()
	return e.prepareLocked(ctx, o)
}

// Caller holds the account lock, including throughout retry creation.
func (e *Engine) prepareLocked(ctx context.Context, o *Order) (*Order, error) {
	if prev, err := e.getOrder(o.ID); err == nil {
		if prev.Username != o.Username || prev.Meter != o.Meter || prev.Amount != o.Amount || prev.Method != o.Method {
			return nil, errors.New("ID order sudah dipakai untuk parameter lain")
		}
		return prev, nil
	}
	if blocked := e.blockingOrder(o); blocked != nil {
		return blocked, errBlockedOrder
	}
	a, err := e.account(o.Username)
	if err != nil {
		return nil, err
	}
	o.Created = now()
	o.Status = "preparing"
	if err = e.store.update(func(s *State) error {
		if s.Orders[o.ID] != nil {
			return errors.New("ID order sudah digunakan")
		}
		if o.RetryOf != "" {
			parent := s.Orders[o.RetryOf]
			if parent == nil || parent.RetryOrderID != "" {
				return errors.New("order pengganti sudah ada atau order asal tidak ditemukan")
			}
			parent.RetryOrderID = o.ID
			o.TransactionNo = parent.TransactionNo
		}
		if o.ExternalRef != "" {
			if s.IntegrationRefs == nil {
				s.IntegrationRefs = map[string]string{}
			}
			if s.IntegrationRefs[o.ExternalRef] != "" {
				return errExternalRefExists
			}
			s.IntegrationRefs[o.ExternalRef] = o.ID
		}
		if o.TransactionNo == "" {
			o.TransactionNo = nextTransactionNo(s, o.Created)
		}
		s.Orders[o.ID] = &SavedOrder{Order: *o}
		return nil
	}); err != nil {
		return nil, err
	}
	stage := prepareStageMeterCheck
	ctx = e.traceOrder(ctx, o)
	source := "dashboard"
	if o.ExternalRef != "" {
		source = "h2h"
	}
	if o.RetryOf != "" {
		source = "retry"
	}
	e.diagnostic(o, "order_received", M{"source": source, "amount": o.Amount, "autoPayOnCreate": o.AutoPayOnCreate})
	fail := func(err error) (*Order, error) {
		err = &prepareStageError{Stage: stage, Err: err}
		o.Status = "prepare_failed"
		o.Message = err.Error()
		o.ErrorCode = failureCode(err, nil)
		if saveErr := e.saveOrder(o); saveErr != nil {
			return nil, saveErr
		}
		return o, err
	}
	if o.MeterData, err = e.meterWithQuota(ctx, a, o.Meter); err != nil {
		return fail(err)
	}
	if blocked := e.blockingOrder(o); blocked != nil {
		o.Status = "prepare_failed"
		o.ErrorCode = "ORDER_IN_PROGRESS"
		o.Message = errBlockedOrder.Error()
		if saveErr := e.saveOrder(o); saveErr != nil {
			return nil, saveErr
		}
		return blocked, errBlockedOrder
	}
	if quota := object(o.MeterData["purchaseQuota"]); quota["available"] == true {
		allowed := false
		if ds, ok := quota["denominations"].([]M); ok {
			for _, d := range ds {
				if num(d["amount"]) == o.Amount {
					allowed = true
				}
			}
		}
		if !allowed {
			return fail(unavailableDenomination(quota))
		}
	}
	stage = prepareStageMethodCheck
	if entry, gwErr := e.paymentMethodAvailability(ctx, a, orderGatewayCode(o)); gwErr != nil {
		if isDynamicMethod(o.Method) {
			// A catalogue-only method cannot be sent to PLN unverified.
			return fail(gwErr)
		}
		e.diagnostic(o, "payment_method_catalogue_unreadable", M{"catalogueError": failureCode(gwErr, nil)})
	} else if entry != nil {
		fields := M{"listed": true, "flow": methodFlow(o.Method)}
		if entry.ActiveKnown {
			fields["active"] = entry.Active
		}
		if entry.LinkedKnown {
			fields["linked"] = entry.Linked
		}
		if entry.FeeKnown {
			fields["catalogueFee"] = entry.Fee
		}
		e.diagnostic(o, "payment_method_checked", fields)
		if methodErr := paymentMethodFailure(o.Method, entry); methodErr != nil {
			return fail(methodErr)
		}
		if isDynamicMethod(o.Method) {
			o.GatewayCode = entry.Raw
			o.MethodName = entry.Name
			o.PaymentGuidance = entry.Guidance
		}
	} else if isDynamicMethod(o.Method) {
		return fail(&Failure{Code: "PAYMENT_METHOD_UNAVAILABLE", Message: "PLN Mobile tidak menawarkan metode " + o.Method + " untuk akun ini"})
	} else {
		e.diagnostic(o, "payment_method_checked", M{"listed": false})
	}
	if o.Method == "CIMB_TF" {
		stage = "penawaran transfer CIMB"
		if err = e.prepareCIMBTransfer(ctx, a, o); err != nil {
			return fail(err)
		}
		if err = e.saveOrder(o); err != nil {
			return nil, err
		}
		return o, nil
	}
	stage = "profil"
	profile, err := e.pln(ctx, a, "GET", "/u/auth/v1/me", nil)
	if err != nil {
		return fail(err)
	}
	p := object(profile["data"])
	stage = "push order"
	customerID, customerIDMapped := orderCustomerID(o)
	e.diagnostic(o, "push_order_identity", M{"customerIdMapped": customerIDMapped})
	push, err := e.pln(ctx, a, "POST", plnPushOrderPath, M{"buyerName": p["name"], "phoneNumber": p["phone"], "email": p["email"], "transactionDetails": []M{{"productId": "PREPAID", "customerId": customerID, "amount": o.Amount}}})
	if err != nil {
		return fail(err)
	}
	o.Reference = str(object(push["data"])["referenceOrderId"])
	if o.Reference == "" {
		return fail(errors.New("reference order tidak tersedia"))
	}
	stage = "cek biaya"
	fee, err := e.pln(ctx, a, "POST", plnCheckFeePath, M{"referenceOrderId": o.Reference, "productName": "prepaid", "paymentMethodCode": orderGatewayCode(o)})
	if err != nil {
		return fail(err)
	}
	if quoted, want := quotedGatewayCode(object(fee["data"])), normalizeGatewayCode(orderGatewayCode(o)); quoted != "" && quoted != want && e.catalogueListsCode(ctx, a, quoted) {
		return fail(&Failure{Code: "PAYMENT_METHOD_MISMATCH", Message: fmt.Sprintf("PLN menetapkan metode %s padahal yang diminta %s; penawaran tidak dibuat agar tidak dibayar lewat metode lain", quoted, want)})
	}
	if ref := str(object(fee["data"])["referenceOrderId"]); ref != "" {
		o.Reference = ref
	}
	stage = "konfirmasi penawaran"
	confirm, err := e.pln(ctx, a, "POST", plnConfirmURL(o.Reference), nil)
	if err != nil {
		return fail(err)
	}
	d := object(confirm["data"])
	o.Hash = str(d["inquiryHash"])
	if o.Hash == "" {
		return fail(errors.New("inquiry hash tidak tersedia"))
	}
	o.Total = num(d["totalAmount"])
	if final := num(d["totalTagihan"]); final > 0 {
		o.Total = final
	}
	if final := num(object(d["paymentMethods"])["totalAmount"]); final > 0 {
		o.Total = final
	}
	quotedMethod := object(d["paymentMethods"])
	o.VA = str(quotedMethod["billKey"])
	if o.VA == "" {
		o.VA = str(quotedMethod["bill_key"])
	}
	o.VAExpires = gatewayText(quotedMethod["expiration"])
	if o.Total == 0 {
		o.Total = num(object(fee["data"])["totalAmount"])
	}
	if o.Total < o.Amount {
		return fail(errors.New("total pembayaran belum dapat diverifikasi"))
	}
	o.Fee = o.Total - o.Amount
	o.Expires = now() + 5*60000
	o.Status = "quoted"
	o.Message = "Periksa pelanggan dan total, lalu konfirmasi pembayaran."
	o.ErrorCode = ""
	if err = e.saveOrder(o); err != nil {
		return nil, err
	}
	return o, nil
}
func (e *Engine) pay(ctx context.Context, id string, total int64, paymentPIN ...string) (*Order, error) {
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
	if o.Status != "quoted" {
		return o, nil
	}
	ctx = e.traceOrder(ctx, o)
	e.diagnostic(o, "pay_requested", M{"total": total, "quoteExpired": o.Expires < now()})
	if o.RetryOrderID != "" {
		return e.getOrder(o.RetryOrderID)
	}
	if settled, checkErr := e.checkRetryAncestors(ctx, o); checkErr != nil || settled != nil {
		if settled != nil {
			return settled, nil
		}
		return o, checkErr
	}
	if blocked := e.blockingOrder(o); blocked != nil {
		return blocked, errBlockedOrder
	}
	if o.Expires < now() {
		o.CanRetry = true
		return o, &Failure{Code: "QUOTE_EXPIRED", Message: "Penawaran kedaluwarsa. Gunakan Order ulang untuk mengambil penawaran baru, lalu periksa total sebelum membayar."}
	}
	if o.Total != total {
		return nil, errors.New("total konfirmasi berbeda")
	}
	pin := ""
	if len(paymentPIN) > 0 {
		pin = paymentPIN[0]
	}
	a, err := e.account(o.Username)
	if err != nil {
		return nil, err
	}
	if o.Method == "MOTIONPAY" {
		if pin == "" {
			pin = a.MotionPayPIN
		}
		if !motionPINPattern.MatchString(pin) {
			return o, errors.New("atur PIN MotionPay di Akun & sesi atau masukkan PIN 6 digit saat membayar")
		}
	}
	if err = e.refresh(ctx, a, false); err != nil {
		return nil, err
	}
	if o.Expires < now() {
		o.CanRetry = true
		return o, &Failure{Code: "QUOTE_EXPIRED", Message: "Penawaran kedaluwarsa saat sesi diperbarui. Gunakan Order ulang untuk mengambil penawaran baru."}
	}
	// Durable boundary: a timeout/restart from here can only be reconciled, never replayed.
	o.Status = "processing"
	o.PaymentStage = "pln_process"
	o.Message = "Pembayaran sedang diproses"
	if err = e.saveOrder(o); err != nil {
		return nil, err
	}
	uncertain := func(err error) (*Order, error) {
		o.Status = "unknown"
		o.ErrorCode = "PAYMENT_STATUS_UNKNOWN"
		stage := map[string]string{"pln_process": "menyiapkan pembayaran PLN", "allo_confirm": "konfirmasi Allo", "allo_paylater_plan": "penawaran Allo PayLater 1 bulan", "allo_debit": "pembayaran Allo", "motion_confirm": "konfirmasi MotionPay", "motion_store": "menyiapkan pembayaran MotionPay", "motion_submit": "verifikasi PIN MotionPay", "motion_process": "pembayaran MotionPay"}[o.PaymentStage]
		o.Message = "Hasil belum pasti saat " + stage + ". Cek status sebelum membuat order baru. " + err.Error()
		if se := e.saveOrder(o); se != nil {
			return nil, se
		}
		return o, err
	}
	processPath := plnProcessPath
	if o.Method == "CIMB_TF" && str(o.Gateway["flow"]) == "v3" {
		processPath = "/payment/api/v3/gateway/inquiry/process"
	}
	result, err := e.pln(ctx, a, "POST", processPath, M{"hash": o.Hash})
	if err != nil {
		return uncertain(err)
	}
	paymentURL := str(object(result["data"])["url"])
	if paymentURL == "" {
		// PaymentPage in 8.1.1 also accepts a top-level URL response.
		paymentURL = str(result["url"])
	}
	if paymentURL == "" {
		return uncertain(errors.New("URL pembayaran tidak tersedia"))
	}
	u, err := url.Parse(paymentURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return uncertain(errors.New("URL pembayaran tidak valid"))
	}
	o.PaymentURL = paymentURL
	if isAlloSetupFailure(o) {
		markAlloSetupFailure(o)
		if err := e.saveOrder(o); err != nil {
			return nil, err
		}
		return o, &Failure{Code: o.ErrorCode, Message: o.Message}
	}
	if isAlloMethod(o.Method) && u.Host != "ipg.allobank.co.id" {
		return uncertain(errors.New("host pembayaran Allo tidak sesuai"))
	}
	if isAlloMethod(o.Method) {
		return e.payAllo(ctx, a, o, u, uncertain)
	}
	if o.Method == "MOTIONPAY" {
		return e.payMotion(ctx, a, o, u, pin, uncertain)
	}
	o.Status = "awaiting_payment"
	o.PaymentStage = "provider_checkout"
	o.Message = "Lanjutkan pembayaran di halaman resmi penyedia, lalu cek status untuk melihat token."
	if methodFlow(o.Method) == "instruction" {
		o.Message = "Buka instruksi pembayaran penyedia, cocokkan nomor virtual account dan total, lalu lakukan pembayaran melalui bank. Setelah itu cek status untuk mengambil token."
	}
	if err = e.saveOrder(o); err != nil {
		return nil, err
	}
	return o, nil
}

// Only reached from a freshly confirmed quote. Status checks never enter here.
func (e *Engine) payAllo(ctx context.Context, a *Account, o *Order, u *url.URL, uncertain func(error) (*Order, error)) (*Order, error) {
	q := u.Query()
	if _, fragmentQuery, ok := strings.Cut(u.Fragment, "?"); ok {
		v, err := url.ParseQuery(fragmentQuery)
		if err != nil {
			return uncertain(errors.New("parameter pembayaran Allo tidak valid"))
		}
		for k, values := range v {
			for _, value := range values {
				q.Add(k, value)
			}
		}
	}
	for _, k := range []string{"originReferenceNo", "originalPartnerReferenceNo", "orderNo", "nonceCode"} {
		if len(q[k]) != 1 || q.Get(k) == "" {
			return uncertain(errors.New("parameter pembayaran Allo tidak lengkap atau ambigu"))
		}
	}
	origin, partner, orderNo := q.Get("originReferenceNo"), q.Get("originalPartnerReferenceNo"), q.Get("orderNo")
	o.Gateway = M{"originalReferenceNo": origin, "originalPartnerReferenceNo": partner, "orderNo": orderNo, "nonceCode": q.Get("nonceCode")}
	// Direct payments expose no second checkout path while the debit is pending.
	o.PaymentURL = ""
	o.PaymentStage = "allo_confirm"
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	confirmed, err := e.allo(ctx, "/api/v1/payment/payment-order-confirm", M{"originalReferenceNo": origin, "partnerReferenceNo": partner, "orderNo": orderNo, "nonceCode": q.Get("nonceCode")})
	if err != nil {
		return uncertain(err)
	}
	d := object(confirmed["data"])
	nonce, amount := str(d["nonceCode"]), d["transactionAmount"]
	value, validAmount := new(big.Rat).SetString(str(amount))
	if nonce == "" || !validAmount || value.Cmp(new(big.Rat).SetInt64(o.Total)) != 0 {
		return uncertain(errors.New("nonce atau total konfirmasi Allo tidak sesuai; debit tidak dikirim"))
	}
	o.Gateway["nonceCode"] = nonce
	payMethod := "00"
	paylaterParam := M{"loanTerm": "", "feeRatio": "", "payDueDate": "", "firstPaymentDueDate": ""}
	if o.Method == "ALLOPAYLATER" {
		paylaterParam, err = e.alloOneMonthPlan(ctx, o, d, amount)
		if err != nil {
			return uncertain(err)
		}
		payMethod = "01"
	}
	o.PaymentStage = "allo_debit"
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	paid, err := e.allo(ctx, "/api/v1/payment/payment-h5", M{
		"originalReferenceNo": origin, "partnerReferenceNo": partner, "orderNo": orderNo,
		"transactionAmount": amount, "nonceCode": nonce,
		"paylaterParam":    paylaterParam,
		"payOptionDetails": M{"transAmount": M{"amount": amount, "currency": "IDR", "point": "0.00"}, "payMethod": payMethod},
	})
	if err != nil {
		return uncertain(err)
	}
	if code := num(paid["code"]); code == 82491214 || code == 82491210 {
		if err := e.beginAlloOTP(o, object(paid["data"]), code == 82491214); err != nil {
			return uncertain(err)
		}
		return o, nil
	}
	data := object(paid["data"])
	for target, source := range map[string]string{"originalReferenceNo": "originReferenceNo", "originalPartnerReferenceNo": "partnerReferenceNo", "orderNo": "orderNo", "nonceCode": "nonceCode"} {
		if str(data[source]) != "" {
			o.Gateway[target] = data[source]
		}
	}
	o.Status, o.PaymentStage = "pending", "awaiting_receipt"
	o.Message = "Permintaan pembayaran terkirim. Menunggu konfirmasi dan token PLN."
	o.ErrorCode = ""
	if err := e.saveOrder(o); err != nil {
		return nil, err
	}
	return e.reconcileLocked(ctx, a, o)
}
func (e *Engine) reconcile(ctx context.Context, id string) (*Order, error) {
	o, err := e.getOrder(id)
	if err != nil {
		return nil, err
	}
	unlock := e.lock(o.Username)
	defer unlock()
	o, err = e.getOrder(id)
	if err != nil {
		return nil, err
	}
	a, err := e.account(o.Username)
	if err != nil {
		return nil, err
	}
	return e.reconcileLocked(ctx, a, o)
}
func (e *Engine) reconcileLocked(ctx context.Context, a *Account, o *Order) (*Order, error) {
	ctx = e.traceOrder(ctx, o)
	if o.Status == "success" {
		if o.PostPurchaseQuota == nil || now()-num(o.PostPurchaseQuota["checkedAt"]) >= 15000 {
			e.updatePostPurchaseQuota(ctx, a, o)
			if err := e.saveOrder(o); err != nil {
				return nil, err
			}
		}
		return o, nil
	}
	if o.Hash == "" {
		return o, nil
	}
	// History is authoritative for issued tokens; never run payment-h5 during reconciliation.
	if o.VA != "" {
		_, _ = e.pln(ctx, a, "POST", "/adamantium/v1/payment/secure/payment-check", M{"va": o.VA})
	}
	if o.Status == "pending" && isAlloMethod(o.Method) && len(o.Gateway) > 0 && str(o.Gateway["nonceCode"]) != "" {
		_, _ = e.allo(ctx, "/api/v1/debit/payment-status-h5", M{"originalReferenceNo": o.Gateway["originalReferenceNo"], "originalPartnerReferenceNo": o.Gateway["originalPartnerReferenceNo"], "additionalInfo": M{"orderNo": o.Gateway["orderNo"]}, "nonceCode": o.Gateway["nonceCode"]})
	}
	historyHash := strings.ReplaceAll(o.Hash, "-INQUIRY", "-TRANSACTION")
	d, err := e.pln(ctx, a, "GET", "/api/v3/transactions/detail/"+pathEscape(historyHash)+"?include=status", nil)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Code == http.StatusNotFound {
			// The issued token may not be in PLN history yet. Preserve the
			// original payment error and never infer failure from this 404.
			if isAlloSetupFailure(o) {
				markAlloSetupFailure(o)
				if err := e.saveOrder(o); err != nil {
					return nil, err
				}
			}
			return o, nil
		}
		return o, err
	}
	h := object(d["data"])
	o.Receipt = h
	if va := str(h["va"]); va != "" {
		o.VA = va
	}
	token := findToken(h)
	if token != "" {
		clearAlloOTP(o)
		o.Status = "success"
		o.ErrorCode = ""
		o.PaymentStage = "completed"
		o.Message = "Pembelian berhasil. Token siap digunakan."
		o.Receipt["token"] = token
		e.updatePostPurchaseQuota(ctx, a, o)
	} else {
		if isAlloSetupFailure(o) {
			markAlloSetupFailure(o)
		} else if o.Status != "awaiting_otp" {
			o.Message = "Token belum tersedia. Cek status kembali; jangan ulangi pembayaran."
		}
	}
	if err = e.saveOrder(o); err != nil {
		return nil, err
	}
	return o, nil
}

var tokenPattern = regexp.MustCompile(`(?:\d{4}[ -]){4}\d{4}|\b\d{20}\b`)

func findToken(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for k, v := range t {
			if strings.EqualFold(k, "token") || strings.EqualFold(k, "token_number") {
				if m := tokenPattern.FindString(str(v)); m != "" {
					return m
				}
			}
		}
		if strings.Contains(strings.ToLower(str(t["label"])+str(t["title"])+str(t["name"])+str(t["key"])), "token") {
			if m := tokenPattern.FindString(str(t["value"])); m != "" {
				return m
			}
		}
		for _, v := range t {
			if s := findToken(v); s != "" {
				return s
			}
		}
	case []any:
		for _, v := range t {
			if s := findToken(v); s != "" {
				return s
			}
		}
	}
	return ""
}
func (e *Engine) allo(ctx context.Context, path string, body M) (M, error) {
	block, _ := pem.Decode([]byte(e.store.read().AlloKey))
	if block == nil {
		return nil, errors.New("konfigurasi signing Allo tidak tersedia")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("format signing Allo tidak valid")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("jenis signing Allo tidak valid")
	}
	payload := marshal(body)
	nonceBytes := make([]byte, 8)
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	for i := range nonceBytes {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return nil, errors.New("pembuatan nonce Allo gagal")
		}
		nonceBytes[i] = alphabet[n.Int64()]
	}
	nonce := string(nonceBytes)
	// Native Dart uses currentTimeMicros / 1000: milliseconds, not seconds.
	ts := fmt.Sprint(time.Now().UnixMilli())
	sig, err := signAllo(key, payload, nonce, ts)
	if err != nil {
		return nil, errors.New("signing Allo gagal")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://ipg.allobank.co.id/ipg-payment"+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json", "appId": "ipgh50001", "sign": hex.EncodeToString(sig), "nonce": nonce, "timestamp": ts, "sec-ch-ua-platform": "\"Android\"", "x-requested-with": "com.icon.pln123", "origin": "https://ipg.allobank.co.id"} {
		req.Header.Set(k, v)
	}
	d, err := doJSONAccepted(e.http, req, alloFlowCodes(path))
	var api *APIError
	if errors.As(err, &api) {
		return nil, &APIError{Code: api.Code, Message: api.Message, Source: "Allo", UpstreamCode: api.UpstreamCode}
	}
	return d, err
}

func signAllo(key *rsa.PrivateKey, payload []byte, nonce, timestamp string) ([]byte, error) {
	digest := sha256.Sum256([]byte("ipgh50001|" + nonce + "|" + timestamp + "||" + string(payload)))
	// Native PKCS1Encoding encrypts the raw SHA256 digest with the private key.
	// A standard RSA-SHA256 signature adds DigestInfo and is not equivalent.
	return rsa.SignPKCS1v15(rand.Reader, key, crypto.Hash(0), digest[:])
}
