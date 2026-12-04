# Pemeriksaan PLN Mobile 8.1.4 terhadap kontrak checkout 8.1.1

Tanggal: 4 Desember 2026. Sampel: `com.icon.pln123_8.1.4-800010408_3arch_7dpi_24lang_d1ea436072dd3b56fc39b0870085dc26_apkmirror.com.apkm` di folder proyek.

## Cara memeriksa dan batasnya

`libapp.so` arm64 (25,9 MB) diambil dari `split_config.arm64_v8a.apk` di dalam APKM, lalu dipindai string literalnya dan dibandingkan dengan path yang dipakai kode Go serta hasil AOTopsy 8.1.1 di `analysis/aotopsy_output/asm`. AOTopsy tidak dijalankan pada 8.1.4, jadi yang dibandingkan adalah **keberadaan** endpoint dan nama field, bukan urutan pemanggilan. Pemeriksaan ini tidak memanggil PLN.

## Sama dengan 8.1.1 (dipakai Go, masih ada di 8.1.4)

| Tahap | Path | Catatan |
|---|---|---|
| Cek meter | `v1/meter/accounts/check/` | sama |
| Katalog metode | `v1/payment/gateway/list` (`?product=`, `&emoney_support=`) | sama; field `isActive`, `isLinked`, `description`, `paymentMethods`, `totalAmount`, dan varian v3 `is_clickable`, `admin_fee`, `is_linked`, `gateways` semuanya masih ada |
| Buat order | `v1/payment/secure/inquiry/push-order` | sama |
| Cek biaya | `v2/payment/secure/inquiry/check-fee` | sama |
| Konfirmasi | `v1/payment/secure/confirm-payment?orderID=` | sama, `?latitude=` / `&latitude=` masih ada |
| Proses | `v2/payment/secure/inquiry/process` | sama |
| Saldo dompet | `v1/payment/balance/linkedgateway?pspID=` | sama |
| Versi pembayaran | `v1/payment/payment-version?product=` | sudah ada di 8.1.1, belum dipakai Go |
| Header | `x-plnmobile-token`, `x-plnmobile-version`, `x-device-info` | sama |

Pemeriksaan katalog metode yang ditambahkan pada `payment_methods.go` tetap berlaku untuk 8.1.4.

## Bukan perbedaan 8.1.4, tetapi perbedaan Go dengan aplikasi

8.1.1 **dan** 8.1.4 memakai `v2/meter/denom-list?meterID=` dan `v2/activity/history`; string v1 tidak ada di keduanya. Go memakai `/u/pp/v1/meter/denom-list` dan `/u/activity/v1/activity/transaction/activity` (dengan fallback ke v2 history), yang masih dijawab PLN pada pengujian sebelumnya. Bukan regresi 8.1.4; tetap pantau kalau PLN menutup v1.

## Baru di 8.1.4 (tidak ada di 8.1.1)

- `v1/payment/secure/inquiry/prepare` dan `v1/payment/secure/inquiry/set`: varian alur secure di samping push-order. Push-order masih ada, jadi alur Go tidak putus; belum diketahui produk mana yang dialihkan ke prepare/set.
- `v1/payment/harga-coret?pspID=`: harga coret per PSP, kemungkinan promo/biaya per metode. Berkaitan dengan pertanyaan biaya admin per metode; belum dipakai.
- `v1/payment/payment-information-section`, `v2/payment/addon/list`: bagian halaman pembayaran baru.

## Versi yang dikirim Go

`appVersion` di `upstream.go` dinaikkan dari `8.1.1` ke `8.1.4` pada 4 Desember 2026 (header `x-plnmobile-version` dan akhiran `x-device-info`; `/api/health` menampilkan `plnAppVersion: 8.1.4`). Versi di aplikasi diambil dari `PackageInfo` saat runtime, jadi tidak muncul sebagai literal. Hanya dua header itu yang berubah; endpoint yang dipakai sama di kedua versi. Perilaku PLN terhadap versi baru belum diverifikasi dengan transaksi nyata.

## Probe read-only

`apk814_probe_test.go` (`PLN_LIVE_814=1`) membaca `payment-version`, `harga-coret`, dan katalog metode dengan sesi yang ada, lalu mencatat nama field, serta `active`/`linked`/`fee` per metode. Tidak membuat order dan tidak mendebit.
