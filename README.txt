Gerbang PLN — Go Web
===================

Panduan langkah demi langkah: CARA-RUNNING.md

Jalankan start-console.bat lalu buka http://127.0.0.1:8787/.
PLNMobile.exe, Python, dan Go tidak diperlukan saat server berjalan.
Password dashboard lama tetap digunakan.
Untuk hostname publik yang sudah dikonfigurasi: start-stable-tunnel.bat.
Server berjalan tersembunyi. Log: data/go/server.err.log.
Menutup browser tidak menghentikan server. Mematikan PC menghentikan auto refresh.

Fitur
- UI ringkas dan responsif, detail meter berbentuk daftar.
- Cek limit pembelian kWh dari PLN dan nominal yang tersedia.
- Estimasi kWh per nominal dan status subsidi dari meter PLN sebelum konfirmasi;
  kWh final mengikuti struk pembelian.
- Login PLN PIN / OTP WhatsApp, token sesi terenkripsi Windows DPAPI.
- Allo PayLater otomatis tenor 1 bulan di dashboard/H2H. Lihat docs/ALLO-PAYLATER.md.
- Cek saldo Allo Wallet/MotionPay yang tertaut ke akun PLN dari dashboard.
- Auto refresh 5 menit sebelum access token habis, dicek setiap 30 detik.
- Refresh bersamaan digabung melalui penguncian akun.
- Token yang ditolak memerlukan login ulang, tanpa spam OTP/PIN otomatis.
- Penawaran biaya dan modal konfirmasi; Allo Wallet dan MotionPay dibayar langsung dari Go (MotionPay memerlukan PIN).
  BilPay memakai halaman penyedia; bank menampilkan instruksi/virtual account.
- Riwayat lokal, rincian token, tombol salin, pengecekan status.
- Tab Data PLN: meter tersimpan (lihat/tambah/hapus), riwayat akun PLN lintas perangkat,
  rincian dan JSON transaksi, faktur PDF, katalog gateway, serta cek tagihan pascabayar.
- ID order persisten; timeout pembayaran tidak memicu pengiriman ulang.
- Nomor transaksi TRX-DDMMYYYYNN (WIB), termasuk nomor untuk riwayat lama,
  tersedia di daftar, detail/JSON, pencarian, dan webhook.
- Webhook keluar bertanda tangan HMAC-SHA256 untuk perubahan status order;
  konfigurasi URL/secret, event tes, retry, dan riwayat pengiriman di tab Webhook.
  Panduan integrasi: docs/WEBHOOK.md.
- API H2H untuk web lain: grup Prabayar/Pascabayar, cek pelanggan/tagihan,
  buat order prabayar dengan ref_id idempoten, cek status, dan refresh tanpa debit ulang. Bearer key + HMAC-SHA256;
  pembayaran API perlu diaktifkan terpisah dengan batas per order.
  Panduan: docs/API-INTEGRATION.md atau tombol Panduan API di tab API H2H.
- Sesi dashboard bertahan setelah restart, cookie diperpanjang saat digunakan.

Migrasi satu kali
Sudah dilakukan pada perangkat ini: 2 akun dan 1 transaksi lama.
import-session.bat membaca instalasi PLNMobile lama lalu mengirim data melalui
stdin langsung ke enkripsi DPAPI. Tidak mengekspor token/PIN ke file plaintext.
Vault tidak ditimpa ketika impor diulang. Jangan hapus data/go/state.enc.
Vault hanya dapat dibuka oleh akun Windows yang membuatnya pada perangkat ini.
Backup folder data sebelum memindahkan atau mengganti akun Windows.

Transaksi
1. Pilih akun, nomor meter, nominal dan metode pembayaran.
2. Cek pelanggan atau Lanjutkan untuk mengambil penawaran biaya.
3. Periksa modal lalu tekan Bayar. Allo Wallet mengirim pembayaran langsung
   dari saldo dompet tertaut. MotionPay meminta PIN di popup; BilPay/bank memakai instruksi penyedia.
4. Jika status belum pasti, gunakan Cek status dari riwayat. Jangan membuat
   pembelian lain sampai status transaksi sebelumnya jelas.
5. Token hanya ditandai berhasil jika benar-benar ditemukan pada struk PLN.

Status verifikasi 27 September 2026
- Refresh kedua akun dan profil: berhasil langsung dari Go ke PLN.
- Cek meter: berhasil, 48 field.
- Penawaran Rp20.000: berhasil, biaya Rp0, total Rp20.000.
- Tes lokal: refresh bersamaan, token ditolak, persistensi, CSRF,
  redirect kredensial, biaya konfirmasi, alur Allo dengan upstream palsu,
  serta pencegahan pembayaran ulang.
- Login PIN dan OTP WhatsApp berhasil langsung dari Go ke PLN. Sesi baru
  tersimpan terenkripsi dan GET profil sesudah restart berhasil.
- Timestamp signature Allo diperbaiki dari detik ke milidetik sesuai aplikasi asli.
  Uji status nyata mendapat HTTP 200 dengan kode nonce lama tidak valid/kedaluwarsa,
  menggantikan penolakan Invalid signature sebelumnya.
- Alur debit langsung dipulihkan dan diuji lokal, termasuk total berubah dan timeout.
  Debit nyata dengan perbaikan ini belum dilakukan; penerbitan token belum terbukti
  end-to-end. Order lama yang belum pasti tidak otomatis dibayar ulang.

Pengembangan
Source: main.go, state.go, vault_windows.go, upstream.go, orders.go, extras.go, server.go,
web/ dan *_test.go. Build: powershell -File build.ps1.
Tidak menggunakan dependency Go eksternal. Target runtime: Windows.
server.py dan app/ disimpan sebagai versi lama; launcher baru tidak memakainya.
Endpoint legacy proxy/reward/webhook PLNMobile tidak dibawa ke backend Go.
API baru menggunakan sesi dashboard + X-CSRF-Token; lihat server.go.

Verifikasi metode tambahan (27 September 2026)
- Limit kWh: endpoint PLN berhasil, field kwhMax/kwhPakai/kwhSisa dan 15 denom.
- MotionPay: alur PIN/cookie/redirect dan pencegahan replay lulus simulasi.
- BilPay, CIMB Doku, Nagari: checkout/instruksi lulus simulasi; belum debit nyata.
- CIMB Transfer v3: uji penawaran nyata masih HTTP 500 dari PLN.
- Debit otomatis BilPay dan transfer rekening memerlukan integrasi tambahan;
  belum tersedia. Lihat CARA-RUNNING.md untuk batas verifikasi tiap metode.

Tambahan: PIN MotionPay dapat disimpan per akun lewat Akun & sesi, terenkripsi
di vault DPAPI. Bar sisa kWh dan nominal terbesar tersedia diperbarui sesudah
pembelian berhasil. Cek MotionPay nyata: wallet pada akun yang diperiksa belum
tertaut. Alur PIN tersimpan sampai perubahan nominal Rp500rb ke Rp200rb lulus
uji browser dengan upstream simulasi; tidak ada debit nyata dalam pengujian.

Data PLN (27 September 2026)
- GET daftar meter, POST aktivitas transaksi, GET detail transaksi dan GET katalog
  gateway berhasil langsung dari Go; respons daftar masing-masing berisi item.
- GET faktur token dengan hash transaksi yang ada berhasil mengembalikan PDF.
- Tambah/hapus meter belum dicoba pada akun nyata karena mengubah daftar meter;
  aksi ini hanya berjalan setelah ditekan pengguna di halaman Data PLN.
- Cek tagihan pascabayar memakai ID entri meter tersimpan sesuai endpoint native.
  Uji baca langsung pada satu meter pascabayar memperoleh HTTP 200; pembayaran belum tersedia.
- Registrasi akun baru dan pembayaran voucher/tukar poin belum tersedia.
