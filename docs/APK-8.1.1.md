# Penyesuaian checkout PLN Mobile 8.1.1

Tanggal: 30 September 2026. Target: backend Go di folder PLN, termasuk order H2H Allo PayLater.

## Bukti dari APK

Sampel APKM: `com.icon.pln123_8.1.1-800010100_3arch_7dpi_24lang_cab08414bc02465f77e59ff452b57435_apkmirror.com.apkm`.

SHA256: `874EAFD7CEECC773A257B86D7C2388A83B32216A39FF854EC79E0A373E8E2D19`.

AOTopsy pada `libapp.so` arm64 menghasilkan bukti di `analysis/aotopsy_output/asm`:

| Tahap | Path relatif PaymentApi | Bukti |
|---|---|---|
| Buat order | `v1/payment/secure/inquiry/push-order` | `PaymentApi/pushOrder_37bb80.txt`, PC `0xdc2604` |
| Pilih metode/cek biaya | `v2/payment/secure/inquiry/check-fee` | `PaymentApi/checkFee_5475a4.txt`, PC `0xf8e028` |
| Konfirmasi | `v1/payment/secure/confirm-payment?orderID=…&latitude=…&longitude=…` | `PaymentApi/confirmPayment_bc8178.txt`, PC `0x160ebec`–`0x160ec20` |
| Proses pembayaran | `v2/payment/secure/inquiry/process` | `PaymentApi/inquiryProcess_bc78d4.txt`, PC `0x160e358` |

Host dan prefix `/adamantium/` menggunakan konfigurasi Go yang sudah merespons pada sesi ini. Tabel di atas membuktikan path relatif dari APK, bukan hasil capture jaringan perangkat Android.

`_PaymentPageState@3722022042/confirmPayment_bc7ce0.txt` menunjukkan lokasi nullable sebelum pemanggilan provider (`0x160e6d0`–`0x160e768`). Interpolasi Dart mengirim literal `null` bila lokasi tidak ada. Dashboard menggunakan cabang ini; tidak mengarang koordinat GPS. Konfirmasi menandatangani body `{}`; parameter order/lokasi berada di query.

`Utils/computeHmac_37bef8.txt` menyusun `prefix.body.timestamp`, memakai key UTF-8, HMAC dan output digest string. Timestamp berasal dari mikrodetik dibagi 1000. Rumus HMAC Go dipertahankan; tidak mengganti key tersimpan. `getResponseApi_1171c8.txt` mengambil versi melalui `PackageInfo.fromPlatform` dan menambahkan header versi/perangkat. Konstanta versi Go diperbarui menjadi `8.1.1`.

## Perubahan

- Cek biaya dan proses memakai v2; push-order/konfirmasi tetap v1.
- Konfirmasi menyertakan `latitude=null&longitude=null` dengan reference ter-escape.
- Framing chunked dan cookie sesi yang sudah ada dipertahankan untuk v1 dan v2.
- Respons proses menerima `data.url` serta fallback top-level `url`, sesuai PaymentPage.
- Log diagnostik mencatat versi dan route checkout yang diizinkan, tanpa query/order reference/token.
- Health endpoint menampilkan `plnAppVersion` agar binary aktif bisa dikenali.
- `go.mod` memakai Go 1.26 sesuai compiler lokal. `build.ps1 -Output pln-web.next.exe` dapat membangun kandidat sementara server lama berjalan.

## Verifikasi dan batas kesimpulan

`go test ./...` lulus, termasuk kontrak checkout 8.1.1, H2H Allo PayLater, batas total, OTP, cookie, dan pencegahan pembayaran ulang. Kontrak baru memakai server lokal: path lengkap, payload, access token, versi, query konfirmasi, timestamp, signature atas bytes body, dan satu kali proses setelah redirect gagal.

Ini memperbaiki perbedaan protokol yang terbukti. Kegagalan terdahulu terjadi saat PLN mengembalikan URL `payment-check/failed` sebelum konfirmasi/debit Allo. Belum ada bukti bahwa perbedaan versi adalah satu-satunya penyebab. Tes lokal dan katalog metode baca-saja tidak membuktikan debit/penerbitan token berhasil. Penyelesaian transaksi nyata tetap perlu diverifikasi dari status PLN/Allo dan token, bukan HTTP 200 saja.

Gunakan penawaran baru untuk mencoba versi ini; penawaran lama tidak diproses ulang otomatis. Pengaturan H2H, akun, dan auto-pay tidak diubah oleh update.

## Hasil pemasangan

- Tes katalog baca-saja ke PLN dengan header 8.1.1 berhasil: `allo-wallet` dan `allo-paylater` tersedia dalam respons. Tidak membuat order atau debit.
- Build melalui `build.ps1 -Output pln-web.next.exe` berhasil dengan Go 1.26.4; seluruh tes lokal lulus.
- Server lokal diganti dan aktif pada 30 September 2026 pukul 17:56 WIB. `/api/health` mengembalikan `plnAppVersion: 8.1.1`.
- Backup binary sebelumnya: `data/go/backups/pln-web-before-811-20260930-175626.exe`. Backup sumber sebelum perubahan: `data/go/backups/source-before-811-20260930-175057.zip`.
- Catatan transaksi yang ada tetap tersimpan. Pemeriksaan setelah pemasangan menemukan tujuh order; order terakhir `TRX-3009202607` masih dibuat oleh binary lama (event request belum memuat `appVersion`). Tidak ada transaksi nyata baru yang dijalankan oleh agen dalam verifikasi update ini.

## Perbandingan manual dan H2H, 30 September 2026

Transaksi pengguna `TRX-3009202609` dan `TRX-3009202612` berhasil lewat Go versi 8.1.1 dengan Allo Wallet Rp5.000; riwayat PLN mengembalikan token. Ini memverifikasi alur Wallet untuk kondisi kedua transaksi tersebut.

`TRX-3009202610` adalah H2H otomatis Allo Wallet Rp500.000 pada meter berbeda. Auto-pay memang berjalan, lalu PLN mengembalikan redirect gagal sebelum request ke Allo. Input H2H berupa nomor meter (11 digit); kode lama memakai input langsung sebagai `customerId`, walaupun hasil cek PLN sudah menyediakan `meter_id`. Input dua transaksi sukses berupa ID pelanggan (12 digit).

Bukti APK: `InquiryModel/new_InquiryModel.fromJson_14a490.txt` membaca `meter_id` pada PC `0xb91cf8` dan menyimpannya ke field offset 59 pada `0xb91d4c`. `_PaymentPageState@3722022042/_pushOrder@3722022042_5466c4.txt` memuat field 59 pada `0xf8d0bc`, lalu meneruskannya sebagai X5 ke provider. `PaymentProvider/pushOrder_379d1c.txt` mengisi `customerId` dari argumen itu pada `0xdc07d8`–`0xdc07e4`.

Perbaikan lanjutan memakai `MeterData.meter_id` yang valid sebagai `customerId`; input awal tetap disimpan agar respons H2H dan idempotensi `ref_id` konsisten. Jika data tidak menyediakan ID valid, fallback tetap ke input awal. Pemblokiran order dengan hasil belum pasti mengenali kedua identitas meter agar pergantian nomor meter/ID pelanggan tidak membuka jalan pembayaran duplikat. Tes H2H memeriksa payload hasil pemetaan dan satu kali auto-pay untuk request duplikat. Log hanya menyimpan boolean pemetaan, bukan nomor pelanggan.

Faktor lain yang terverifikasi:

- Akun Wallet sama untuk transaksi otomatis dan manual, tetapi meter serta nominal berbeda. Pembacaan saldo saat diagnosis cukup untuk Rp5.000 dan tidak cukup untuk Rp500.000. Ini snapshot saat diagnosis, bukan bukti saldo tepat pada saat order gagal.
- `TRX-3009202611` merupakan PayLater manual Rp5.000. Sesi PLN, konfirmasi Allo, dan simulasi tenor berhasil; `payment-h5` ditolak kode `82491217`, pesan `Account is not activated`. Status sebelumnya unknown kemudian ditutup manual oleh pengguna. Pembayaran tidak boleh dikirim ulang otomatis.
- Auto-pay H2H aktif; pengalihan otomatis Wallet ke PayLater tidak aktif. Perbaikan tidak mengganti sumber dana atau pengaturan akun.

Pemetaan nomor adalah perbedaan request yang terbukti dan sudah diperbaiki. Belum dilakukan transaksi nyata baru untuk membuktikan hasil H2H setelah perbaikan; tidak menganggap seluruh penolakan PLN disebabkan satu faktor. Label error penyedia diubah menjadi `Allo` karena transport dipakai Wallet dan PayLater. Health build ini menampilkan `checkoutRevision: 811-customer-id`.
