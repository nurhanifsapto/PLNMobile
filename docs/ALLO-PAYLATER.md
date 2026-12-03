# Allo PayLater otomatis, tenor 1 bulan

Pengaturan server **Otomatis pakai Allo PayLater 1 bulan untuk H2H Allo**
mengarahkan order H2H baru dengan `ALLOWALLET` atau metode kosong menjadi
`ALLOPAYLATER`. Pengirim lama tidak perlu diubah. Akun tetap mengikuti `username`
request. Pengaturan disimpan di vault dan bisa diubah di tab Integrasi.
Respons menunjukkan metode aktual serta `requestedMethod`/`methodOverridden`.
Pengulangan `ref_id` mengembalikan order aslinya, bahkan jika pengaturan berubah.
Order lama tidak dikonversi atau dibayar ulang. Metode lain yang dikirim eksplisit
tetap dihormati. Pembayaran otomatis tetap mengikuti izin dan batas total API.

Pilih **Allo PayLater · otomatis 1 bulan** pada dashboard, atau kirim
`"method":"ALLOPAYLATER"` saat membuat order H2H. Metode ini menggunakan gateway
PLN `allo-paylater`, lalu memilih sumber dana PayLater pada Allo. `ALLOWALLET`
tetap membayar dari saldo wallet. Tidak ada penggantian sumber dana otomatis.

Jika auto-bayar H2H sudah aktif, order baru ALLOPAYLATER dibayar otomatis.
Jika belum, gunakan `/integrations/v1/orders/{id}/pay` dengan total penawaran.
Request duplikat, restart, dan refresh status tidak mengirim pembayaran ulang.

Backend mengonfirmasi total PLN, memeriksa status aktif, tunggakan, review, dan
limit PayLater, lalu meminta rencana pelunasan. Backend hanya memilih
`loanTerms: "1"`, walaupun pilihan pertama dari penyedia memiliki tenor berbeda.
Biaya, total pelunasan, dan tanggal berasal dari Allo. Poin tidak dipakai.
Ketiadaan tenor 1 bulan atau data yang tidak valid menghentikan pembayaran.

`total` tetap merupakan nilai pembayaran PLN. `payLater.repaymentAmount` adalah
total pelunasan kredit termasuk biaya; `payLater.payDueDate` adalah jatuh tempo.
Rincian muncul pada detail transaksi, JSON, respons H2H, dan webhook. Batas total
H2H juga diberlakukan pada total pelunasan, termasuk biaya Allo. Quote PLN belum
memuat biaya kredit: biaya baru tersedia setelah sesi Allo dibuat pada tahap pay.

Allo dapat meminta OTP (kode 82491214/82491210). Transaksi berubah menjadi
`awaiting_otp`; detail transaksi menyediakan kolom OTP 6 digit dan tombol kirim
ulang. Jika kode belum terkirim, klik **Kirim OTP** terlebih dahulu. Kirim ulang
mengikuti jeda 180 detik dari checkout resmi. OTP tidak disimpan atau dicatat.
Sesi verifikasi disimpan terenkripsi agar tetap bisa dilanjutkan setelah restart.
Verifikasi meneruskan transaksi yang sama tanpa mengulang `payment-h5`.

Untuk H2H, gunakan `POST /integrations/v1/orders/{id}/otp` dengan
`{"attemptId":"...","challengeId":"...","otp":"123456"}`. Ambil `attemptId`
dan `alloOtp.challengeId` dari respons order terbaru. Kirim ulang menggunakan
`POST /integrations/v1/orders/{id}/otp/resend`, body sama tanpa `otp`.
Signature H2H dan izin pembayaran tetap diwajibkan. Setelah kode salah atau
pengiriman ulang, ambil challengeId baru dari respons sebelum mengirim lagi.
Status/field OTP juga dikirim melalui webhook; nonce dan chargeToken tetap privat.

Jika OTP salah dan Allo menyediakan sesi lanjutan, pengguna bisa mengoreksi kode.
Sesi kedaluwarsa, batas percobaan, atau timeout setelah verifikasi tidak memicu
pengulangan otomatis; cek status pembayaran sebelum melanjutkan.
Keberhasilan lokal hanya ditetapkan setelah token diterima dari riwayat PLN.

## Dasar protokol, diperiksa 30 September 2026

Satu GET katalog `/adamantium/v1/payment/gateway/list?product=PREPAID`
mengonfirmasi kode terpisah `allo-wallet` dan `allo-paylater` pada layanan PLN.

Sumber: JavaScript publik [checkout Allo](https://ipg.allobank.co.id/), build
`f10f5768.flag`, modul `pages-v2-payment-payment.js` dan
`pages-v2-payment-paylater-confirmation.js` di `/static/js/`.

1. `payment-order-confirm` mengembalikan `nonceCode` untuk pembayaran dan
   `nonceCodeForCalculation` untuk simulasi, beserta status kelayakan.
2. POST `/api/v1/payment/paylater-repayment-plan` membawa referensi order,
   `paylaterPaymentAmount`, `point: "0.00"`, dan nonce simulasi.
3. Ambil `calculationResultList` dengan `loanTerms: "1"`; format tanggal dari
   `YYYYMMDD` menjadi `YYYY-MM-DD` mengikuti formatter checkout.
4. POST `/api/v1/payment/payment-h5` memakai nonce pembayaran hasil konfirmasi,
   `payOptionDetails.payMethod: "01"`, dan `paylaterParam` berisi `loanTerm`,
   `feeRatio`, `payDueDate`, `firstPaymentDueDate`. Nonce baru dari simulasi
   tidak menggantikan nonce pembayaran.

OTP mengikuti modul publik `pages-v2-common-verification.js` pada build yang
sama: POST `/api/v1/otp/payment-verification` membawa `otp`, `referenceNo`,
`partnerReferenceNo`, `chargeToken`, `orderNo`, dan `nonceCode`. Kirim ulang
melalui `/api/v1/otp/payment-generate` memakai konteks transaksi dan
`otpSendStatus`. Hasil kirim ulang memberikan `nonceCodeVerifyOtp` baru.

Pengujian otomatis memakai upstream palsu: tenor bukan pilihan pertama,
kelayakan/limit, biaya/tanggal invalid, batas H2H, OTP, timeout, persistensi,
restart, duplikat, dan penerbitan token. Tidak ada pinjaman/debit nyata dilakukan
sebagai pengujian. Penerimaan pembayaran nyata oleh penyedia belum terverifikasi.
