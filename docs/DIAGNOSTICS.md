# Diagnostik order masuk

Buka **API H2H → Diagnostik order**, atau **Diagnostik** pada detail transaksi. Halaman memakai sesi login dashboard dan memperbarui data lokal setiap 5 detik selama terlihat. Pembacaan ini tidak memanggil upstream dan tidak mengirim pembayaran.

Catatan mencakup order baru, pengiriman ref_id berulang, keputusan auto-bayar, tahap pembayaran, status sesi PLN saat request, HTTP status, kode respons, durasi, metode pembayaran terpilih, dan kategori tujuan halaman pembayaran. Setiap catatan dikaitkan dengan nomor transaksi dan ID percobaan; percobaan Order ulang tetap terlihat dalam transaksi yang sama.

`http_start` menunjukkan request mulai dikirim; `http_end` menunjukkan respons selesai dibaca. HTTP 200 belum membuktikan pembayaran sukses. Contoh: `endpoint: inquiry/process`, `httpStatus: 200`, `paymentTarget: pln_failed` berarti PLN mengembalikan halaman penyiapan gagal. `stage: allo_debit` menandai aplikasi memasuki pengiriman debit; hasil sebenarnya tetap mengikuti rekonsiliasi dan token PLN. Request mulai tanpa respons dapat berarti proses terputus; jangan menyimpulkan saldo tidak terpotong dari log yang tidak lengkap.

Isi mentah request/respons, header, token login, PIN, data pelanggan, URL beserta parameter rahasianya, dan pesan bebas dari penyedia tidak dicatat. Kategori `reasonClass` hanya ditambahkan jika pola pesan dikenali; penyebab rinci bisa tetap tidak diketahui. Kolom `tokenPresent` hanya menyatakan adanya token, tanpa menyertakan tokennya. Ringkasan webhook hanya memuat waktu/status pengiriman terakhir.

Log berada di folder vault: `data/go/payment-diagnostics.jsonl`. File berotasi setelah sekitar 2 MiB, dengan satu arsip `.1`; tampilan memuat 200 catatan terakhir dari kedua file. Catatan lama dapat tergeser. Jejak request dari sebelum diagnostik dipasang tidak dapat direkonstruksi; ringkasan transaksi lama tetap tersedia.

Untuk membaca tanpa membuka browser, jalankan dari folder aplikasi:

```powershell
.\pln-web.exe diagnostics
.\pln-web.exe diagnostics -order TRX-3009202601
```

Perintah ini membaca snapshot vault dan log lokal tanpa mengubah vault, mengambil writer lock, atau memanggil PLN/Allo. Pembayaran tetap berjalan jika penulisan diagnostik bermasalah; halaman menampilkan kesalahan log agar diketahui.
