package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	flags := flag.NewFlagSet(cmd, flag.ExitOnError)
	defaultListen := "127.0.0.1:8787"
	if v := os.Getenv("PLN_LISTEN"); v != "" {
		defaultListen = v
	}
	defaultVault := "data/go/state.enc"
	if v := os.Getenv("PLN_VAULT"); v != "" {
		defaultVault = v
	}
	listen := flags.String("listen", defaultListen, "alamat web")
	vault := flags.String("vault", defaultVault, "file sesi terenkripsi")
	meter := flags.String("meter", "", "opsional: cek meter read-only pada akun pertama")
	amount := flags.Int64("amount", 20000, "nominal penawaran")
	diagnosticOrder := flags.String("order", "", "opsional: nomor transaksi untuk diagnostik")
	paylaterOverride := flags.Bool("enabled", false, "aktifkan pengalihan H2H Allo ke PayLater")
	paymentUsername := flags.String("username", "", "akun pembayaran tersimpan")
	leanExport := flags.Bool("lean", false, "ekspor tanpa riwayat order (ringan untuk env Dokploy)")
	if len(os.Args) > 2 {
		_ = flags.Parse(os.Args[2:])
	}
	// The UI fingerprint reads only embedded assets, so it needs no vault lock.
	if cmd == "uibuild" {
		fmt.Println(uiBuild())
		return
	}
	// A diagnostic snapshot reads the atomically replaced vault and local log;
	// it neither obtains a writer lock nor makes upstream requests.
	if cmd == "diagnostics" {
		store, err := openStore(*vault)
		if err != nil {
			log.Fatal("Tidak bisa membaca vault diagnostik")
		}
		report, err := newEngine(store).diagnosticsReport(*diagnosticOrder)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			log.Fatal(err)
		}
		return
	}
	lockWait := time.Duration(0)
	if cmd == "serve" {
		lockWait = serveLockWait()
	}
	release, err := lockVault(*vault, lockWait)
	if err != nil {
		log.Fatal("Vault sedang digunakan proses lain: ", err)
	}
	defer release()
	if cmd == "import" {
		if _, err := os.Stat(*vault); !os.IsNotExist(err) {
			log.Fatal("vault sudah ada; impor tidak menimpa sesi")
		}
		state := newState()
		if err := json.NewDecoder(os.Stdin).Decode(&state); err != nil {
			log.Fatal("data impor tidak valid")
		}
		if state.Admin.Hash == "" || state.Key == "" {
			log.Fatal("impor tidak lengkap")
		}
		s := &Store{path: *vault, state: state}
		if err := s.update(func(*State) error { return nil }); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Impor berhasil: %d akun, %d riwayat; vault terenkripsi.\n", len(state.Accounts), len(state.Orders))
		return
	}
	if cmd == "export" {
		store, err := openStore(*vault)
		if err != nil {
			log.Fatal("Tidak bisa membaca vault untuk ekspor: ", err)
		}
		state := store.read()
		if *leanExport {
			state.Orders = map[string]*SavedOrder{}
			state.WebhookEvents = map[string]*WebhookEvent{}
			state.IntegrationRefs = map[string]string{}
			state.Sessions = map[string]Session{}
			if err := json.NewEncoder(os.Stdout).Encode(state); err != nil {
				log.Fatal(err)
			}
			return
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(state); err != nil {
			log.Fatal(err)
		}
		return
	}
	if cmd == "serve" {
		if _, statErr := os.Stat(*vault); os.IsNotExist(statErr) {
			if err := bootstrapVault(*vault); err != nil {
				log.Fatal("Gagal inisialisasi vault awal: ", err)
			}
		}
	}
	store, err := openStore(*vault)
	if err != nil {
		log.Fatal("Tidak bisa membuka vault; jalankan import-session.bat sekali. ", err)
	}
	e := newEngine(store)
	if cmd == "configure-payment-account" {
		username := *paymentUsername
		if *diagnosticOrder != "" {
			o, err := e.getOrder(*diagnosticOrder)
			if err != nil {
				log.Fatal("order acuan tidak ditemukan")
			}
			username = o.Username
		}
		if _, err := e.setPaymentAccount(username); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Akun pembayaran tersimpan; tidak ada order dibuat.")
		return
	}
	if cmd == "configure-h2h-paylater" {
		settings, err := e.setIntegrationAlloPayLater(*paylaterOverride)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(settings); err != nil {
			log.Fatal(err)
		}
		return
	}
	if cmd == "login-stdin" {
		var input struct {
			Username string `json:"username"`
			Mode     string `json:"mode"`
			Secret   string `json:"secret"`
			Channel  string `json:"channel"`
		}
		if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
			log.Fatal("input login tidak valid")
		}
		if !digits.MatchString(input.Username) || input.Secret == "" {
			log.Fatal("akun atau kode login tidak valid")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := e.login(ctx, input.Username, input.Mode, input.Secret, input.Channel); err != nil {
			log.Fatal("login PLN gagal: ", err)
		}
		fmt.Printf("login %s: OK; sesi disimpan terenkripsi\n", input.Mode)
		return
	}
	if cmd == "quote" {
		user := ""
		for _, o := range store.read().Orders {
			if o.Status == "success" {
				user = o.Username
				break
			}
		}
		if user == "" {
			for u := range store.read().Accounts {
				user = u
				break
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		o, err := e.prepare(ctx, &Order{ID: randomID(), Username: user, Meter: *meter, Amount: *amount, Method: "ALLOWALLET"})
		if err != nil {
			log.Fatal("quote gagal: ", err)
		}
		fmt.Printf("quote: %s; nominal=%d; biaya=%d; total=%d. Pembayaran belum dijalankan.\n", o.Status, o.Amount, o.Fee, o.Total)
		return
	}
	if cmd == "check" || cmd == "refresh" {
		for user := range store.read().Accounts {
			a, _ := e.account(user)
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			if cmd == "refresh" {
				err = e.refresh(ctx, a, true)
			} else {
				_, err = e.pln(ctx, a, "GET", "/u/auth/v1/me", nil)
				if err == nil && *meter != "" {
					var data M
					data, err = e.meter(ctx, a, *meter)
					if err == nil {
						fmt.Printf("meter: OK; %d field terstruktur\n", len(data))
					}
				}
			}
			cancel()
			if err != nil {
				fmt.Printf("%s: GAGAL (%s)\n", cmd, err)
			} else {
				fmt.Printf("%s: OK; access valid=%t; refresh tersedia=%t\n", cmd, a.AccessExpiry > now(), a.Refresh != "")
			}
			if *meter != "" {
				break
			}
		}
		return
	}
	if cmd != "serve" {
		log.Fatal("perintah: serve, import, check, refresh, diagnostics")
	}
	// An interrupted payment must never become a fresh payable quote after restart.
	if err = store.update(func(s *State) error {
		assignMissingTransactionNumbers(s)
		for _, o := range s.Orders {
			if o.Status == "processing" || o.Status == "preparing" {
				o.Status = "unknown"
				o.Message = "Proses terputus. Cek status sebelum membuat order baru."
			}
		}
		return nil
	}); err != nil {
		log.Fatal(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go e.autoRefresh(ctx)
	go e.reconciliationWorker(ctx)
	go e.webhookWorker(ctx)
	app := &App{engine: e, attempts: map[string]throttle{}}
	srv := &http.Server{Addr: *listen, Handler: app.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("PLN Web Go: http://%s (tanpa PLNMobile.exe)", *listen)
	log.Printf("UI build %s · PLNMobile %s", uiBuild(), appVersion)
	e.diagnostic(nil, "server_started", M{"diagnosticsVersion": 1})
	if err = srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func bootstrapVault(path string) error {
	if b64 := strings.TrimSpace(os.Getenv("PLN_STATE_JSON_B64")); b64 != "" {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("PLN_STATE_JSON_B64 tidak valid: %w", err)
		}
		state := newState()
		if err := json.Unmarshal(raw, &state); err != nil {
			return fmt.Errorf("JSON PLN_STATE_JSON_B64 tidak valid: %w", err)
		}
		if state.Admin.Hash == "" {
			return fmt.Errorf("PLN_STATE_JSON_B64 tidak memiliki admin hash")
		}
		s := &Store{path: path, state: state}
		if err := s.update(func(*State) error { return nil }); err != nil {
			return err
		}
		log.Printf("Bootstrap vault dari PLN_STATE_JSON_B64 berhasil (%d akun, %d riwayat).", len(state.Accounts), len(state.Orders))
		return nil
	}
	pw := strings.TrimSpace(os.Getenv("PLN_ADMIN_PASSWORD"))
	if pw == "" {
		pw = "changeme"
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash, err := pbkdf2.Key(sha256.New, pw, salt, 210000, 32)
	if err != nil {
		return err
	}
	state := newState()
	state.Admin = Admin{
		Salt:  hex.EncodeToString(salt),
		Hash:  hex.EncodeToString(hash),
		Iters: 210000,
	}
	if k := strings.TrimSpace(os.Getenv("PLN_HMAC_KEY")); k != "" {
		state.Key = k
	}
	if p := strings.TrimSpace(os.Getenv("PLN_HMAC_PREFIX")); p != "" {
		state.Prefix = p
	}
	s := &Store{path: path, state: state}
	if err := s.update(func(*State) error { return nil }); err != nil {
		return err
	}
	log.Printf("Vault baru diinisialisasi otomatis di %s.", path)
	return nil
}
