# Webhook transaksi Gerbang PLN

## Menyambungkan web

1. Buka **Webhook** di dashboard.
2. Isi URL endpoint **HTTPS publik** di web kamu, aktifkan, lalu tekan **Simpan webhook**.
3. Salin *signing secret* yang muncul sekali dan simpan di backend penerima. Secret bisa diganti; penggantian otomatis menjeda webhook sampai diaktifkan lagi.
4. Tekan **Kirim event tes**. Lihat HTTP status di **Riwayat pengiriman**.
5. Setiap order mempunyai tab **Webhook** untuk melihat hasil dan mengirim snapshot status terbaru. Tombol ini tidak mengulangi pembayaran PLN.

Server Gerbang PLN dan tunnel/akses internet harus berjalan agar event dapat dikirim. Endpoint harus menggunakan domain publik di HTTPS port 443. URL lokal, IP literal, redirect, dan HTTP biasa ditolak. Webhook menyertakan data pelanggan dan token pada order berhasil; lindungi endpoint dan penyimpanan di web penerima.

## Event dan payload

`order.status_changed` dikirim setiap status order berubah ketika webhook aktif. `order.snapshot` dikirim saat tombol **Kirim status sekarang** ditekan. `webhook.test` dipakai untuk tes koneksi. Order lama yang dibuat sebelum webhook aktif tidak dikirim otomatis; kirim snapshot dari detail order jika diperlukan.

Server mengecek ulang order berstatus `pending`, `unknown`, atau `awaiting_payment` di latar belakang (maksimal dua order tiap 30 detik, jeda minimal dua menit per order, untuk order tujuh hari terakhir). Jika riwayat PLN kemudian memuat token, status berubah menjadi `success` dan callback otomatis masuk antrean. Pengecekan ini tidak mengirim debit ulang. Endpoint `/refresh` tetap tersedia untuk pemeriksaan manual.

Contoh event berhasil (nilai contoh, bukan transaksi nyata):

```json
{
  "id": "id-event-unik",
  "type": "order.status_changed",
  "createdAt": 1790439309492,
  "data": {
    "order": {
      "id": "id-internal-order",
      "transactionNo": "TRX-2709202601",
      "refId": "web-27092026-001",
      "status": "success",
      "message": "Pembelian berhasil. Token siap digunakan.",
      "paymentStage": "completed",
      "username": "081234567890",
      "meter": "123456789012",
      "productCode": "PLN_20000",
      "amount": 20000,
      "fee": 0,
      "total": 20000,
      "method": "ALLOWALLET",
      "created": 1790439304173,
      "updated": 1790439309492,
      "va": "",
      "token": "1111 2222 3333 4444 5555",
      "receipt": {"token": "1111 2222 3333 4444 5555"}
    }
  }
}
```

`transactionNo` adalah nomor ramah manusia, format `TRX-DDMMYYYYNN` menurut WIB. Nomor urut dimulai `01` setiap hari dan melanjutkan `100` jika lebih dari 99 order. `refId` adalah ID dari web pemanggil API H2H, dan kosong untuk order dari dashboard. `id` order adalah ID internal yang tidak berubah dan dipakai sistem untuk idempotensi. Cari riwayat memakai nomor TRX atau refId. Jangan menjadikan nomor TRX sebagai satu-satunya bukti pembayaran; cek `status` dan token pada struk.

Status penting: `quoted` siap dikonfirmasi, `processing` sedang diproses, `awaiting_payment` menunggu pembayaran di penyedia, `pending` menunggu token, `unknown` perlu dicek, `success` token tersedia, dan `failed` gagal. Pada `unknown`, jangan otomatis melakukan order atau debit baru. Jika pengguna menutup transaksi manual setelah memeriksa saldo/riwayat dan menyatakan tidak terbayar, webhook mengirim `status: "failed"`, `errorCode: "MANUALLY_CLOSED_UNPAID"`, `resolution: "manual_unpaid"`, `closedAt`, dan `closedFromStatus`. Token yang kemudian muncul di riwayat PLN tetap dapat mengubah status menjadi `success`.

## Padanan alur Mitra VCGamers

[Dokumentasi webhook Mitra VCGamers](https://documenter.getpostman.com/view/18660785/2s93sc3CBe#webhook-setup) membedakan event transaksi baru, perubahan status, top up, dan perubahan produk. Gerbang PLN mengirim `order.status_changed` sejak order pertama disimpan dan pada setiap perubahan status. `order.snapshot` adalah padanan kirim ulang status; tombol **Coba lagi** mengirim kembali event gagal dengan ID delivery yang sama. Top up saldo dan perubahan katalog produk belum menjadi sumber event Gerbang PLN.

Payload Gerbang PLN **berbeda** dari JSON Mitra VCGamers (`vendor_id`, `message_type`, `data.code`, `data.ref_id`, `data.status`). Web penerima perlu membaca `data.order.transactionNo`, `data.order.refId`, dan `data.order.status`. Nilai `quoted`, `processing`, `pending`, `unknown`, dan `awaiting_payment` berarti belum sukses; `success` baru dikirim saat token ditemukan. Jangan menyamakan `prepare_failed` dengan `REFUND` karena belum tentu ada debit.

## Verifikasi tanda tangan

Header setiap POST:

- `X-Gerbang-Event`: jenis event.
- `X-Gerbang-Delivery`: ID event unik, tetap sama pada percobaan ulang.
- `X-Gerbang-Timestamp`: waktu pengiriman dalam detik Unix.
- `X-Gerbang-Signature`: `sha256=<hex HMAC-SHA256>`.

Hitung HMAC-SHA256 dengan *signing secret* dan pesan berupa **teks timestamp + titik + byte body mentah**, yaitu `timestamp + "." + rawBody`. Bandingkan secara *constant time*. Tolak timestamp yang berbeda lebih dari 5 menit dari jam server dan simpan `X-Gerbang-Delivery` untuk mengabaikan event duplikat. Verifikasi harus dilakukan sebelum JSON dibaca atau body diserialisasi ulang, karena format byte harus persis sama.

Balas HTTP 2xx setelah event diterima dan tersimpan. Status selain 2xx, timeout, dan koneksi gagal akan dicoba ulang hingga 8 kali. Karena proses bisa berhenti tepat setelah penerima memproses event, pengiriman bersifat **at-least-once**: web penerima wajib idempoten berdasarkan ID delivery. Riwayat dan tombol **Coba lagi** tersedia di dashboard. Webhook tidak pernah memicu ulang pembayaran.

Riwayat pengiriman menyimpan waktu, status HTTP, pesan error, dan cuplikan respons callback untuk setiap percobaan. Cuplikan dibatasi 512 byte dan teks panjang yang tampak sensitif disamarkan. Header `X-Gerbang-Delivery` tetap sama saat percobaan ulang event yang sama; `order.snapshot` membuat event baru untuk status terkini.

## Contoh penerima Go

```go
func webhookHandler(secret string, seen func(string) bool, save func(string, []byte) error) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost { http.Error(w, "method", 405); return }
        r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
        body, err := io.ReadAll(r.Body)
        if err != nil { http.Error(w, "body", 400); return }
        ts := r.Header.Get("X-Gerbang-Timestamp")
        seconds, err := strconv.ParseInt(ts, 10, 64)
        if err != nil || math.Abs(float64(time.Now().Unix()-seconds)) > 300 {
            http.Error(w, "timestamp", 401); return
        }
        mac := hmac.New(sha256.New, []byte(secret))
        mac.Write([]byte(ts + "."))
        mac.Write(body)
        expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
        if !hmac.Equal([]byte(expected), []byte(r.Header.Get("X-Gerbang-Signature"))) {
            http.Error(w, "signature", 401); return
        }
        id := r.Header.Get("X-Gerbang-Delivery")
        if id == "" { http.Error(w, "id", 400); return }
        if !seen(id) {
            if err := save(id, body); err != nil { http.Error(w, "storage", 500); return }
        }
        w.WriteHeader(http.StatusNoContent)
    }
}
```

Implementasikan `seen` dan `save` secara atomik di database penerima agar dua kiriman paralel dengan ID sama tidak diproses dua kali.
