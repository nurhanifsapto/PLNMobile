package main

import (
	"errors"
	"strconv"
	"strings"
)

// Failure codes are the stable Gerbang PLN API contract, not PLN-issued codes.
type Failure struct {
	Code    string
	Message string
	Cause   error
}

func (e *Failure) Error() string { return e.Message }
func (e *Failure) Unwrap() error { return e.Cause }

func failureCode(err error, order *Order) string {
	if order != nil && order.Status == "unknown" {
		return "PAYMENT_STATUS_UNKNOWN"
	}
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Code
	}
	if errors.Is(err, errBlockedOrder) {
		return "ORDER_IN_PROGRESS"
	}
	if errors.Is(err, errExternalRefExists) || (err != nil && strings.Contains(err.Error(), "ref_id sudah")) {
		return "REF_ID_CONFLICT"
	}
	var upstream *APIError
	if errors.As(err, &upstream) {
		return "UPSTREAM_REJECTED"
	}
	return "REQUEST_FAILED"
}

func failureResponse(err error, order *Order) M {
	result := M{"error": err.Error(), "errorCode": failureCode(err, order)}
	var upstream *APIError
	if errors.As(err, &upstream) {
		source := upstream.Source
		if source == "" {
			source = "PLN"
		}
		result["upstreamSource"] = source
		result["upstreamHttpStatus"] = upstream.Code
		if upstream.UpstreamCode != 0 {
			result["upstreamCode"] = upstream.UpstreamCode
		}
	}
	return result
}

func unavailableDenomination(q M) error {
	max, maxErr := strconv.ParseFloat(strings.ReplaceAll(str(q["kwhMax"]), ",", "."), 64)
	remaining, remainingErr := strconv.ParseFloat(strings.ReplaceAll(str(q["kwhSisa"]), ",", "."), 64)
	if maxErr == nil && remainingErr == nil && max > 0 && remaining <= 0 {
		return &Failure{Code: "PURCHASE_LIMIT_EXCEEDED", Message: "sisa limit pembelian kWh habis; cek limit dan pilihan nominal pada detail pelanggan"}
	}
	return &Failure{Code: "DENOMINATION_UNAVAILABLE", Message: "nominal tidak tersedia untuk meter ini; cek sisa limit dan pilihan nominal pada detail pelanggan"}
}

func integrationFailureCatalog() []M {
	return []M{
		{"code": "INVALID_REQUEST", "meaning": "parameter atau body request tidak valid"},
		{"code": "AUTH_FAILED", "meaning": "API key, timestamp, atau signature H2H ditolak"},
		{"code": "RATE_LIMITED", "meaning": "batas request H2H tercapai"},
		{"code": "INTEGRATION_DISABLED", "meaning": "API H2H belum diaktifkan"},
		{"code": "METER_INVALID", "meaning": "nomor atau data meter tidak valid"},
		{"code": "METER_TYPE_MISMATCH", "meaning": "jenis meter tidak cocok dengan produk"},
		{"code": "POSTPAID_METER_NOT_SAVED", "meaning": "meter pascabayar belum tersimpan pada akun PLN"},
		{"code": "SESSION_EXPIRED", "meaning": "sesi akun PLN harus login ulang"},
		{"code": "PURCHASE_LIMIT_EXCEEDED", "meaning": "PLN menunjukkan sisa jatah kWh habis"},
		{"code": "DENOMINATION_UNAVAILABLE", "meaning": "nominal tidak ada dalam daftar yang disediakan PLN untuk meter"},
		{"code": "ORDER_IN_PROGRESS", "meaning": "ada order serupa yang status pembayarannya belum pasti"},
		{"code": "REF_ID_CONFLICT", "meaning": "ref_id sudah digunakan dengan parameter lain"},
		{"code": "PAYMENT_NOT_ENABLED", "meaning": "pembayaran lewat API tidak diaktifkan atau dibatasi"},
		{"code": "PAYMENT_METHOD_UNAVAILABLE", "meaning": "PLN Mobile menonaktifkan metode ini untuk pembelian tersebut (abu-abu di aplikasi); lihat message untuk alasan dari PLN"},
		{"code": "PAYMENT_METHOD_NOT_LINKED", "meaning": "dompet belum tertaut pada akun PLN yang dipakai"},
		{"code": "PAYMENT_METHOD_MISMATCH", "meaning": "PLN menetapkan metode lain dari yang diminta; penawaran tidak dibuat"},
		{"code": "PAYMENT_STATUS_UNKNOWN", "meaning": "hasil pembayaran belum pasti; periksa order yang sama, jangan kirim debit ulang"},
		{"code": "PAYMENT_SETUP_FAILED", "meaning": "PLN mengembalikan halaman gagal sebelum debit Allo; gunakan /retry untuk penawaran pengganti"},
		{"code": "PAYMENT_SETUP_EXPIRED", "meaning": "PLN menyatakan sesi pembayaran kedaluwarsa sebelum debit Allo; gunakan /retry"},
		{"code": "MANUALLY_CLOSED_UNPAID", "meaning": "pengguna menutup transaksi setelah memeriksa saldo dan riwayat; status webhook failed"},
		{"code": "QUOTE_EXPIRED", "meaning": "penawaran kedaluwarsa; gunakan /retry dan konfirmasi total penawaran baru"},
		{"code": "ORDER_RETRY_UNSAFE", "meaning": "order belum aman untuk diulang; periksa status pembayaran"},
		{"code": "ATTEMPT_REQUIRED", "meaning": "kirim attemptId dari penawaran terbaru untuk pembayaran order ulang"},
		{"code": "ATTEMPT_MISMATCH", "meaning": "percobaan pembayaran tidak sesuai atau sudah diganti"},
		{"code": "UPSTREAM_UNAVAILABLE", "meaning": "koneksi ke PLN atau penyedia pembayaran gagal atau timeout"},
		{"code": "UPSTREAM_REJECTED", "meaning": "PLN atau penyedia pembayaran menolak request; lihat upstreamCode bila ada"},
		{"code": "NOT_FOUND", "meaning": "endpoint atau order tidak ditemukan"},
		{"code": "METHOD_NOT_ALLOWED", "meaning": "metode HTTP tidak didukung"},
		{"code": "REQUEST_FAILED", "meaning": "kegagalan lain yang belum memiliki klasifikasi spesifik"},
	}
}
