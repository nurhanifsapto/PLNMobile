# API H2H Gerbang PLN

Alur ini mengikuti konsep [VCGamers Mitra Open API](https://documenter.getpostman.com/view/18660785/2s93sc3CBe#intro): cek pelanggan, buat order dengan `ref_id`, cek status, dan terima webhook. Nama endpoint, format tanda tangan, dan respons di bawah adalah kontrak **Gerbang PLN**, bukan kompatibilitas langsung dengan API VCGamers.

## Mengaktifkan

1. Buka **API H2H** di dashboard, aktifkan API, lalu simpan.
2. Salin **API key** dan **signing secret** yang muncul sekali ke backend web kamu. Jangan menaruhnya di JavaScript browser.
3. Untuk pembayaran lewat API, aktifkan opsi terpisah dan isi batas total per order. Opsi ini mati secara bawaan. MotionPay tetap perlu PIN di dashboard.
4. Buka **Webhook** untuk memasang URL callback dan secret webhook. Secret webhook berbeda dari secret H2H.

Server Go dan tunnel/hostname publik harus terus berjalan agar web kamu dapat memanggil API serta menerima webhook. Endpoint H2H hanya untuk panggilan backend-ke-backend.

## Autentikasi request

Kirim header:

```text
Authorization: Bearer <API_KEY>
X-Gerbang-Timestamp: <UNIX_DETIK>
X-Gerbang-Signature: sha256=<HMAC_HEX>
Content-Type: application/json
```

String yang ditandatangani berisi empat baris, dipisahkan karakter LF (byte 0x0A):

```text
<timestamp>
<METHOD_UPPERCASE>
<REQUEST_URI_PERSIS>
<SHA256_HEX_BODY_MENTAH>
```

`REQUEST_URI_PERSIS` adalah path beserta query string. Hash body GET memakai byte kosong. HMAC-SHA256 memakai **signing secret H2H**. Server menolak timestamp yang berbeda lebih dari 5 menit. Batas saat ini 60 request/menit untuk key tersebut.

Contoh PHP untuk menandatangani request:

```php
$method = 'POST';
$uri = '/integrations/v1/orders';
$body = json_encode([
  'ref_id' => 'web-27092026-001',
  'username' => '08xxxxxxxxxx',
  'meter' => '123456789012',
  'amount' => 20000,
  'method' => 'ALLOWALLET',
], JSON_UNESCAPED_SLASHES);
$timestamp = (string) time();
$message = implode(chr(10), [$timestamp, $method, $uri, hash('sha256', $body)]);
$signature = 'sha256=' . hash_hmac('sha256', $message, $signingSecret);

$ch = curl_init($baseUrl . $uri);
curl_setopt_array($ch, [
  CURLOPT_POST => true,
  CURLOPT_POSTFIELDS => $body,
  CURLOPT_HTTPHEADER => [
    'Authorization: Bearer ' . $apiKey,
    'X-Gerbang-Timestamp: ' . $timestamp,
    'X-Gerbang-Signature: ' . $signature,
    'Content-Type: application/json',
  ],
  CURLOPT_RETURNTRANSFER => true,
  CURLOPT_TIMEOUT => 120,
]);
$response = curl_exec($ch);
$httpCode = curl_getinfo($ch, CURLINFO_HTTP_CODE);
curl_close($ch);
```

Tandatangani body yang **persis sama** dengan byte yang dikirim. Jangan serialisasi JSON dua kali dengan urutan/format berbeda.

## Endpoint

| Metode | Path | Kegunaan |
| --- | --- | --- |
| GET | `/integrations/v1/products` | Grup PRABAYAR (`PLN_PREPAID`) dan PASCABAYAR (`PLN_POSTPAID`), termasuk daftar referensi nominal prabayar seperti `PLN_5000`, `PLN_10000`, dan `PLN_15000`. Setiap item `requiresCheck: true`; cek `/check` untuk ketersediaan meter. |
| GET | `/integrations/v1/error-codes` | Katalog kode gagal stabil milik Gerbang PLN. |
| GET | `/integrations/v1/accounts` | Akun PLN yang tersambung dan status sesinya. |
| POST | `/integrations/v1/balance` | Cek saldo dompet tertaut berdasarkan `username` dan `method`. |
| POST | `/integrations/v1/check` | Cek pelanggan prabayar, subsidi, daya, limit dan nominal. |
| POST | `/integrations/v1/check-postpaid` | Cek tagihan meter pascabayar tersimpan; baca saja, belum bisa order/bayar. |
| POST | `/integrations/v1/orders` | Buat order dengan `ref_id` unik. Bila auto-bayar Allo aktif, order baru langsung diproses untuk pembayaran. |
| GET | `/integrations/v1/orders` | Daftar paling banyak 100 order terbaru, termasuk order dashboard. |
| GET | `/integrations/v1/orders/{id}` | Status berdasarkan ID internal, nomor TRX, atau `ref_id`. |
| POST | `/integrations/v1/orders/{id}/pay` | Kirim pembayaran/siapkan checkout setelah opsi bayar API diaktifkan. |
| POST | `/integrations/v1/orders/{id}/refresh` | Cocokkan status dengan riwayat PLN tanpa mengirim debit lagi. |

### Cek saldo

Saldo dompet dapat dicek dengan `POST /integrations/v1/balance`, body `{"username":"08xxxxxxxxxx","method":"ALLOWALLET"}` atau `MOTIONPAY`. Respons memberi `isBinded`, `readable`, dan `amount` bila tersedia.

### Cek pelanggan

```json
{"username":"08xxxxxxxxxx","meter":"123456789012"}
```

Respons `data` berisi `group: PRABAYAR`, `productCode: PLN_PREPAID`, `name`, `meterNo`, `tariff`, `powerVA`, `subsidized`, dan `purchaseQuota.denominations` dengan `code`, `amount`, serta perkiraan `kwh`. Kode per nominal memakai format `PLN_<NOMINAL_RUPIAH>`, misalnya `PLN_5000` dan `PLN_20000` jika ditawarkan PLN untuk meter tersebut. Daftar ini diambil dari PLN setiap cek; jangan menganggap Rp20.000 sebagai nominal minimum. Kode produk adalah alias internal Gerbang PLN, bukan SKU resmi PLN. Limit kWh merupakan jatah pembelian bulanan, bukan sisa energi pada meter. Respons juga memuat `paymentMethods`: katalog metode pembayaran PLN Mobile untuk akun yang dipakai, dengan `method` (kode metode API ini), `code`, `name`, `active`, `linked`, `fee` (biaya admin PLN), dan `description` bila PLN menyertakannya. `active: false` berarti PLN Mobile menonaktifkan metode itu (tampil abu-abu di aplikasi); order dengan metode tersebut ditolak `PAYMENT_METHOD_UNAVAILABLE` sebelum order dibuat di PLN. Pakai `fee` untuk menghitung harga maksimum sebelum mengirim order; total penawaran tetap mengikuti angka PLN saat order. Setiap entri membawa `method` yang bisa dikirim ke `/orders` dan `flow`: `wallet` (didebit aplikasi: `ALLOWALLET`, `ALLOPAYLATER`, `MOTIONPAY`), `checkout` (`BILPAY`), atau `instruction` (transfer / virtual account, termasuk kunci turunan dari kode PLN seperti `MANDIRI_VA`). Order metode `instruction` berhenti di status `awaiting_payment` dengan `va`, `vaExpires`, `paymentUrl`, `methodName`, dan `paymentGuidance`; aplikasi tidak mendebit apa pun, token diambil lewat `/refresh` setelah transfer diterima PLN. Metode turunan hanya diterima bila PLN menawarkannya pada akun yang dipakai (`PAYMENT_METHOD_UNAVAILABLE` bila tidak).

### Cek tagihan pascabayar

`POST /integrations/v1/check-postpaid` menerima body `{"username":"08xxxxxxxxxx","meter":"123456789012"}`. Meter harus sudah tersimpan di akun PLN yang dipilih. Respons berisi `group: PASCABAYAR`, `productCode: PLN_POSTPAID`, identitas pelanggan, `billCount`, dan `billing` dari PLN. Rincian bulanan ada pada array `billing.billing_data`, termasuk `billing_date_for_human`, `kwh`, dan `total` jika disediakan PLN. Field lain dapat berubah menurut tagihan. Endpoint ini hanya untuk membaca tagihan. Order/bayar pascabayar belum tersedia di API ini. Endpoint native memakai **ID entri meter tersimpan** pada path billing; server mencari ID tersebut dari daftar meter sebelum memanggil PLN.

### Buat order

```json
{"ref_id":"web-27092026-001","username":"08xxxxxxxxxx","meter":"123456789012","product_code":"PLN_20000","amount":20000,"method":"ALLOWALLET"}
```

`product_code` boleh dipakai tanpa `amount`; nominal dibaca dari kode. Bila keduanya dikirim, nominal wajib cocok atau API mengembalikan HTTP 400. Request lama yang hanya memakai `amount` tetap diterima. Kode yang tersedia untuk meter tersebut selalu merujuk hasil `/check`. `ref_id` harus unik (1–80 karakter: huruf, angka, `.` `_` `:` `-`). Request dengan `ref_id` dan parameter yang sama mengembalikan order yang sama, termasuk setelah timeout. Menggunakan `ref_id` yang sama untuk parameter berbeda menghasilkan HTTP 409. Simpan `ref_id`, `id`, dan `transactionNo` di database web kamu.

Respons contoh:

```json
{"ok":true,"data":{"id":"id-internal","transactionNo":"TRX-2709202601","refId":"web-27092026-001","status":"quoted","meter":"123456789012","productCode":"PLN_20000","amount":20000,"fee":0,"total":20000,"method":"ALLOWALLET","expires":1790439600000}}
```

Status `quoted` berarti total siap dikonfirmasi. `transactionNo` menggunakan tanggal WIB dan nomor urut per hari. ID internal tidak berubah dan tetap menjadi kunci sistem.

Jika **Bayar otomatis order H2H baru via Allo** aktif di dashboard, `POST /orders` untuk metode `ALLOWALLET` atau `ALLOPAYLATER` langsung memulai pembayaran setelah quote terbentuk. Batas totalnya mengikuti pengaturan pembayaran API (maksimal Rp10.000.000). Respons bisa langsung `success`, `processing`, `unknown`, atau `failed`; lihat `data.status` dan pantau order/webhook sampai hasil akhir. `success` hanya diberikan ketika token PLN ditemukan. Pengulangan request dengan `ref_id` yang sama mengembalikan transaksi yang sama tanpa memulai debit otomatis kedua. Order lama, metode selain Allo, dan percobaan Order ulang tetap memakai `/pay` manual.

### Bayar

```json
{"total":20000}
```

Kirim ke `/integrations/v1/orders/{id}/pay` setelah memeriksa total dari respons quote. Bayar API harus aktif dan total tidak boleh melewati batas yang dipasang di dashboard. Untuk Allo Wallet, panggilan ini dapat mendebit saldo; untuk metode checkout, respons dapat berisi `paymentUrl`/`va`. MotionPay tidak menerima pembayaran lewat API karena PIN tetap dikonfirmasi di dashboard. Metode selain Allo belum semuanya teruji dengan pembayaran nyata; aktifkan hanya setelah verifikasi masing-masing metode.

Jika koneksi timeout atau status `unknown`, **jangan membuat pembayaran baru**. Ambil status order yang sama atau panggil `/refresh`. `success` hanya terjadi jika token ditemukan di struk PLN. Respons sukses memuat `token` dan `receipt`.

### Order ulang dan penawaran kedaluwarsa

Nomor `id`, `transactionNo`, dan `refId` **tetap sama**. Setiap percobaan mempunyai `attemptId` sendiri dan disimpan di `attempts`. Daftar transaksi tetap berisi satu baris; status, token, struk, dan webhook mengacu ke transaksi asal.

Di **Pengaturan → Transaksi gagal**, pilih **Langsung gagal** (default; status `failed`) atau **Pending untuk order ulang manual** (status `pending`, `canRetry:true`). Pilihan berlaku pada persiapan/penyiapan yang gagal sebelum debit. Timeout/debit yang belum pasti tetap `unknown`. Pilihan juga berlaku pada tampilan order lama; jika webhook aktif, perubahan status mengantrekan event.

1. Ambil `GET /integrations/v1/orders/{id-atau-ref_id}`. Periksa `canRetry` dan simpan `attemptId`.
2. Kirim `POST /integrations/v1/orders/{id-atau-ref_id}/retry` dengan `{"attemptId":"attempt-yang-gagal"}`. Status lama dicek; bila token ditemukan, hasil langsung sukses. Jika aman, respons berstatus `quoted` dengan `attemptId` dan total baru. Retry tidak mendebit saldo.
3. Konfirmasi total, lalu kirim `/orders/{id-yang-sama}/pay` dengan `{"total":20000,"attemptId":"attempt-baru-dari-quote"}`. Izin pembayaran dan batas total H2H tetap berlaku.
4. Pantau `GET /orders/{id-yang-sama}`, `POST /orders/{id-yang-sama}/refresh`, atau webhook. Status `success` hanya diberikan jika token PLN ditemukan; worker terus mengecek walaupun dashboard ditutup.

Request retry dengan `attemptId` yang sama mengembalikan percobaan yang sudah dibuat, termasuk setelah restart. Jika percobaan gagal lagi, ambil status terbaru lalu retry `attemptId` terbarunya. Body `{}` pada `/retry` hanya mengacu ke percobaan pertama. Setelah retry, `/pay` wajib menyertakan `attemptId` agar request lama yang terlambat tidak membayar percobaan baru. Jangan menjalankan retry otomatis tanpa batas.

Kode tambahan: `QUOTE_EXPIRED`, `PAYMENT_SETUP_EXPIRED`, `PAYMENT_SETUP_FAILED`, `ORDER_RETRY_UNSAFE`, `ATTEMPT_REQUIRED`, dan `ATTEMPT_MISMATCH`. Dua kode terakhir meminta attemptId dari penawaran terbaru yang sesuai.

### Kode gagal

Respons gagal H2H berisi `ok:false`, `errorCode`, dan pesan `error`. `errorCode` adalah **kode stabil Gerbang PLN**, bukan kode resmi PLNMobile/PLN. Daftar mesin tersedia lewat `GET /integrations/v1/error-codes`. Bila respons upstream memuat kode numerik, API juga mengirim `upstreamCode`, `upstreamHttpStatus`, dan `upstreamSource` (`PLN` atau penyedia pembayaran). Kode upstream dapat berubah menurut penyedia; jangan membuat keputusan debit hanya berdasarkan teks pesan.

| `errorCode` | Arti | Tindakan |
| --- | --- | --- |
| `PURCHASE_LIMIT_EXCEEDED` | `kwhSisa` dari PLN nol atau kurang, sementara batas bulanan terbaca. | Cek limit pelanggan; tunggu jatah berikutnya. |
| `DENOMINATION_UNAVAILABLE` | Nominal tidak ada dalam `denominations` hasil PLN. Penyebabnya **belum tentu** limit. | Ambil `/check` lagi dan pilih kode nominal yang tersedia. |
| `METER_INVALID` / `METER_TYPE_MISMATCH` | ID meter salah atau jenis prabayar/pascabayar tidak cocok. | Periksa nomor dan grup produk. |
| `POSTPAID_METER_NOT_SAVED` | Meter pascabayar belum disimpan pada akun PLN. | Tambahkan lewat Data PLN. |
| `SESSION_EXPIRED` | Sesi akun PLN harus login ulang. | Login PIN/OTP di dashboard. |
| `ORDER_IN_PROGRESS` / `REF_ID_CONFLICT` | Ada transaksi belum pasti atau `ref_id` dipakai untuk parameter lain. | Periksa order lama; gunakan `ref_id` baru hanya untuk transaksi yang benar-benar berbeda. |
| `PAYMENT_STATUS_UNKNOWN` | Hasil debit belum pasti. | Cek order yang sama dan `/refresh`; **jangan debit ulang**. |
| `PAYMENT_METHOD_UNAVAILABLE` | PLN Mobile menonaktifkan metode untuk pembelian ini; `message` memuat alasan PLN. Tidak dialihkan ke akun lain. | Pakai metode lain atau nominal lain; cek `paymentMethods` pada `/check`. |
| `PAYMENT_METHOD_NOT_LINKED` | Dompet belum tertaut pada akun PLN yang dipakai. Failover mencoba akun berikutnya. | Tautkan dompet pada akun itu atau kirim `username` lain. |
| `PAYMENT_METHOD_MISMATCH` | PLN menetapkan metode lain dari yang diminta; penawaran tidak dibuat. | Laporkan; jangan ulangi otomatis sampai penyebabnya jelas. |
| `UPSTREAM_UNAVAILABLE` / `UPSTREAM_REJECTED` | Koneksi gagal atau upstream menolak request. | Lihat HTTP/kode upstream dan status order sebelum mencoba lagi. |

Contoh limit habis saat membuat order:

```json
{"ok":false,"errorCode":"PURCHASE_LIMIT_EXCEEDED","error":"cek meter: sisa limit pembelian kWh habis; cek limit dan pilihan nominal pada detail pelanggan","data":{"status":"prepare_failed","errorCode":"PURCHASE_LIMIT_EXCEEDED"}}
```

PLNMobile menyediakan `kwhMax`, `kwhPakai`, `kwhSisa`, `messageLimit`, `messageDenom`, dan daftar nominal melalui denom-list. Tidak ditemukan tabel kode numerik tetap untuk setiap kondisi limit pada artefak yang diperiksa. Karena itu pemetaan limit di atas memakai data terstruktur tersebut; `upstreamCode` hanya dikirim kalau PLN benar-benar menyertakannya.

### Webhook

Aktifkan di menu **Webhook**. Event `order.status_changed` memuat `data.order` termasuk `id`, `transactionNo`, `refId`, status, biaya, dan token/struk ketika sukses. Lihat [panduan webhook](WEBHOOK.md) untuk tanda tangan, pengiriman ulang, dan idempotensi penerima.

## Batas verifikasi

Tes API menggunakan server PLN simulasi dan memastikan `ref_id` idempoten serta pembayaran API tertutup saat opsi belum aktif. Uji baca langsung pada satu meter pascabayar tersimpan mengembalikan HTTP 200 dari endpoint billing setelah memakai ID entri meter. Belum ada pembayaran pascabayar atau debit nyata melalui H2H. API ini belum menyediakan saldo reseller, langganan SaaS, atau kompatibilitas drop-in dengan VCGamers.


Allo PayLater otomatis: kirim `method: ALLOPAYLATER` untuk tenor 1 bulan. Biaya dan tanggal diambil dari Allo; total pelunasan termasuk biaya harus dalam batas API. Rincian kredit ada di `payLater`. Lihat [panduan Allo PayLater](ALLO-PAYLATER.md).

OTP Allo: status `awaiting_otp` dapat dilanjutkan dari dashboard, atau endpoint `/orders/{id}/otp` dan `/orders/{id}/otp/resend`. Gunakan `attemptId` dan `alloOtp.challengeId` terbaru; endpoint verifikasi menerima `otp` 6 digit. Sesi tersimpan terenkripsi, kode OTP tidak disimpan. Rincian ada di [panduan Allo PayLater](ALLO-PAYLATER.md).
# Akun pembayaran tersimpan

Di **Pengaturan → Akun pembayaran**, pilih akun PLN lalu klik **Simpan akun pembayaran**.
Pilihan disimpan di server dan menjadi akun untuk cek pelanggan, saldo, dan order H2H baru,
menggantikan `username` yang dikirim integrator. Dashboard memakai akun ini sebagai pilihan awal.
Pilihan **Ikuti akun masing-masing order** mengembalikan pemilihan H2H ke `username` request.

Order/ref_id yang sudah dibuat tetap memakai akun asal, termasuk pembayaran dan retry.
Pengiriman ulang ref_id harus tetap memakai parameter request awal. Respons dan webhook
memuat `username` aktual serta `requestedUsername` dan `accountOverridden: true` jika akun
request diganti oleh pengaturan. Pilihan akun tidak mengubah metode pembayaran atau tenor.

