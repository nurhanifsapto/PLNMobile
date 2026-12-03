package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestH2HSummaryFilterExportAndGoogleSheetsSync(t *testing.T) {
	e := testEngine(t)
	e.webhookAllowPrivate = true

	var mu sync.Mutex
	seenEvents := map[string]int{}
	var receivedSecret string
	sheetServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Event  string `json:"event"`
			Secret string `json:"secret"`
			Rows   []M    `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		seenEvents[body.Event] = len(body.Rows)
		receivedSecret = body.Secret
		mu.Unlock()
		jsonResponse(w, 200, M{"ok": true})
	}))
	defer sheetServer.Close()
	e.webhookHTTP = sheetServer.Client()

	if _, err := e.saveGoogleSheetsSettings(sheetServer.URL, "sheet-secret-123", true); err != nil {
		t.Fatalf("save gsheets settings: %v", err)
	}
	if _, err := e.testGoogleSheets(context.Background()); err != nil {
		t.Fatalf("test gsheets: %v", err)
	}
	mu.Lock()
	testRows := seenEvents["sheets.test"]
	sec := receivedSecret
	mu.Unlock()
	if testRows != 1 || sec != "sheet-secret-123" {
		t.Fatalf("unexpected test payload: secret=%s rows=%d", sec, testRows)
	}

	_ = e.saveOrder(&Order{
		ID: "order-h2h-success-01", ExternalRef: "ref-001", Username: "081234567890",
		Meter: "537613702483", Amount: 20000, Total: 20000, Method: "ALLOWALLET",
		Status: "success", Created: now() - 1000,
		MeterData: M{"name": "BUDI SANTOSO"},
		Receipt:   M{"token": "1111 2222 3333 4444 5555"},
	})
	_ = e.saveOrder(&Order{
		ID: "order-dash-fail-02", Username: "081234567890",
		Meter: "537613702484", Amount: 50000, Total: 50000, Method: "MOTIONPAY",
		Status: "failed", Created: now(),
		MeterData: M{"name": "=HYPERLINK(\"evil\")"},
	})

	syncRes, err := e.syncAllOrdersToGoogleSheets(context.Background())
	mu.Lock()
	syncAllRows := seenEvents["orders.sync_all"]
	mu.Unlock()
	if err != nil || num(syncRes["synced"]) != 2 || syncAllRows != 2 {
		t.Fatalf("syncAll failed: res=%v err=%v rows=%d", syncRes, err, syncAllRows)
	}

	summary := e.integrationSummary()
	if num(summary["totalOrders"]) != 2 || num(summary["successOrders"]) != 1 || num(summary["failedOrders"]) != 1 || num(summary["h2hOrders"]) != 1 || num(summary["totalSuccessAmount"]) != 20000 {
		t.Fatalf("unexpected summary: %v", summary)
	}

	filtered := filterOrders(e.store.read(), "success", "537613702483", "ALLOWALLET", "", 10)
	if len(filtered) != 1 || filtered[0].ID != "order-h2h-success-01" {
		t.Fatalf("unexpected filtered orders: %+v", filtered)
	}

	csvBytes := exportOrdersCSV(filterOrders(e.store.read(), "", "", "", "", 10))
	csvText := string(csvBytes)
	if !strings.Contains(csvText, "1111 2222 3333 4444 5555") {
		t.Fatal("expected token in CSV export")
	}
	if strings.Contains(csvText, ",=HYPERLINK") {
		t.Fatal("CSV formula injection was not neutralized")
	}

	if err := e.setAccountDelay(15); err != nil {
		t.Fatalf("setAccountDelay: %v", err)
	}
	if e.store.read().AccountDelaySeconds != 15 {
		t.Fatal("AccountDelaySeconds not persisted")
	}
	if err := e.setAccountDelay(999); err == nil {
		t.Fatal("expected error for out-of-range accountDelaySeconds")
	}
}

func TestAllWalletBalancesAggregatesAlloAndPayLater(t *testing.T) {
	e := testEngine(t)
	if err := e.store.update(func(s *State) error {
		s.Accounts["081234567890"].AccessExpiry = now() + 3600000
		s.Accounts["081234567890"].Status = "ready"
		s.Accounts["081234567890"].LastPayLaterLimit = 500000
		s.Accounts["081234567890"].LastPayLaterAt = now()
		s.Accounts["089999999999"] = &Account{
			Username:     "089999999999",
			Access:       "a.b.c",
			Refresh:      "r.b.c",
			AccessExpiry: now() + 3600000,
			Status:       "ready",
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mock(t, e, func(w http.ResponseWriter, r *http.Request) {
		psp := r.URL.Query().Get("pspID")
		switch psp {
		case "ALLO-WALLET":
			jsonResponse(w, 200, M{"code": 200, "data": M{"isBinded": true, "amount": 150000, "balanceType": "WALLET"}})
		case "ALLO-PAYLATER":
			jsonResponse(w, 200, M{"code": 200, "data": M{"isBinded": true, "amount": nil}})
		case "MOTIONPAY":
			jsonResponse(w, 200, M{"code": 200, "data": M{"isBinded": false, "amount": nil}})
		default:
			jsonResponse(w, 404, M{"code": 404})
		}
	})

	res := e.allWalletBalances(context.Background())
	if num(res["totalAlloWallet"]) != 300000 || num(res["totalAlloPayLater"]) != 500000 || num(res["totalCombinedAllo"]) != 800000 {
		t.Fatalf("unexpected aggregated balances: %v", res)
	}
}

func TestParsePLNTimeMs(t *testing.T) {
	wib := time.FixedZone("WIB", 7*3600)
	want := time.Date(2026, 10, 2, 10, 34, 0, 0, wib).UnixMilli()
	cases := []struct {
		in   any
		want int64
	}{
		{"2026-10-02 10:34:00", want},
		{"2026-10-02T03:34:00Z", want},
		{"2026-10-02T10:34:00+07:00", want},
		{"2 Okt 2026, 10.34", want},
		{"02 Oktober 2026 10:34 WIB", want},
		{float64(want), want},
		{float64(want / 1000), want},
		{strconv.FormatInt(want, 10), want},
	}
	for _, tc := range cases {
		got, ok := parsePLNTimeMs(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("parsePLNTimeMs(%#v) = (%d, %v), want (%d, true)", tc.in, got, ok, tc.want)
		}
	}
	if got, ok := parsePLNTimeMs(2026); ok {
		t.Fatalf("parsePLNTimeMs(2026) should reject small numbers, got %d", got)
	}
}
