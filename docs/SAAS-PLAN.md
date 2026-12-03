# Rencana SaaS Gerbang PLN

Tanggal: 27 September 2026

## Sasaran dan asumsi

Sasaran awal: satu layanan Go yang selalu hidup di server, dipakai beberapa pelanggan organisasi (`tenant`). Setiap tenant punya pengguna, akun PLN, meter, transaksi, dan riwayat sendiri. Versi pertama mengutamakan pembelian token prabayar dan pemantauan transaksi. Tagihan pascabayar tetap sebatas cek sampai alur bayarnya terbukti.

Asumsi produk yang perlu diputuskan pemilik: apakah tenant adalah toko/agen yang menghubungkan akun PLN miliknya sendiri, atau pelanggan akhir yang membayar lewat akun/platform milik operator. Keputusan ini menentukan kontrak integrasi, tanggung jawab pembayaran, model biaya, dan rancangan izin. Rencana teknis di bawah memakai model toko/agen dengan akun PLN masing-masing.

## Keadaan aplikasi sekarang

- Backend Go dan UI web sudah berjalan tanpa PLNMobile.exe. Cek meter, estimasi kWh, sesi PLN, beberapa metode pembayaran, riwayat, dan faktur tersedia.
- `State` pada `state.go` adalah satu dokumen terenkripsi berisi satu admin, semua akun PLN, semua sesi dashboard, dan semua order. `server.go` mengizinkan admin tersebut mengakses seluruhnya.
- `vault_windows.go` menggunakan Windows DPAPI. Data tidak langsung portabel ke server Linux atau beberapa instance aplikasi.
- `orders.go` sudah menyimpan status sebelum debit, menolak ID order yang digunakan ulang dengan parameter berbeda, dan menahan pembelian jika hasil sebelumnya belum pasti. Penguncian per akun di `upstream.go` masih berupa mutex dalam satu proses.
- Auto refresh sesi berjalan di proses server yang sama. Bila PC/proses berhenti, refresh juga berhenti.
- Debit Allo dengan perbaikan signature, MotionPay, serta metode lain belum semuanya dibuktikan dengan pembayaran nyata sampai token terbit. CIMB Transfer pernah mendapat HTTP 500 pada tahap penawaran. Ini adalah gerbang peluncuran, bukan detail yang bisa diasumsikan selesai.

## Keputusan wajib sebelum menjual layanan

1. **Jalur transaksi resmi.** Verifikasi izin penggunaan integrasi PLN dan penyedia pembayaran untuk layanan komersial multi pelanggan. Pilih kontrak/API resmi atau mitra PPOB yang memberi dokumentasi, sandbox, batas trafik, proses refund, dan dukungan rekonsiliasi. Reverse engineering aplikasi konsumen saat ini tidak menjadi dasar yang cukup kuat untuk SLA SaaS. PLN memublikasikan bahwa penjualan token juga berlangsung lewat mitra PPOB; ini menunjukkan jalur kemitraan yang patut ditelusuri, bukan bukti bahwa aplikasi ini sudah disetujui sebagai mitra.
2. **Pemilik dana dan akun.** Tetapkan siapa yang menautkan dompet, menanggung saldo, menerima token, melakukan refund, dan menangani sengketa. Jangan memakai satu akun PLN/dompet bersama untuk semua tenant tanpa rancangan kontrak dan audit yang jelas.
3. **Data pribadi.** Tetapkan dasar pemrosesan, pemberitahuan privasi, masa simpan, penghapusan data, dan alur insiden. Aplikasi menyimpan nomor telepon, identitas meter, alamat, token sesi, PIN pembayaran, dan riwayat transaksi. Tinjau kewajiban UU No. 27 Tahun 2022 bersama penasihat yang kompeten sebelum produksi.

## Roadmap implementasi

| Tahap | Pekerjaan | Selesai ketika |
| --- | --- | --- |
| 0. Kontrak dan desain | Putuskan model tenant, jalur PLN/PPOB dan pembayaran, alur dana, SLA, data pribadi, serta status setiap metode pembayaran. | Integrasi produksi dan tanggung jawab transaksi tertulis; metode yang belum lolos diberi status nonaktif. |
| 1. Pisahkan domain dari vault | Buat antarmuka penyimpanan untuk akun, sesi, order, dan event. Tambahkan `tenant_id` ke semua entitas milik tenant. Buat migrasi satu arah dari vault DPAPI lama ke database; siapkan backup dan rollback. | Data lama terbaca di staging; jumlah akun/order dan status cocok; vault asal tetap utuh. |
| 2. Identitas dan isolasi | Ganti satu password admin dengan pengguna, tenant, membership, peran owner/operator/read-only, undangan, reset akun, dan sesi per pengguna. Ambil tenant dari identitas yang diverifikasi server, bukan dari body/URL saja. | Pengujian tenant A tidak bisa membaca/mengubah akun, invoice, order, meter, atau job tenant B; akses admin lintas tenant diaudit. |
| 3. Transaksi aman | Pindahkan order ke PostgreSQL dengan transaksi database, kunci/lease lintas instance, unique idempotency key per tenant, log event status, dan rekonsiliasi terjadwal. Pertahankan aturan: setelah debit mungkin terkirim, timeout menjadi `unknown` dan tidak pernah membayar ulang otomatis. | Dua request paralel dan dua instance tidak membuat debit ganda; order `unknown` dapat direkonsiliasi atau diselesaikan lewat prosedur audit. |
| 4. Sesi dan rahasia | Simpan token PLN dan kredensial pembayaran terenkripsi dengan KMS/secret manager, kunci terpisah dari database, rotasi dan kontrol akses. Pindahkan refresh ke worker dengan lease, antrean, backoff, dan batas per tenant. Evaluasi penyimpanan PIN MotionPay: utamakan input setiap transaksi bila kontrak penyedia tidak mengizinkan penyimpanan. | Restart/deploy tidak menghilangkan sesi; worker tidak menjalankan refresh ganda; log dan backup tidak berisi rahasia plaintext. |
| 5. Operasi cloud | Jalankan Go di Linux/container, PostgreSQL terkelola, TLS, konfigurasi environment/secret manager, backup terenkripsi + uji restore, monitoring, alert, dan deploy bertahap. Batasi rate/concurrency per tenant dan global. | Staging dan produksi dapat dideploy ulang; restore terbukti; kegagalan upstream terpantau dan tidak memicu debit ulang. |
| 6. Produk SaaS | Buat onboarding tenant, pengelolaan anggota dan akun PLN, batas paket, audit aktivitas, ekspor riwayat, support/admin internal, kebijakan retensi. Tambahkan langganan dan tagihan SaaS setelah model bisnis disepakati; pisahkan dari pembayaran token listrik. | Tenant bisa bergabung, mengundang operator, melihat pemakaian paket, dan mengelola data tanpa bantuan akses database. |
| 7. Pilot dan rilis | Uji dengan 2–3 tenant pilot, masing-masing akun PLN sendiri. Lakukan uji pembayaran bernilai kecil yang disetujui pemilik akun untuk setiap metode yang ingin diaktifkan; cocokkan saldo, status PLN, token, dan faktur. | Tidak ada kebocoran lintas tenant, debit ganda, atau transaksi sukses tanpa token; playbook support, refund, dan insiden siap. |

## Bentuk sistem yang dituju

```text
Browser/HP tenant
      |
      v
HTTPS -> Go API/UI -> PostgreSQL
             |             |
             |             +-- tenant, user, PLN account, order, event, audit
             |
             +-- worker refresh/reconcile -> integrasi PLN/PPOB & pembayaran
             |
             +-- KMS/secret manager -> kunci token/kredensial
```

Database minimum: `tenants`, `users`, `memberships`, `pln_accounts`, `meters`, `orders`, `order_events`, `web_sessions`, `audit_events`, `subscription_plans`, `tenant_subscriptions`. Semua tabel tenant wajib memiliki batas akses yang dapat diuji. Gunakan query dengan tenant scope dan pertahanan tambahan PostgreSQL Row Level Security untuk data tenant. Role koneksi aplikasi tidak boleh superuser atau `BYPASSRLS`.

Alur order: `draft -> quoted -> processing -> awaiting_payment/pending -> success/failed/unknown`. Setiap perubahan status dicatat. `unknown` menahan order serupa sampai rekonsiliasi. Token hasil dan nomor faktur hanya dipublikasikan setelah status upstream diverifikasi. Untuk metode eksternal, callback/webhook harus diverifikasi dan tahan pengiriman ulang; polling menjadi cadangan.

## Urutan kerja yang paling masuk akal

Mulai dari tahap 0, lalu kerjakan migrasi penyimpanan dan isolasi tenant sebelum halaman pendaftaran atau fitur langganan. Transaksi lintas instance dan pengelolaan rahasia menyusul sebelum pilot. Fitur SaaS seperti paket harga baru layak dibuka setelah alur pembayaran token dan operasionalnya terbukti.

Perkiraan kasar untuk satu pengembang penuh waktu: fondasi tenant, database, transaksi, operasi, dan pilot membutuhkan sekitar 8–12 minggu **setelah** jalur integrasi dan model bisnis diputuskan. Kontrak mitra, verifikasi metode pembayaran nyata, serta review privasi bisa menambah waktu yang tidak bisa dipastikan dari kode saat ini. Perkiraan ini bukan tanggal rilis atau jaminan semua metode akan berhasil.

## Gerbang rilis minimum

- Ada hak integrasi dan dukungan operasional yang sesuai penggunaan komersial.
- Data tenant A/B terbukti terisolasi pada semua endpoint, job, cache, ekspor, dan invoice.
- Tidak ada debit ganda pada timeout, refresh, restart, atau request paralel.
- Metode pembayaran yang diaktifkan telah lulus transaksi nyata sampai token/faktur dan rekonsiliasi; metode lain tetap nonaktif.
- Backup dapat dipulihkan; alarm kegagalan order, refresh, dan upstream bekerja.
- Kebijakan privasi, persetujuan, retensi, penanganan insiden, dan support tersedia.

## Rujukan

- [OWASP Multi Tenant Security Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Multi_Tenant_Security_Cheat_Sheet.html)
- [PostgreSQL Row Security Policies](https://www.postgresql.org/docs/current/ddl-rowsecurity.html)
- [UU No. 27 Tahun 2022 tentang Pelindungan Data Pribadi](https://peraturan.go.id/id/uu-no-27-tahun-2022)
- [PLN: tempat pembelian token, termasuk mitra PPOB](https://web.pln.co.id/pelanggan/listrik-pintar/di-mana-beli-isi-ulang-listrik)
