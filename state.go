package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type M = map[string]any
type Account struct {
	Username          string      `json:"username"`
	Access            string      `json:"accessToken"`
	Refresh           string      `json:"refreshToken"`
	AccessExpiry      int64       `json:"accessTokenExpiresAt"`
	RefreshExpiry     int64       `json:"refreshTokenExpiresAt"`
	MobileToken       string      `json:"plnMobileToken"`
	Device            M           `json:"deviceProfile"`
	AutoRefresh       bool        `json:"autoRefresh"`
	Status            string      `json:"status"`
	LastRefresh       int64       `json:"lastRefresh"`
	NextRefresh       int64       `json:"nextRefresh"`
	LastError         string      `json:"lastError"`
	MotionPayPIN      string      `json:"motionPayPin,omitempty"`
	LastPayLaterLimit int64       `json:"lastPayLaterLimit,omitempty"`
	LastPayLaterAt    int64       `json:"lastPayLaterAt,omitempty"`
	PLNCookies        []plnCookie `json:"plnCookies,omitempty"`
}
type Admin struct {
	Salt  string `json:"salt"`
	Hash  string `json:"hash"`
	Iters int    `json:"iters"`
}
type Session struct {
	Expires int64  `json:"expires"`
	CSRF    string `json:"csrf"`
}
type Order struct {
	ID                string `json:"id"`
	TransactionNo     string `json:"transactionNo,omitempty"`
	ExternalRef       string `json:"refId,omitempty"`
	RetryOf           string `json:"retryOf,omitempty"`
	RetryOrderID      string `json:"retryOrderId,omitempty"`
	CanRetry          bool   `json:"canRetry"`
	AttemptID         string `json:"attemptId,omitempty"`
	Attempts          []M    `json:"attempts,omitempty"`
	AutoPayOnCreate   bool   `json:"autoPayOnCreate,omitempty"`
	AutoPayAttempted  bool   `json:"autoPayAttempted,omitempty"`
	Username          string `json:"username"`
	Meter             string `json:"meter"`
	Amount            int64  `json:"amount"`
	Method            string `json:"method"`
	RequestedMethod   string `json:"requestedMethod,omitempty"`
	RequestedUsername string `json:"requestedUsername,omitempty"`
	AccountOverridden bool   `json:"accountOverridden,omitempty"`
	MethodOverridden  bool   `json:"methodOverridden,omitempty"`
	Created           int64  `json:"created"`
	Updated           int64  `json:"updated"`
	Expires           int64  `json:"expires"`
	Status            string `json:"status"`
	Message           string `json:"message"`
	ErrorCode         string `json:"errorCode,omitempty"`
	PaymentStage      string `json:"paymentStage,omitempty"`
	ClosedAt          int64  `json:"closedAt,omitempty"`
	ClosedFromStatus  string `json:"closedFromStatus,omitempty"`
	Total             int64  `json:"total"`
	Fee               int64  `json:"fee"`
	MeterData         M      `json:"meterData"`
	PostPurchaseQuota M      `json:"postPurchaseQuota,omitempty"`
	PayLater          M      `json:"payLater,omitempty"`
	AlloOTP           M      `json:"alloOtp,omitempty"`
	Hash              string `json:"-"`
	Reference         string `json:"-"`
	PaymentURL        string `json:"paymentUrl,omitempty"`
	VA                string `json:"va,omitempty"`
	VAExpires         string `json:"vaExpires,omitempty"`
	GatewayCode       string `json:"gatewayCode,omitempty"`
	MethodName        string `json:"methodName,omitempty"`
	PaymentGuidance   any    `json:"paymentGuidance,omitempty"`
	Receipt           M      `json:"receipt,omitempty"`
	Gateway           M      `json:"-"`
}

// Private order fields must survive a restart but must not be returned to browsers.
type SavedOrder struct {
	Order
	Hash      string `json:"hash"`
	Reference string `json:"reference"`
	Gateway   M      `json:"gateway"`
}
type WebhookConfig struct {
	URL     string `json:"url"`
	Secret  string `json:"secret"`
	Enabled bool   `json:"enabled"`
}
type GoogleSheetsConfig struct {
	URL      string `json:"url"`
	Secret   string `json:"secret,omitempty"`
	Enabled  bool   `json:"enabled"`
	LastSync int64  `json:"lastSync,omitempty"`
	LastErr  string `json:"lastError,omitempty"`
}
type IntegrationConfig struct {
	PaymentUsername   string `json:"paymentUsername,omitempty"`
	AccountFailover   bool   `json:"accountFailover,omitempty"`
	KeyHash           string `json:"keyHash"`
	Secret            string `json:"secret"`
	Enabled           bool   `json:"enabled"`
	PayEnabled        bool   `json:"payEnabled"`
	MaxTotal          int64  `json:"maxTotal"`
	AutoPayEnabled    bool   `json:"autoPayEnabled"`
	ForceAlloPayLater bool   `json:"forceAlloPayLater"`
}
type WebhookEvent struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	OrderID      string           `json:"orderId,omitempty"`
	Created      int64            `json:"created"`
	Payload      json.RawMessage  `json:"payload"`
	Attempts     int              `json:"attempts"`
	NextAt       int64            `json:"nextAt"`
	DeliveredAt  int64            `json:"deliveredAt,omitempty"`
	LastStatus   int              `json:"lastStatus,omitempty"`
	LastError    string           `json:"lastError,omitempty"`
	LastResponse string           `json:"lastResponse,omitempty"`
	DeliveryLog  []WebhookAttempt `json:"deliveryLog,omitempty"`
}
type WebhookAttempt struct {
	At         int64  `json:"at"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	Response   string `json:"response,omitempty"`
	Error      string `json:"error,omitempty"`
}
type State struct {
	HoldFailedOrders    bool                     `json:"holdFailedOrders"`
	AccountDelaySeconds int                      `json:"accountDelaySeconds,omitempty"`
	Version             int                      `json:"version"`
	Admin               Admin                    `json:"admin"`
	Prefix              string                   `json:"prefix"`
	Key                 string                   `json:"key"`
	AlloKey             string                   `json:"alloKey"`
	Accounts            map[string]*Account      `json:"accounts"`
	Sessions            map[string]Session       `json:"sessions"`
	Orders              map[string]*SavedOrder   `json:"orders"`
	TransactionCounters map[string]int           `json:"transactionCounters"`
	Webhook             WebhookConfig            `json:"webhook"`
	WebhookEvents       map[string]*WebhookEvent `json:"webhookEvents"`
	GoogleSheets        GoogleSheetsConfig       `json:"googleSheets"`
	Integration         IntegrationConfig        `json:"integration"`
	IntegrationRefs     map[string]string        `json:"integrationRefs"`
}
type Store struct {
	mu    sync.Mutex
	path  string
	state State
	fault error
}

func newState() State {
	return State{Version: 1, Accounts: map[string]*Account{}, Sessions: map[string]Session{}, Orders: map[string]*SavedOrder{}, TransactionCounters: map[string]int{}, WebhookEvents: map[string]*WebhookEvent{}, IntegrationRefs: map[string]string{}}
}
func openStore(path string) (*Store, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err = crypt(b, false)
	if err != nil {
		return nil, err
	}
	s := &Store{path: path, state: newState()}
	if err = json.Unmarshal(b, &s.state); err != nil {
		return nil, err
	}
	if s.state.Version != 1 {
		return nil, errors.New("versi vault tidak didukung")
	}
	if s.state.WebhookEvents == nil {
		s.state.WebhookEvents = map[string]*WebhookEvent{}
	}
	if s.state.TransactionCounters == nil {
		s.state.TransactionCounters = map[string]int{}
	}
	if s.state.IntegrationRefs == nil {
		s.state.IntegrationRefs = map[string]string{}
	}
	return s, nil
}
func clone[T any](v T) T     { b, _ := json.Marshal(v); var out T; _ = json.Unmarshal(b, &out); return out }
func (s *Store) read() State { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.state) }
func (s *Store) update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	next := clone(s.state)
	if err := fn(&next); err != nil {
		return err
	}
	b, err := json.Marshal(next)
	if err == nil {
		b, err = crypt(b, true)
	}
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.path), 0700)
	}
	if err == nil {
		var f *os.File
		f, err = os.CreateTemp(filepath.Dir(s.path), ".vault-*")
		if err == nil {
			name := f.Name()
			defer os.Remove(name)
			_, err = f.Write(b)
			if err == nil {
				err = f.Sync()
			}
			ce := f.Close()
			if err == nil {
				err = ce
			}
			if err == nil {
				err = os.Rename(name, s.path)
			}
		}
	}
	if err != nil {
		s.fault = fmt.Errorf("penyimpanan gagal; restart setelah memperbaiki disk: %w", err)
		return s.fault
	}
	s.state = next
	return nil
}
func now() int64 { return time.Now().UnixMilli() }
func randomID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func object(v any) M {
	m, _ := v.(map[string]any)
	if m == nil {
		return M{}
	}
	return m
}
func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func num(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		var n int64
		fmt.Sscan(t, &n)
		return n
	}
	return 0
}
