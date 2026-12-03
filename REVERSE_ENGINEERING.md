# Peta protokol PLNMobile untuk pengganti Go

## Perbandingan checkout PC, 30 September 2026

- `sub_5023d4` memakai pembungkus curl `sub_50296c` untuk checkout
  `push-order`, `check-fee`, `confirm-payment`, dan `inquiry/process`.
- Pembungkus curl memuat `Transfer-Encoding: chunked` dan menghapus
  `Content-Length` (0x7e594c–0x7e596d), serta membentuk header `Cookie`
  (0x7e5a63). Sesi akun native juga menyimpan cookie dalam field `jar`.
- Backend Go kini mempertahankan cookie PLN per akun dalam vault DPAPI,
  membatasi pengiriman ke origin PLN, dan memakai body chunked untuk POST
  checkout secure. Cookie tidak dibagikan ke klien Allo atau akun lain.
- Uji mock memverifikasi kesinambungan sesi setelah restart, isolasi akun,
  scope/expiry/penghapusan cookie, payload chunked, serta tidak ada pengulangan
  request ketika penyimpanan gagal. Perbaikan ini belum membuktikan checkout
  PLN/Allo langsung berhasil; kegagalan lama tidak diproses ulang.
- Pemeriksaan read-only akun order TRX-3009202651 menunjukkan Allo masih
  terhubung (`isBinded=true`). Tidak ada order atau debit dibuat untuk diagnosis.

Status terbaru: backend Go tersedia; refresh, profil, meter dan penawaran sudah diuji langsung, 26 September 2026. Bagian analisis di bawah merekam temuan bertahap. Dokumen ini tidak berisi token, PIN,
kata sandi, kunci API, nomor meter, atau data pelanggan.

## Artefak yang ditinjau

- `PLNMobile.exe` adalah peluncur Windows untuk aplikasi Flutter.
- `data/app.so` berisi snapshot Dart AOT yang memuat logika API dan transaksi.
- `database.db` menyimpan akun dan transaksi. Kolom `accounts.data` memuat
  `accessToken`, `refreshToken`, waktu kedaluwarsa, `plnMobileToken`,
  `deviceProfile`, dan dompet.
- Satu transaksi token yang berhasil tersimpan dengan `is_cek=0` dan status
`sukses`. Baris transaksi tersebut memiliki `meterResp`, `pushOrderResp`,
`checkFeeResp`, `confirmResp`, `inquiryHash`, dan data pembayaran.
Respons `pushOrderResp.data` dan `checkFeeResp.data` sama-sama berisi
`referenceOrderId`, `transactionDetails`, `paymentMethods`, biaya, dan total.
`confirmResp.data` menambahkan `inquiryHash`. Objek pembayaran menyimpan
`status`, `trxId`, `total`, `inquiryHash`, dan `va`; riwayat menyimpan status
akhir serta informasi token. Pemeriksaan ini hanya membaca nama dan tipe field.

Analisis `app.so` dilakukan pada salinan sementara menggunakan AOTopsy.
Pseudocode AOT tidak selalu mempertahankan nama lokal dan seluruh cabang;
string literal dan referensi fungsinya dipakai sebagai bukti utama di bawah.

## API lokal yang sudah bekerja

`GET /token` pada layanan lokal port 8002 menerima `kode_produk` atau
`amount`, `tujuan`, `payMethod`, `idtrx`, `username`, dan `apiKey`.
`check=1` hanya memeriksa meter. Order yang benar memakai URL tanpa `check=1`.
Riwayat lokal menunjukkan kedua request itu pernah sukses secara berurutan
dengan `payMethod=ALLOWALLET`.

## API upstream yang ditemukan

Host utama yang muncul di kode adalah
`https://connect-gateway.pln.co.id`. Header dasar yang dibuat aplikasi:
`user-agent`, `x-plnmobile-version`, `x-plnmobile-token`, `content-type`,
`accept`, dan `accept-encoding`. Pembungkus request juga menambahkan
`authorization`, `x-device-info`, `signature`, dan `timestamp`.
Fungsi `stub_2c1ce8` membentuk nilai `x-device-info` dari tiga field profil
perangkat dan versi aplikasi: `A_{androidVersion}_{buildNumber}_{incremental}_5.2.81`.
Fungsi `stub_2c1ad0` menyusun bahan tanda tangan dari metadata terenkode,
payload, dan waktu; jenis hash serta format akhir masih perlu diverifikasi.

| Tahap | Path atau isi request yang tampak di binary | Bukti fungsi |
| --- | --- | --- |
| Profil akun | GET `/u/auth/v1/me` | `sub_5209c8` di `0x803548` |
| Refresh token | `/u/auth/v1/access-token`, body `refreshToken` | `sub_4ffd90` di `0x7e2910` |
| Cek meter | `/api/v1/meter/accounts/check/{meter_id}` | `sub_524d28` di `0x8078a8` |
| Buat order | `/adamantium/v1/payment/secure/inquiry/push-order`, body `buyerName`, `phoneNumber`, `email`, `transactionDetails` | `stub_2dbe00` di `0x5be980` |
| Cek biaya | `/adamantium/v1/payment/secure/inquiry/check-fee`; body memuat `referenceOrderId`, `productName`, `paymentMethodCode` | `sub_514a68` sekitar `0x7f9693` |
| Konfirmasi | POST `/adamantium/v1/payment/secure/confirm-payment?orderID=...`; body `{}` | `sub_514a68` sekitar `0x7f99ba`; uji Go berhasil |
| Proses inquiry | `/adamantium/v1/payment/secure/inquiry/process`; body memuat `hash` | `sub_514a68` sekitar `0x7f9e1f` |
| Cek pembayaran | `/adamantium/v1/payment/secure/payment-check`; body memuat `va` | `stub_2c2654` di `0x5a51d4` |
| Inquiry v3 | `/payment/api/v3/gateway/inquiry/prepare`, `/set`, `/process` | `sub_5227f4`, `sub_5224f0`, `sub_52244c` |

`sub_514a68` dimulai di `0x7f75e8`. Fungsi itu membaca `tujuan`,
`amount` atau `kode_produk`, `idtrx`, `payMethod` (default `ALLOWALLET`),
`maxDenom`, dan `check`. Untuk order, fungsi membentuk
`transactionDetails` dengan `productId: PREPAID`, `customerId`, `amount`,
serta `referenceOrderId`. Fungsi ini juga menangani nominal yang tidak
tersedia, batas pembelian kWh, order kedaluwarsa, retry, dan metode
pembayaran `ALLOWALLET`, `MOTIONPAY`, `BILPAY`, `CIMB`, `CIMB_TF`, dan
`NAGARI`. Cabang kode dan urutan semua panggilan belum terpulihkan penuh.
Pada pemetaan gateway, `ALLOWALLET` memakai kode `ALLO-WALLET`
(`sub_524db0` sekitar `0x807930`).

## Hasil uji read-only yang diizinkan pengguna

1. GET ke `/auth/v1/me` dengan access token tersimpan: HTTP 404.
2. GET ke `/u/auth/v1/me` dengan access token tersimpan dan header dasar:
   HTTP 401, respons JSON memiliki field `error` dan `message`.
3. Setelah pengguna meminta tes ulang, satu GET ke `/u/auth/v1/me` dengan
   Bearer dari `refreshToken`, `x-plnmobile-token`, `x-device-info`, versi,
   timestamp, serta kandidat signature HMAC-SHA256: **HTTP 200**.
   Respons mempunyai objek `data` dengan field profil seperti `id`, `name`,
   `phone`, `email`, `profile`, dan status verifikasi. Hanya nama field yang
   ditampilkan; nilai profil dan kredensial tidak dicatat.

Uji ketiga menggunakan HTTPS langsung dari klien Python, tanpa memanggil
API localhost PLNMobile, mengikuti redirect, melakukan retry, me-refresh
token, ataupun membuat order. Ini membuktikan akses profil dengan sesi
yang sudah ada. Karena Bearer dan beberapa header diperbaiki bersamaan,
uji tersebut tidak membuktikan bahwa setiap header/signature diverifikasi
server, ataupun bahwa formatnya akan diterima endpoint pembayaran.

Uji kedua memakai path yang muncul di fungsi profil. Token lokal belum
kedaluwarsa saat diperiksa. Pemeriksaan lanjutan menemukan bahwa pemilihan
Bearer untuk endpoint profil mengarah ke field `refreshToken`, sedangkan
uji kedua memakai `accessToken`. HTTP 401 tersebut bukan pengujian yang
setara dengan perilaku aplikasi. Selain itu request uji belum menambahkan
semua header yang dibentuk aplikasi, terutama
`x-plnmobile-token`, `x-device-info`, `signature`, dan `timestamp`.
Dua izin awal masing-masing mencakup satu GET; uji ketiga dilakukan setelah
permintaan pengguna untuk tes ulang. Tidak ada pembelian yang dilakukan.

## Pemeriksaan lanjutan: login dan siklus sesi

Bagian ini berdasarkan disassembly, string reference, dan call graph pada
salinan binary. Uji profil langsung telah berhasil dengan sesi tersimpan;
login baru dan refresh langsung belum terbukti berhasil.

### Login akun PLN

| Bagian | Temuan | Bukti |
| --- | --- | --- |
| Login PIN | Body `securityCode`, `phoneNumber`, `ipAddress`, `additional`; POST `/u/user/v1/user/auth/validate-security-code` | `sub_539c10`, `0x81c790` |
| PIN lalu OTP | Handler membaca `pin`/`password`, mencoba login PIN, dan memiliki cabang fallback OTP saat gagal | `sub_538c58`; call ke `sub_539730` dan literal pesan fallback |
| Minta OTP | POST `/u/user/v1/user/auth/request-otp` atau `/request-otp-wa`; body `phoneNumber`, `otpType: LOGIN` | `stub_2dd6dc`, `0x5c025c`; pilihan SMS/WA ada di assembly |
| Verifikasi OTP | POST `/u/user/v1/user/auth/login-otp`; body `idToken: null`, `phoneNumber`, `otp`, `otpType: LOGIN`, `additional` | `stub_2dd344`, `0x5bfec4` |
| Hasil login | Membaca `data.accessToken`, `refreshToken`, dan `user`, lalu memanggil pengolah token `sub_4fffa0` | `sub_5375f4` (OTP), `sub_539730` (PIN) |
| Akun belum selesai didaftarkan | Ada cabang `registerToken`/`needPin`; OTP valid tidak selalu menghasilkan sesi penuh | `sub_5375f4` |
| Pembatasan versi | Handler PIN mengenali pesan pembaruan versi dan status `gated`; belum terbukti dialami akun ini | `sub_539730` |

Payload `additional` memuat `fcmToken`, `latitude`, `longitude`,
`deviceName`, `devicePlatform: android`, `devicePlatformVersion`,
`plnMobileVersion`, dan `uuid` (`stub_2dd448`, `0x5bffc8`).
Di binary ini, `fcmToken` mengambil field `plnMobileToken`, dan `uuid`
mengambil field `incremental` pada profil perangkat. Identitas perangkat
dan token aplikasi dapat dibuat lokal, lalu disimpan dan dimuat kembali;
validitas identitas baru di server belum diuji.

Login OTP/PIN memakai pembungkus POST `sub_5278c0`, yang membentuk header
dasar dan `x-device-info`. Pembungkus itu berbeda dari pembungkus request
transaksi bertanda tangan; jangan menyalin aturan header transaksi ke login
tanpa mencocokkan jalur masing-masing.

### Pemilihan token dan pembaruan sesi

Serialisasi `stub_2c074c` memetakan field object offset `0x3f` ke
`accessToken`, `0x47` ke `refreshToken`, dan `0x4f` ke `plnMobileToken`.
Assembly `sub_500980` menunjukkan:

- Endpoint profil `/auth/v1/me`, beberapa endpoint meter, `/api/v3/`, dan
  `/gami/sync-account` menuju cabang Bearer dari field `0x47`.
- Request access-token, validasi security code, dan pemeriksaan status
  security code memiliki pengecualian terhadap header Bearer.
- Jalur umum memilih access token yang berbentuk JWT, dengan fallback
  ke field refresh token. Ini perilaku klien yang ditemukan, bukan aturan
  OAuth umum yang diasumsikan.
- Pada jalur access token, masa berlaku diperiksa dengan margin 60.000 ms.
  Ada panggilan refresh ketika token mendekati kedaluwarsa.

`sub_4ffd90` mengirim `refreshToken` ke `/u/auth/v1/access-token`, lalu
memanggil `sub_4fffa0` dan penyimpanan `sub_4fd5e0`. Pengolah token membaca
`accessTokenExpiresSec` dan `refreshTokenExpiresMins`, menghitung waktu
kedaluwarsa, serta memiliki fallback pembacaan claim JWT `exp`.
`sub_4ffbbc` menyimpan completer untuk berbagi proses refresh yang sedang
berjalan. Wrapper `sub_4ff944` memiliki jalur refresh dan percobaan ulang
setelah pesan `Unauthorized`, `token expired`, atau `tidak diotorisasi`.
Keberhasilan refresh dan perilaku setelah refresh token ditolak belum diuji.

### Persistensi, restart, dan logout

- Token, expiry, profil perangkat, serta data akun diserialisasi ke
  `accounts.data`; status lokal disimpan di `accounts.loggedin`.
- `sub_50490c` memuat JSON sesi dan field `jar` ke cookie jar HTTP.
- `sub_507740` dan `sub_50802c` memuat ulang akun/sesi dari database saat
  restore. Kehadiran data lokal atau `loggedin=1` tidak membuktikan token
  masih diterima upstream.
- Jalur disconnect `sub_546a84` memanggil handler lokal `/logout` melalui
  `sub_546e58`, kemudian memperbarui database. Pencabutan token di server
  PLN belum terkonfirmasi; jangan menjanjikan logout global dari temuan ini.
- Alur pembayaran memiliki sesi gateway tersendiri, misalnya parameter
  `sessionId` BilPay; login PLN saja belum membuktikan pembayaran wallet
  dapat diselesaikan oleh pengganti Go.

### Sesi dashboard web yang saat ini digunakan

`server.py` memakai login password dashboard dan cookie `gd_session`.
Password dibandingkan melalui hash PBKDF2; sesi berupa ID acak, disimpan
dalam dictionary `SESSIONS` di memori, dengan TTL server 14 hari yang
diperpanjang saat diakses. Cookie `HttpOnly`/`SameSite=Lax` diberi Max-Age
14 hari saat login; kode tersebut tidak memperbarui Max-Age pada setiap
akses. Restart proses menghapus sesi dashboard. Logout dashboard menghapus
sesi web dan cookie, tanpa membuktikan bahwa akun PLN ikut logout.

### Bagian yang belum tervalidasi

Saat analisis awal belum ada uji end-to-end login PIN/OTP, pembaruan token, pemulihan setelah
restart, pencabutan sesi upstream, maupun pembayaran wallet menggunakan Go.
Kandidat signature telah disertakan pada GET profil yang berhasil, tetapi
belum dibandingkan dengan request native yang diketahui diterima atau
divalidasi pada endpoint pembayaran. Temuan ini memperjelas kelayakan
porting, tetapi belum membuktikan pengganti penuh siap digunakan.

## Sisa pekerjaan agar Go bisa order sendiri

1. Pulihkan format persis `x-device-info`, pesan dan algoritme `signature`,
   serta hubungan `x-plnmobile-token` dengan profil perangkat. Fungsi
   `stub_2c1ce8`, `stub_2c1ad0`, `sub_5005e8`, dan `sub_5023d4` adalah
   titik analisis berikutnya. Binary menyimpan konstanta tersamar untuk
   penandatanganan; nilainya sengaja tidak dicatat di sini.
2. Cocokkan kontrak respons dan transisi order dari transaksi lokal yang
   berhasil. Jangan menganggap `check=1` sebagai pembelian.
3. Buat klien Go yang menyimpan kredensial dengan aman, me-refresh token,
   memakai `idtrx` idempoten, dan menampilkan status yang pasti ketika
   pembayaran masih diproses.
4. Validasi autentikasi dengan request read-only yang diizinkan secara
   terpisah, kemudian uji transaksi berbayar hanya atas instruksi eksplisit
   dengan nominal dan tujuan yang disetujui.

## Implementasi Go dan hasil validasi terbaru

Launcher sekarang menjalankan `pln-web.exe` dari source Go di folder proyek,
tanpa proxy Python atau PLNMobile.exe. Akun, konfigurasi signing, password
dashboard dan riwayat diimpor sekali melalui stdin lalu disimpan dalam vault
Windows DPAPI. Data lama tetap tersedia di file asal.

- Refresh kedua akun langsung dari Go: berhasil, token baru tersimpan.
- GET profil sesudah refresh: berhasil pada kedua akun.
- Cek meter langsung: berhasil, 48 field terstruktur.
- Push order dan check fee: berhasil.
- Confirm payment awal gagal HTTP 400 karena orderID dikirim sebagai JSON.
  Disassembly membedakan argumen query `Gtf` dari argumen `data`.
  Sesudah orderID dipindahkan ke query dan body menjadi `{}`, penawaran
  Rp20.000 berhasil; biaya Rp0 dan total Rp20.000. Belum ada debit saldo.
- History memakai hash dengan akhiran `-INQUIRY` diganti `-TRANSACTION`.
- Konfirmasi menyimpan VA dari `paymentMethods.billKey`.
- Signing Allo: SHA256 dari appId, nonce 8 karakter, timestamp milidetik (dikoreksi 27 September),
  komponen kosong, dan JSON body yang dipisahkan `|`; digest ditandatangani
  RSA PKCS1 v1.5 tanpa DigestInfo, output heksadesimal. Bukti: stub_2d23b0,
  stub_3bdd78 (konstanta awal SHA256), stub_2d2738.
- Kunci signing tidak dimasukkan ke source. Diambil saat migrasi dan
  disimpan hanya di vault terenkripsi.
- Alur pembayaran Allo, status gateway, payment-check PLN dan pembacaan
  token terimplementasi serta diuji dengan upstream palsu.
- 8 tes backend lulus, termasuk single refresh, token ditolak, restart,
  duplicate payment, CSRF, redirect, quote dan alur Allo.
- UI diuji pada desktop 1366x900 dan mobile 390x844 dengan data contoh.

Sesudah implementasi, satu login PIN dan satu login OTP WhatsApp berhasil
langsung dari Go ke PLN. Sesi hasil login disimpan terenkripsi, dibuka ulang,
dan diterima GET profil. Pada tahap ini pembayaran Allo nyata belum diuji. Keberhasilan
penawaran belum membuktikan debit dan penerbitan token end-to-end. Metode
selain Allo menggunakan halaman pembayaran penyedia, bukan auto debit.
Fitur legacy reward dan webhook proxy belum diporting ke backend Go.

### Temuan dari percobaan Allo pertama

Satu percobaan order nyata berhasil melalui penawaran PLN dan menerima URL
pembayaran Allo. Order kemudian tersimpan sebagai `unknown` dengan error gateway
`HTTP 401: Invalid signature`; struk dan token belum tersedia. Pengecekan detail
riwayat PLN sesudah itu mengembalikan 404 karena transaksi belum ditemukan,
sehingga semula menutupi error tanda tangan tersebut di UI. Kode kini
mempertahankan error asli ketika riwayat belum ada dan memberi label sumber
error gateway sebagai Allo Wallet. Algoritme tanda tangan Allo yang dipakai Go
masih perlu dicocokkan dengan request native yang benar-benar diterima;
pengujian mock hanya membuktikan konsistensi implementasi Go dengan dirinya
sendiri. Jangan menganggap percobaan ini berhasil atau mengulang pembayaran
sebelum status saldo dan riwayat diverifikasi.

Alur Go berikutnya menggunakan URL checkout HTTPS yang dikembalikan PLN.
Untuk Allo, host dibatasi ke `ipg.allobank.co.id`; backend tidak lagi
memanggil `payment-order-confirm` atau `payment-h5` secara otomatis.
Pengguna menyelesaikan pembayaran di halaman penyedia dan Go membaca status
dari riwayat PLN. Alur hosted checkout ini telah diuji dengan upstream palsu,
namun belum diuji berbayar pada layanan nyata.


### Koreksi signature dan pemulihan pembayaran langsung — 27 September 2026

- `stub_2d23b0` (PC 0x5b4f30) memanggil native waktu Dart lalu membagi
  mikrodetik dengan 1000. Go sebelumnya memakai `Unix()`; sekarang `UnixMilli()`.
  Rujukan runtime: https://raw.githubusercontent.com/dart-lang/sdk/main/sdk/lib/_internal/vm_shared/lib/date_patch.dart
  (`DateTime_currentTimeMicros`, `millisecondsSinceEpoch`).
- Nonce mengikuti alfabet native 62 karakter, panjang 8. Digest SHA256,
  padding RSA PKCS1 type 1 tanpa DigestInfo, dan output hex dipertahankan.
  Instruksi `stub_2d78b0` menunjukkan type 1, padding FF, separator 00,
  kemudian menyalin digest mentah. Tidak ada kunci di source atau log.
- Dua permintaan read-only `payment-status-h5` untuk order lama mendapat
  HTTP 200, kode aplikasi 82490424: nonce tidak valid/kedaluwarsa.
  Error signature 401 sebelumnya tidak muncul. Ini belum membuktikan
  debit atau konfirmasi menggunakan nonce baru berhasil end-to-end.
- Allo kembali memakai `payment-order-confirm` lalu `payment-h5` setelah
  pengguna menekan Bayar di popup. Total diverifikasi persis, termasuk pecahan;
  nonce hasil konfirmasi dipakai untuk debit. Metode lain tetap hosted checkout.
- `paymentStage` disimpan sebelum setiap tahap dan tersedia dalam JSON transaksi.
  Timeout/error tetap unknown; restart atau Cek status tidak mengulang debit.
  Riwayat 404 mempertahankan pesan kegagalan asli. Order unknown tidak diberi
  tautan checkout lain yang berpotensi memicu pembayaran kedua.
- Kode aplikasi dan HTTP dipisahkan agar 82490424 tidak dilabeli HTTP.
- Tes memakai kunci buatan lokal, fixture digest independen, pemulihan blok RSA,
  timestamp milidetik, alur bayar/status/struk, total berubah, konfirmasi ditolak,
  serta timeout debit dan restart. Semua debit tes menggunakan upstream palsu.
- Debit nyata setelah koreksi belum dilakukan. Order lama tetap unknown;
  nonce kedaluwarsa dan riwayat 404 bukan bukti bahwa saldo tidak terpotong.


### Limit pembelian dan metode lain — 27 September 2026

- `sub_520db4`, PC 0x803934: GET `/u/pp/v1/meter/denom-list?meterID=...`.
  Uji refresh auth ditolak 401; access auth berhasil. Respons top-level memuat
  `kwhMax`, `kwhPakai`, `kwhSisa`, `messageDenom`, dan `data` berupa daftar denom.
  Setiap item mempunyai `denom`, `kwh`, dan `isOnlySplu`. Tidak ada debit dalam uji.
  Endpoint ini ditambahkan pada Cek pelanggan dan validasi nominal penawaran.
- Pemeriksaan ulang string `app.so` menemukan `messageLimit`, `messageDenom`,
  `maxDenom`, dan pesan nominal tidak tersedia. Database log native yang dibaca
  secara agregat tidak memuat tabel kode numerik tetap untuk gagal karena
  limit. Kode `PURCHASE_LIMIT_EXCEEDED`/`DENOMINATION_UNAVAILABLE` pada H2H
  adalah normalisasi Gerbang PLN dari data denom-list. Kode numerik upstream
  tetap diteruskan secara terpisah bila memang ada dalam respons PLN.
- MotionPay `sub_51d2a4`: GET confirmation dengan reference-no/signature, parse
  hidden _token/total/EMONEY, cek saldo tertaut, POST store, POST submit berisi PIN,
  GET process. Implementasi memakai cookie jar per order, host tetap, total persis,
  PIN hanya di memori. Redirect tidak boleh menjalankan tahap pembayaran kedua kali.
  Native referensi: sub_51e5b8 (store), sub_51e380 (submit), sub_51e214 (process).
- CIMB Doku/Nagari native menerima billKey dan totalAmount, lalu mengunjungi URL
  process. Versi web menyediakan instruksi penyedia dan VA; transfer dilakukan user.
- CIMB Transfer native memakai `/payment/api/v3/gateway/inquiry/prepare`, `/set`,
  `/process`. Prepare memuat additional_data {logo_url:null,denom:null}, type prepaid,
  amount, meter_id, gateway_code cimb-transfer. Set memuat inquiry_id, gateway_code,
  cashback_amount. Voucher opsional dihilangkan. Implementasi dipisahkan dari
  adamantium, dengan persistensi hash/id/VA/total sebelum membuat instruksi.
  Probe quote-only: access auth 401; refresh auth mencapai HTTP 500 pada prepare.
  Tidak memanggil process/debit. Kegagalan ini tetap perlu diselesaikan dengan PLN;
  keberhasilan mock tidak membuktikan layanan nyata siap.
- BilPay native memanggil BILPAY_API eksternal `/payPlnMobile` dengan sessionId,
  nomor akun, PIN dan API key. Transfer otomatis CIMB juga memerlukan CIMB_API.
  Layanan tersebut bukan bagian dari PLNMobile.exe. Implementasi Go menyediakan
  checkout BilPay dan pembayaran bank manual, tidak mengklaim auto debit keduanya.
- Tes: total MotionPay berubah, PIN kosong, timeout submit, redirect eksternal,
  redirect ke process tanpa debit ganda, persistensi tanpa PIN/cookie, semua metode
  checkout, schema quote transfer, serta quota unavailable tanpa angka nol palsu.


### PIN MotionPay per akun dan pembaruan limit

Native `sub_51d2a4` membaca `payPin` transaksi dan menolak jika tidak tersedia.
Fallback pada `stub_2e11f0` terkait BilPay; tidak ditemukan bukti bahwa field
akun umum `pin` boleh dipakai sebagai PIN MotionPay. Field akun diperiksa
hanya nama dan jumlah terisi, tanpa mencetak nilai PIN. Tidak dilakukan
percobaan PIN menggunakan kredensial PLN.

Go kini mendukung `motionPayPin` terpisah per akun di vault DPAPI. API dashboard
hanya mengembalikan `motionPinConfigured`. Route penyimpanan dilindungi sesi
admin/CSRF dan penguncian akun. PIN popup mengoverride untuk satu transaksi,
sementara kolom kosong memakai PIN tersimpan. Riwayat tidak menyimpan PIN.
Uji read-only saldo MotionPay pada akun yang diperiksa berhasil, tetapi
`isBinded=false` dan amount tidak tersedia. Debit nyata belum dapat diuji.

Sesudah struk memuat token, backend meminta denom-list ulang dan menyimpan
`postPurchaseQuota`; snapshot `meterData.purchaseQuota` tetap sebelum bayar.
Perbarui limit pada transaksi berhasil dapat membaca ulang dengan jeda minimal
15 detik. Kegagalan membaca limit tidak membatalkan status pembelian berhasil.
Filter SPLU, urutan/deduplikasi denom dan maxDenomination dilakukan di backend.
Tes DPAPI/PIN fallback/redaksi API serta kuota Rp500rb -> Rp200rb lulus, termasuk
simpan PIN dan pembayaran simulasi di browser sampai dropdown diperbarui.
