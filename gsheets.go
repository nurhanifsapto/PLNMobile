package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

func validateGoogleSheetsURL(raw string, allowPrivate bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 2048 {
		return "", errors.New("URL Google Sheets terlalu panjang")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("URL Google Sheets harus memakai HTTPS yang valid")
	}
	if !allowPrivate && !strings.EqualFold(u.Hostname(), "script.google.com") && !strings.EqualFold(u.Hostname(), "script.googleusercontent.com") {
		return "", errors.New("URL Google Sheets harus berupa Web App URL dari script.google.com")
	}
	return u.String(), nil
}

func formatWIB(ms int64) string {
	if ms <= 0 {
		return ""
	}
	wib := time.FixedZone("WIB", 7*3600)
	return time.UnixMilli(ms).In(wib).Format("2006-01-02 15:04:05")
}

func orderCustomerName(o *Order) string {
	if o == nil {
		return ""
	}
	if name := str(o.Receipt["consumer_name"]); name != "" {
		return name
	}
	if name := str(o.Receipt["name"]); name != "" {
		return name
	}
	return str(o.MeterData["name"])
}

func orderFullReply(o *Order) string {
	if o == nil {
		return ""
	}
	parts := []string{}
	if o.Hash != "" {
		parts = append(parts, "Hash: "+o.Hash)
	}
	if len(o.Receipt) > 0 {
		if groups, ok := o.Receipt["informations"].([]any); ok && len(groups) > 0 {
			for _, g := range groups {
				rows, _ := object(g)["data"].([]any)
				for _, r := range rows {
					rm := object(r)
					lbl := strings.TrimSpace(str(rm["label"]))
					if lbl == "" {
						lbl = strings.TrimSpace(str(rm["code"]))
					}
					val := strings.TrimSpace(str(rm["value"]))
					if lbl != "" && val != "" {
						parts = append(parts, lbl+": "+val)
					}
				}
			}
		} else {
			if raw, err := json.Marshal(o.Receipt); err == nil && len(raw) > 2 {
				s := string(raw)
				if len(s) > 4000 {
					s = s[:4000] + "..."
				}
				parts = append(parts, s)
			}
		}
	}
	if len(parts) == 0 && o.Message != "" {
		return o.Message
	}
	out := strings.Join(parts, " | ")
	if len(out) > 4000 {
		out = out[:4000] + "..."
	}
	return out
}

func googleSheetsRow(o *Order) M {
	source := "dashboard"
	if o.ExternalRef != "" {
		source = "h2h"
	} else if strings.HasPrefix(o.ID, "pln-") {
		source = "pln_history"
	}
	token := ""
	if o.Status == "success" {
		token = findToken(o.Receipt)
	}
	tariffPower := strings.TrimSpace(plnInfoField(o.Receipt, "power_tariff", "tariff_power", "tarif_daya", "segment_power"))
	if tariffPower == "" {
		t := strings.TrimSpace(str(o.MeterData["tariff"]))
		p := strings.TrimSpace(str(o.MeterData["power"]))
		if t != "" && p != "" {
			tariffPower = t + "/" + p
		} else if t != "" {
			tariffPower = t
		} else {
			tariffPower = p
		}
	}
	kwh := strings.TrimSpace(plnInfoField(o.Receipt, "kwh", "total_kwh", "jml_kwh"))
	if kwh == "" {
		kwh = strings.TrimSpace(str(o.Receipt["kwh"]))
	}
	return M{
		"id":            o.ID,
		"transactionNo": o.TransactionNo,
		"refId":         o.ExternalRef,
		"createdWIB":    formatWIB(o.Created),
		"updatedWIB":    formatWIB(o.Updated),
		"source":        source,
		"username":      o.Username,
		"meter":         o.Meter,
		"customerName":  orderCustomerName(o),
		"tariffPower":   tariffPower,
		"kwh":           kwh,
		"productCode":   integrationProductCode(o.Amount),
		"amount":        o.Amount,
		"fee":           o.Fee,
		"total":         o.Total,
		"method":        o.Method,
		"status":        o.Status,
		"token":         token,
		"va":            o.VA,
		"errorCode":     o.ErrorCode,
		"message":       o.Message,
		"plnHash":       o.Hash,
		"fullReply":     orderFullReply(o),
	}
}

func csvSafeCell(v string) string {
	if v == "" {
		return ""
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

func filterOrders(state State, status, meter, method, query string, limit int) []*Order {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	status = strings.TrimSpace(strings.ToLower(status))
	meter = strings.TrimSpace(meter)
	method = strings.TrimSpace(strings.ToUpper(method))
	query = strings.TrimSpace(strings.ToLower(query))

	list := []*Order{}
	for _, saved := range state.Orders {
		if saved.RetryOf != "" {
			continue
		}
		view := orderView(state, storedOrder(saved))
		if status != "" && status != "all" {
			if status == "pending_group" {
				if view.Status != "pending" && view.Status != "unknown" && view.Status != "processing" && view.Status != "awaiting_payment" && view.Status != "awaiting_otp" {
					continue
				}
			} else if status == "failed_group" {
				if view.Status != "failed" && view.Status != "prepare_failed" && view.Status != "payment_setup_failed" && view.Status != "closed" {
					continue
				}
			} else if strings.ToLower(view.Status) != status {
				continue
			}
		}
		if meter != "" && view.Meter != meter {
			continue
		}
		if method != "" && strings.ToUpper(view.Method) != method {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(strings.Join([]string{view.TransactionNo, view.ExternalRef, view.ID, view.Meter, view.Username, orderCustomerName(view)}, " "))
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		list = append(list, view)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Created > list[j].Created })
	if len(list) > limit {
		list = list[:limit]
	}
	return list
}

func exportOrdersCSV(orders []*Order) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM for Excel & Google Sheets
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"No", "No TRX", "Ref ID", "Waktu WIB", "Update WIB", "Sumber", "Akun PLN",
		"No Meter", "Nama Pelanggan", "Tarif/Daya", "kWh", "Produk", "Nominal", "Biaya", "Total",
		"Metode", "Status", "Token", "VA", "Error Code", "Pesan", "Hash PLN", "Full Reply",
	})
	for idx, o := range orders {
		row := googleSheetsRow(o)
		_ = w.Write([]string{
			strconv.Itoa(idx + 1),
			csvSafeCell(str(row["transactionNo"])),
			csvSafeCell(str(row["refId"])),
			csvSafeCell(str(row["createdWIB"])),
			csvSafeCell(str(row["updatedWIB"])),
			csvSafeCell(str(row["source"])),
			csvSafeCell(str(row["username"])),
			csvSafeCell(str(row["meter"])),
			csvSafeCell(str(row["customerName"])),
			csvSafeCell(str(row["tariffPower"])),
			csvSafeCell(str(row["kwh"])),
			csvSafeCell(str(row["productCode"])),
			strconv.FormatInt(o.Amount, 10),
			strconv.FormatInt(o.Fee, 10),
			strconv.FormatInt(o.Total, 10),
			csvSafeCell(o.Method),
			csvSafeCell(o.Status),
			csvSafeCell(str(row["token"])),
			csvSafeCell(o.VA),
			csvSafeCell(o.ErrorCode),
			csvSafeCell(o.Message),
			csvSafeCell(str(row["plnHash"])),
			csvSafeCell(str(row["fullReply"])),
		})
	}
	w.Flush()
	return buf.Bytes()
}

func (e *Engine) googleSheetsSettings() M {
	c := e.store.read().GoogleSheets
	return M{
		"url":       c.URL,
		"enabled":   c.Enabled,
		"hasSecret": c.Secret != "",
		"lastSync":  c.LastSync,
		"lastError": c.LastErr,
	}
}

func (e *Engine) saveGoogleSheetsSettings(rawURL, secret string, enabled bool) (M, error) {
	cleaned, err := validateGoogleSheetsURL(rawURL, e.webhookAllowPrivate)
	if err != nil {
		return nil, err
	}
	if enabled && cleaned == "" {
		return nil, errors.New("isi URL Web App Google Sheets terlebih dahulu")
	}
	secret = strings.TrimSpace(secret)
	err = e.store.update(func(s *State) error {
		s.GoogleSheets.URL = cleaned
		s.GoogleSheets.Enabled = enabled
		if secret != "" {
			s.GoogleSheets.Secret = secret
		}
		if cleaned == "" {
			s.GoogleSheets.LastErr = ""
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e.googleSheetsSettings(), nil
}

func (e *Engine) pushGoogleSheets(ctx context.Context, eventType string, rows []M) error {
	cfg := e.store.read().GoogleSheets
	if cfg.URL == "" {
		return errors.New("URL Google Sheets belum diatur")
	}
	payload, err := json.Marshal(M{
		"event":   eventType,
		"secret":  cfg.Secret,
		"sentAt":  now(),
		"rows":    rows,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := e.webhookHTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	var syncErr error
	if err != nil {
		syncErr = errors.New("koneksi ke Google Sheets gagal")
	} else {
		defer resp.Body.Close()
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		bodyText := strings.TrimSpace(string(rawBody))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			syncErr = fmt.Errorf("Google Sheets menolak request (HTTP %d)", resp.StatusCode)
		} else if strings.HasPrefix(strings.ToLower(bodyText), "<!doctype") || strings.HasPrefix(strings.ToLower(bodyText), "<html") {
			if strings.Contains(bodyText, "accounts.google.com") || strings.Contains(strings.ToLower(bodyText), "sign in") {
				syncErr = errors.New("Google Apps Script meminta login — pastikan Deploy Web App disetel 'Who has access: Anyone (Siapa saja)'")
			} else {
				syncErr = errors.New("Google Apps Script mengembalikan error HTML — pastikan script dibuat dari menu Ekstensi > Apps Script di dalam Spreadsheet lalu Deploy baru")
			}
		} else if bodyText != "" {
			var res map[string]any
			if jerr := json.Unmarshal(rawBody, &res); jerr == nil {
				if okVal, hasOK := res["ok"].(bool); hasOK && !okVal {
					if em := str(res["error"]); em != "" {
						syncErr = fmt.Errorf("Google Apps Script menolak: %s", em)
					} else {
						syncErr = errors.New("Google Apps Script mengembalikan ok=false")
					}
				}
			}
		}
	}
	_ = e.store.update(func(s *State) error {
		if syncErr == nil {
			s.GoogleSheets.LastSync = now()
			s.GoogleSheets.LastErr = ""
		} else {
			s.GoogleSheets.LastErr = syncErr.Error()
		}
		return nil
	})
	return syncErr
}

func (e *Engine) syncOrderToGoogleSheetsAsync(o *Order) {
	if o == nil {
		return
	}
	cfg := e.store.read().GoogleSheets
	if !cfg.Enabled || cfg.URL == "" {
		return
	}
	view := e.orderView(o)
	row := googleSheetsRow(view)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = e.pushGoogleSheets(ctx, "order.upsert", []M{row})
	}()
}

func (e *Engine) testGoogleSheets(ctx context.Context) (M, error) {
	row := M{
		"id":            "test-" + randomID()[:12],
		"transactionNo": "TRX-TEST-GSHEET",
		"refId":         "gsheet-smoke-test",
		"createdWIB":    formatWIB(now()),
		"updatedWIB":    formatWIB(now()),
		"source":        "test",
		"username":      "080000000000",
		"meter":         "123456789012",
		"customerName":  "TES KONEKSI PLN MOBILE",
		"tariffPower":   "R1M/900VA",
		"kwh":           "13.2",
		"productCode":   "PLN_20000",
		"amount":        20000,
		"fee":           0,
		"total":         20000,
		"method":        "ALLOWALLET",
		"status":        "test",
		"token":         "",
		"va":            "",
		"errorCode":     "",
		"message":       "Tes koneksi Google Sheets dari PLN Mobile berhasil.",
		"plnHash":       "test-hash",
		"fullReply":     "Hash: test-hash | Status: Tes koneksi Google Sheets berhasil",
	}
	if err := e.pushGoogleSheets(ctx, "sheets.test", []M{row}); err != nil {
		return nil, err
	}
	return M{"ok": true, "settings": e.googleSheetsSettings()}, nil
}

func (e *Engine) syncAllOrdersToGoogleSheets(ctx context.Context) (M, error) {
	orders := filterOrders(e.store.read(), "", "", "", "", 1000)
	rows := make([]M, 0, len(orders))
	for _, o := range orders {
		rows = append(rows, googleSheetsRow(o))
	}
	if err := e.pushGoogleSheets(ctx, "orders.sync_all", rows); err != nil {
		return nil, err
	}
	return M{"ok": true, "synced": len(rows), "settings": e.googleSheetsSettings()}, nil
}

func (e *Engine) setAccountDelay(seconds int) error {
	if seconds < 0 || seconds > 300 {
		return errors.New("jeda antar akun harus 0–300 detik")
	}
	return e.store.update(func(s *State) error {
		s.AccountDelaySeconds = seconds
		return nil
	})
}

func (e *Engine) integrationSummary() M {
	state := e.store.read()
	orders := filterOrders(state, "", "", "", "", 200)
	var successCount, pendingCount, failedCount, h2hCount, dashCount int
	var totalSuccess int64
	for _, o := range orders {
		if o.ExternalRef != "" {
			h2hCount++
		} else {
			dashCount++
		}
		switch o.Status {
		case "success":
			successCount++
			if o.Total > 0 {
				totalSuccess += o.Total
			} else {
				totalSuccess += o.Amount
			}
		case "pending", "unknown", "processing", "awaiting_payment", "awaiting_otp":
			pendingCount++
		case "failed", "prepare_failed", "payment_setup_failed", "closed":
			failedCount++
		}
	}
	readyAccounts := 0
	for _, a := range state.Accounts {
		if a.Status == "ready" {
			readyAccounts++
		}
	}
	return M{
		"totalOrders":        len(orders),
		"successOrders":      successCount,
		"pendingOrders":      pendingCount,
		"failedOrders":       failedCount,
		"h2hOrders":          h2hCount,
		"dashboardOrders":    dashCount,
		"totalSuccessAmount": totalSuccess,
		"readyAccounts":      readyAccounts,
		"totalAccounts":      len(state.Accounts),
		"googleSheetsActive": state.GoogleSheets.Enabled && state.GoogleSheets.URL != "",
	}
}

func extractPLNItems(payload M) []M {
	roots := []any{payload, payload["data"], object(payload["data"])["data"], object(payload["data"])["result"], payload["result"]}
	keys := []string{"activities", "transactions", "history", "histories", "items", "list", "content", "results"}
	for _, r := range roots {
		if arr, ok := r.([]any); ok {
			out := make([]M, 0, len(arr))
			for _, x := range arr {
				if m := object(x); len(m) > 0 {
					out = append(out, m)
				}
			}
			return out
		}
		if m := object(r); len(m) > 0 {
			for _, k := range keys {
				if arr, ok := m[k].([]any); ok {
					out := make([]M, 0, len(arr))
					for _, x := range arr {
						if im := object(x); len(im) > 0 {
							out = append(out, im)
						}
					}
					return out
				}
			}
		}
	}
	return nil
}

func parsePLNTimeMs(v any) (int64, bool) {
	const minValidUnixSec int64 = 946684800 // 2000-01-01T00:00:00Z
	toMs := func(n int64) (int64, bool) {
		if n < minValidUnixSec {
			return 0, false
		}
		if n < 100000000000 {
			return n * 1000, true
		}
		return n, true
	}
	switch x := v.(type) {
	case float64:
		return toMs(int64(x))
	case int64:
		return toMs(x)
	case int:
		return toMs(int64(x))
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return toMs(n)
		}
	}
	s := strings.TrimSpace(str(v))
	if s == "" {
		return 0, false
	}
	// Pure numeric Unix timestamp string (seconds or milliseconds)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return toMs(n)
	}
	// Normalize Indonesian month names & trailing WIB/WITA/WIT labels.
	repl := strings.NewReplacer(
		"Januari", "Jan", "Februari", "Feb", "Maret", "Mar", "April", "Apr",
		"Mei", "May", "Juni", "Jun", "Juli", "Jul", "Agustus", "Aug", "Agu", "Aug",
		"September", "Sep", "Oktober", "Oct", "Okt", "Oct", "November", "Nov",
		"Desember", "Dec", "Des", "Dec",
		" WIB", "", " WITA", "", " WIT", "", ",", "",
	)
	norm := strings.TrimSpace(repl.Replace(s))
	wib := time.FixedZone("WIB", 7*3600)

	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05 -0700",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), true
		}
	}
	localLayouts := []string{
		"2006-01-02 15:04:05.999",
		"2006-01-02T15:04:05.999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"02-01-2006 15:04:05",
		"02-01-2006 15:04",
		"02/01/2006 15:04:05",
		"02/01/2006 15:04",
		"02 Jan 2006 15:04:05",
		"2 Jan 2006 15:04:05",
		"02 Jan 2006 15:04",
		"2 Jan 2006 15:04",
		"02 Jan 2006 15.04",
		"2 Jan 2006 15.04",
		"2006-01-02",
	}
	for _, layout := range localLayouts {
		if t, err := time.ParseInLocation(layout, norm, wib); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

func plnField(m M, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil && str(v) != "" {
			return v
		}
		if d := object(m["data"]); len(d) > 0 {
			if v, ok := d[k]; ok && v != nil && str(v) != "" {
				return v
			}
		}
	}
	return nil
}

func plnInfoField(detail M, codes ...string) string {
	groups, _ := detail["informations"].([]any)
	for _, g := range groups {
		rows, _ := object(g)["data"].([]any)
		for _, r := range rows {
			rm := object(r)
			code := strings.ToLower(str(rm["code"]))
			for _, want := range codes {
				if code == want && str(rm["value"]) != "" {
					return str(rm["value"])
				}
			}
		}
	}
	return ""
}

func (e *Engine) importPLNHistory(ctx context.Context, username string, pages int) (M, error) {
	if pages <= 0 {
		pages = 50
	}
	if pages > 100 {
		pages = 100
	}
	state := e.store.read()
	targets := []string{}
	if username != "" {
		targets = append(targets, username)
	} else {
		for u, acc := range state.Accounts {
			if acc.Status == "ready" {
				targets = append(targets, u)
			}
		}
		sort.Strings(targets)
	}
	if len(targets) == 0 {
		return nil, errors.New("belum ada akun PLN aktif untuk disinkronkan")
	}

	existingHashes := map[string]bool{}
	for _, saved := range state.Orders {
		if saved.Hash != "" {
			existingHashes[saved.Hash] = true
		}
	}

	imported, updated, skipped, fetchedPages := 0, 0, 0, 0
	for _, u := range targets {
		seenInRun := map[string]bool{}
		for p := 0; p < pages; p++ {
			payload, err := e.plnActivity(ctx, u, "", p)
			if err != nil {
				if p == 0 && len(targets) == 1 {
					return nil, err
				}
				break
			}
			items := extractPLNItems(payload)
			if len(items) == 0 {
				break
			}
			fetchedPages++
			newInPage := 0
			for _, item := range items {
				hash := str(plnField(item, "hash", "inquiryHash", "transactionHash", "transaction_hash"))
				if hash == "" || seenInRun[hash] {
					continue
				}
				seenInRun[hash] = true
				newInPage++
				if existingHashes[hash] {
					// Backfill accurate timestamp (and fix 1970 TRX numbers) on previously imported PLN orders.
					ts, ok := parsePLNTimeMs(plnField(item, "paidAt", "paid_at", "paymentDate", "payment_date", "createdAt", "created_at", "transactionDate", "date", "timestamp"))
					orderID := "pln-" + hash
					if len(orderID) > 80 {
						orderID = orderID[:80]
					}
					changed := false
					_ = e.store.update(func(s *State) error {
						saved := s.Orders[orderID]
						if saved == nil {
							return nil
						}
						bestTS := ts
						hasTS := ok
						if len(saved.Receipt) > 0 {
							if rts, rok := parsePLNTimeMs(plnField(saved.Receipt, "paidAt", "paid_at", "paymentDate", "payment_date", "transactionDate", "createdAt", "created_at")); rok {
								bestTS = rts
								hasTS = true
							} else if its, iok := parsePLNTimeMs(plnInfoField(saved.Receipt, "paid_at", "payment_date", "transaction_date", "created_at", "tanggal_bayar", "waktu_pembelian")); iok {
								bestTS = its
								hasTS = true
							}
						}
						if len(saved.Receipt) == 0 && len(item) > 0 {
							saved.Receipt = item
							changed = true
						}
						if hasTS && bestTS > 0 {
							if saved.Created != bestTS {
								saved.Created = bestTS
								saved.Updated = bestTS
								changed = true
							}
							if strings.HasPrefix(saved.TransactionNo, "TRX-01011970") || saved.TransactionNo == "" {
								saved.TransactionNo = nextTransactionNo(s, bestTS)
								changed = true
							}
						}
						return nil
					})
					if changed {
						updated++
					}
					skipped++
					continue
				}
				orderID := "pln-" + hash
				if len(orderID) > 80 {
					orderID = orderID[:80]
				}
				created, hasCreated := parsePLNTimeMs(plnField(item, "paidAt", "paid_at", "paymentDate", "payment_date", "createdAt", "created_at", "transactionDate", "date", "timestamp"))
				if !hasCreated {
					created = now()
				}
				amount := num(plnField(item, "amount", "nominal", "totalAmount", "total"))
				total := num(plnField(item, "totalAmount", "total", "amount", "nominal"))
				if total == 0 {
					total = amount
				}
				meter := str(plnField(item, "meterId", "customerId", "number", "meter_id"))
				method := strings.ToUpper(str(plnField(item, "paymentMethod", "payment_gateway")))
				if method == "" {
					method = "ALLOWALLET"
				}

				receipt := item
				meterData := M{}
				status := "failed"
				stage := ""
				msg := "Penawaran PLN belum dibayar / kedaluwarsa (dari riwayat PLN)."

				if strings.HasSuffix(hash, "-TRANSACTION") {
					status = "imported"
					msg = "Disinkronkan dari riwayat PLN."
					if detail, derr := e.plnActivityDetail(ctx, u, hash); derr == nil {
						content := object(detail["data"])
						if len(content) > 0 {
							receipt = content
							if detailTS, ok := parsePLNTimeMs(plnField(content, "paidAt", "paid_at", "paymentDate", "payment_date", "transactionDate", "createdAt", "created_at")); ok {
								created = detailTS
							} else if infoTS, ok := parsePLNTimeMs(plnInfoField(content, "paid_at", "payment_date", "transaction_date", "created_at", "tanggal_bayar", "waktu_pembelian")); ok {
								created = infoTS
							}
							if mNo := plnInfoField(content, "meter_no", "meter_id", "customer_id", "idpel"); mNo != "" && meter == "" {
								meter = mNo
							}
							if cName := plnInfoField(content, "consumer_name", "customer_name", "name"); cName != "" {
								meterData["name"] = cName
								receipt["consumer_name"] = cName
							}
							if tok := findToken(content); tok != "" {
								receipt["token"] = tok
								status = "success"
								stage = "completed"
								msg = "Disinkronkan dari riwayat PLN. Token siap digunakan."
							}
						}
					}
				}
				if meter == "" {
					meter = str(plnField(item, "title", "productName"))
				}

				o := &Order{
					ID:           orderID,
					Username:     u,
					Meter:        meter,
					Amount:       amount,
					Total:        total,
					Fee:          max(0, total-amount),
					Method:       method,
					Created:      created,
					Updated:      created,
					Status:       status,
					PaymentStage: stage,
					Message:      msg,
					Hash:         hash,
					Receipt:      receipt,
					MeterData:    meterData,
				}
				if err := e.store.update(func(s *State) error {
					if s.Orders[o.ID] != nil {
						return nil
					}
					o.TransactionNo = nextTransactionNo(s, o.Created)
					s.Orders[o.ID] = &SavedOrder{Order: *o, Hash: o.Hash}
					return nil
				}); err == nil {
					existingHashes[hash] = true
					imported++
				}
			}
			if newInPage == 0 {
				break
			}
		}
	}
	return M{"ok": true, "imported": imported, "updated": updated, "skipped": skipped, "pages": fetchedPages}, nil
}
