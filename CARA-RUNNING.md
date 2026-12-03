# Cara menjalankan Gerbang PLN

## Pakai di laptop/PC ini

1. Buka folder `C:\Users\VCGamers\Desktop\PLN`.
2. Klik dua kali **`start-console.bat`**.
3. Browser akan membuka **http://127.0.0.1:8787/**. Masuk dengan password dashboard yang biasa kamu pakai.

Server Go berjalan di latar belakang. Browser boleh ditutup; saat ingin membuka lagi, kunjungi alamat yang sama atau klik `start-console.bat` lagi. PLNMobile.exe tidak perlu dibuka. File akun dan riwayat sudah dimigrasikan, jadi `import-session.bat` tidak perlu dijalankan lagi.

Untuk pembelian, pilih akun dan Allo Wallet lalu klik **Cek saldo** untuk melihat saldo dompet tertaut. Periksa pelanggan dan total di popup, lalu tekan **Bayar** untuk mengirim pembayaran langsung dari Go. Allo Wallet tidak perlu membuka halaman pembayaran. Metode lain tetap memakai halaman penyedia. Gunakan **Cek status** di riwayat sampai struk/token muncul.

Perbaikan signature sudah diuji lewat cek status nyata, tetapi debit nyata setelah perbaikan belum diuji. Transaksi lama berstatus **Perlu dicek** tidak dikirim ulang otomatis; pastikan hasilnya melalui riwayat PLN sebelum membuat pembelian yang sama.

## Kalau pembelian terkunci transaksi lama

Klik **Lanjutkan**. Popup akan langsung menampilkan transaksi yang mengunci pembelian.

1. Klik **Cek status** dan periksa riwayat PLN/Allo serta saldo dompet.
2. Kalau transaksi tidak terbayar dan saldo tidak terpotong, buka **Transaksi tidak terbayar? Selesaikan di sini**.
3. Centang konfirmasi pemeriksaan, lalu klik **Tutup catatan transaksi**.
4. Klik **Buat penawaran baru**. Periksa penawaran baru sebelum menekan **Bayar**.

Catatan lama tetap tersimpan dengan status **Ditutup manual**, waktu penutupan, dan status sebelumnya di JSON. Penutupan ini hanya melepaskan penguncian di dashboard, bukan membatalkan pembayaran di PLN/Allo. Kalau saldo sudah terpotong, gunakan **Cek status** dan selesaikan pemeriksaan transaksi tersebut.

## Buka dari HP

1. Pastikan PC ini menyala dan terhubung internet.
2. Klik dua kali **`start-stable-tunnel.bat`** di PC. Biarkan jendela tunnel tetap terbuka.
3. Di HP, buka **https://pln.gerbangdata.my.id/** dan login dengan password dashboard yang sama.

Kalau tunnel tetap belum disiapkan di PC ini, jalankan `setup-named-tunnel.bat` sekali. Pilihan sementara: `start-public-tunnel.bat`, lalu buka URL `trycloudflare.com` yang muncul di jendelanya.

## Berhenti dan mulai ulang

- Tutup tunnel dengan menutup jendela `start-stable-tunnel.bat` jika sedang dipakai.
- Klik dua kali **`stop-console.bat`** untuk menghentikan server Go. Auto refresh sesi ikut berhenti.
- Untuk menjalankan kembali, klik **`start-console.bat`** atau **`start-stable-tunnel.bat`**.

Jika halaman gagal terbuka, lihat `data\go\server.err.log`. Bila port 8787 dipakai server lama, hentikan proses lama tersebut lalu jalankan `start-console.bat` lagi.

File `pln-web.exe` dan `data\go\state.enc` harus tetap di folder proyek. Go dan Python tidak perlu terpasang untuk menjalankan aplikasi yang sudah dibangun.

## Data meter, riwayat PLN, dan faktur

Buka tab **Data PLN** lalu pilih akun. Meter tersimpan, transaksi dari akun PLN, dan daftar metode pembayaran dimuat langsung dari PLN. Tekan **Pakai** pada meter untuk mengisinya ke formulir pembelian. Formulir di bawah daftar meter menambahkan meter ke akun PLN; tombol **Hapus** menghapusnya dari daftar akun setelah konfirmasi.

Jika daftar memuat meter pascabayar, tombol **Tagihan** membaca rincian tagihan dari PLN tanpa melakukan pembayaran. Tombol ini belum diuji dengan meter pascabayar nyata pada akun yang tersedia.

Klik transaksi pada **Riwayat akun PLN** untuk melihat rincian, nomor token jika tersedia, dan JSON. Tombol **Unduh faktur PDF** mengambil faktur dari PLN menggunakan hash transaksi; transaksi yang belum punya faktur bisa ditolak oleh PLN. Detail transaksi berhasil di riwayat dashboard lokal juga menyediakan tombol faktur. Daftar gateway di tab ini menunjukkan status yang dikembalikan PLN; metode pembelian di formulir tetap mengikuti alur yang didukung aplikasi.


## Integrasi web lain

Di dashboard buka **API H2H**, aktifkan dan simpan. Salin API key dan signing secret sekali ke backend web kamu. Gunakan endpoint cek pelanggan → buat order dengan `ref_id` unik → cek status. Pembayaran melalui API dimatikan secara bawaan; jika diperlukan, aktifkan dengan batas total per order setelah alur web kamu siap. MotionPay tetap memerlukan PIN di dashboard. Buka tombol **Panduan API** atau baca `docs/API-INTEGRATION.md` untuk rumus signature dan contoh PHP.

Di tab **Webhook**, isi URL HTTPS publik web kamu, aktifkan, simpan secret, lalu kirim event tes. Event perubahan status memuat nomor `TRX-...`, `ref_id` (jika order dari API), dan token saat berhasil. Lihat `docs/WEBHOOK.md` untuk verifikasi tanda tangan dan penanganan event duplikat. Server Go dan tunnel harus tetap berjalan agar request dari web lain dan pengiriman webhook aktif.

## Limit kWh dan metode pembayaran

**Cek pelanggan** menampilkan batas pembelian, kWh yang sudah dibeli, dan sisa limit bulan ini dari PLN. Angka ini bukan sisa energi yang tersimpan di meter. Pilihan nominal mengikuti daftar PLN; jika limit gagal dibaca, aplikasi menampilkan belum tersedia, bukan angka nol.

Setelah cek pelanggan, daftar nominal dan ringkasan di bawahnya menampilkan **perkiraan kWh untuk nominal yang dipilih** dari respons PLN. Status **Bersubsidi/Non subsidi** berasal dari data meter PLN. Keduanya juga tampil di popup konfirmasi; jumlah kWh final mengikuti struk setelah pembelian. Untuk nominal yang sama, tarif subsidi yang lebih rendah biasanya menghasilkan lebih banyak kWh, tetapi jumlah lintas pelanggan bisa berbeda karena golongan tarif, PPJ daerah, dan biaya kanal pembayaran.

- **Allo Wallet:** bayar langsung dari saldo tertaut.
- **MotionPay:** bayar langsung; masukkan PIN MotionPay 6 digit di popup konfirmasi. PIN yang diisi di popup hanya digunakan sekali. Untuk memakai PIN tersimpan, atur di Akun & sesi → PIN MotionPay.
- **BilPay:** lanjutkan ke halaman pembayaran penyedia. Otomasi BilPay pada aplikasi lama memerlukan layanan BilPay API terpisah, yang belum tersedia pada versi Go ini.
- **CIMB Doku / Nagari:** buat instruksi, buka halaman penyedia, lalu bayar melalui bank. Virtual account dari PLN bisa disalin dari detail transaksi.
- **CIMB Transfer:** alur penawaran v3 dan virtual account sudah diimplementasikan. Uji nyata 27 September masih mendapat HTTP 500 dari PLN pada tahap penawaran, sebelum pembayaran. Belum dapat dinyatakan siap bertransaksi.

Metode selain Allo belum diuji dengan debit saldo nyata. Tes lokal MotionPay dan metode lainnya menggunakan upstream simulasi. Cek status membaca struk PLN; token harus ditemukan sebelum transaksi ditandai berhasil. Transfer otomatis lewat rekening bank tidak diaktifkan.


## PIN MotionPay tersimpan dan limit setelah pembelian

Di **Akun & sesi**, buka **PIN MotionPay**, masukkan PIN MotionPay yang sudah kamu miliki lalu **Simpan PIN**. Ini menyimpan PIN untuk pembayaran; tidak mengganti PIN di penyedia. PIN disimpan di vault Windows DPAPI, tidak ditampilkan kembali, dan bisa dihapus. PIN login PLN tidak otomatis dianggap sebagai PIN MotionPay.

Saat popup pembelian MotionPay terbuka, kosongkan kolom PIN untuk memakai PIN tersimpan. Isi kolom hanya jika ingin memakai PIN berbeda sekali itu. Wallet MotionPay harus sudah tertaut ke akun PLN. Cek koneksi nyata pada akun yang diperiksa 27 September menunjukkan MotionPay belum tertaut, sehingga belum ada uji debit nyata.

Bar menunjukkan persentase kWh jatah pembelian yang masih tersedia. **Nominal terbesar yang bisa dibeli sekarang** berasal dari daftar nominal PLN, bukan perkiraan saldo rupiah. Setelah token diterbitkan, limit dan nominal diambil ulang otomatis, ditampilkan pada struk dan dashboard, serta disimpan di JSON `postPurchaseQuota`. Contoh perubahan Rp500.000 menjadi Rp200.000 telah diuji dengan data simulasi. Jika PLN belum memperbarui datanya, gunakan **Perbarui limit** pada detail transaksi.
