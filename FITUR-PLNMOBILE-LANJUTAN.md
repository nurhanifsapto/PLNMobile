# Fitur PLNMobile yang belum dibawa ke web Go

Audit statis pada instalasi `PLNMobile.exe` / `data/app.so`, 27 September 2026. Ini inventaris kemampuan yang tampak di aplikasi, **bukan** klaim bahwa semua endpoint masih aktif atau sudah diuji dengan akun. Tidak ada kredensial atau data pelanggan di dokumen ini.

Pembaruan implementasi: buku meter, riwayat aktivitas PLN, detail/JSON, katalog gateway, dan unduh PDF sudah ditambahkan ke tab **Data PLN**. Endpoint baca terkait dan PDF telah diuji langsung tanpa mengirim pembayaran. Tambah/hapus meter tersedia di UI tetapi belum dicoba pada akun nyata. Tabel di bawah merekam kondisi ketika inventaris pertama dibuat.

| Prioritas | Kemampuan | Bukti di `app.so` | Status web Go |
| --- | --- | --- | --- |
| Tinggi | Buku meter: daftar, tambah, hapus meter yang tertaut | `/api/v1/meter/accounts` untuk daftar/tambah, `DELETE /api/v1/meter/accounts/{id}` untuk hapus; fungsi `sub_52d918`, `sub_52d50c`, `sub_52d47c` | Baru cek satu meter yang diinput manual. |
| Tinggi | Riwayat transaksi akun PLN, termasuk transaksi dari sesi/perangkat lain | `POST /u/activity/v1/activity/transaction/activity` dengan `page`, `status`, `number`; `/u/activity/v1/activity/transaction/detail` dengan `hash`; fungsi `sub_50181c`, `sub_5011a4` | Dashboard hanya menampilkan order yang dibuat oleh web Go. Detail satu order dapat dicek lewat `/api/v3/transactions/detail/{hash}`. |
| Tinggi | Faktur pembelian token dalam bentuk PDF | `/api/v1/download/invoice-token?data=...`; fungsi `stub_2e0704`, `sub_52da60` menyiapkan respons `application/pdf` | Detail/JSON struk ada, unduh faktur PLN belum ada. Kontrak parameter `data` perlu diuji tanpa menebak isinya. |
| Sedang | Daftar metode pembayaran yang tersedia untuk produk | `/adamantium/v1/payment/gateway/list`; fungsi `sub_52f284` | Enam metode yang ditemukan di binary ditampilkan statis. Daftar PLN langsung belum dipakai untuk menyembunyikan metode yang sedang tidak tersedia. |
| Sedang | Tagihan meter pascabayar | `/api/v2/meter/account/{id}/billing`; fungsi `sub_52d3e8` | Cek baca saja tersedia di Data PLN dan API H2H. `{id}` adalah ID entri meter tersimpan, bukan nomor pelanggan; uji langsung memperoleh HTTP 200. Pembayaran belum tersedia. |
| Sedang | Registrasi akun baru dan OTP email | `/u/user/v1/user/auth/check-email`, `request-otp-email`, `validate-otp-email`, `complete-register-sc` | Login PIN/OTP untuk akun yang sudah ada tersedia; registrasi baru belum ada. |
| Rendah | Voucher yang dapat dipakai, validasi voucher, poin dan katalog hadiah | `/core/v1/user/voucher/usable`, `/core/v1/user/voucher/validate/transaction`, `/core/v1/user/point/summary`, `/core/v1/reward/categories`, `/core/v1/reward/redeemable/gift-instantly` | Belum ada. Binary menampilkan pesan `Metode pembayaran VOUCHER tidak aktif untuk lisensi ini` dan `Fitur tukarPoin tidak aktif untuk lisensi ini`; jadi jangan tawarkan pembayaran voucher/tukar poin sebelum aksesnya terbukti. |

## Fitur server lokal, bukan API PLN

Konfigurasi native juga memuat `webhookEnabled`, `webhookUrl`, `webhookEvents`, `whitelistIps`, pengaturan proxy, tindakan transaksi macet, waktu kedaluwarsa transaksi, dan pembersihan log otomatis. Database memiliki tabel log request, transaksi, produk, serta proxy. Ini fitur operasional dari aplikasi pengendali lokal. Fitur tersebut bisa dibuat di Go bila diperlukan, tetapi tidak menambah kemampuan pembayaran PLN langsung.

Konfigurasi `BILPAY_API` dan `CIMB_API` menunjukkan bahwa pembayaran otomatis BilPay dan transfer CIMB bergantung pada layanan eksternal. Binary PLNMobile saja tidak menyediakan server layanan tersebut. `VOUCHER` merupakan cabang metode ketujuh yang tampak di kode, tetapi tidak aktif pada lisensi instalasi ini; web Go saat ini menampilkan enam metode lain.

## Validasi sebelum dipakai

Temuan di atas berasal dari string literal, referensi fungsi, dan struktur konfigurasi. Belum ada panggilan langsung ke endpoint tambahan dalam audit ini. Urutan implementasi yang masuk akal: (1) buku meter read-only, (2) daftar riwayat PLN dengan paginasi, (3) unduh faktur dari transaksi berhasil, lalu (4) gateway list dinamis. Setiap respons perlu divalidasi dengan request read-only sebelum UI mengandalkannya. Mengunduh PDF atau menambah/menghapus meter sebaiknya dilakukan hanya atas tindakan pengguna di dashboard.
