// Package paddle implements Lemmego's payment gateway contract for Paddle.
//
// Paddle Checkout is opened by Paddle.js in the browser. Checkout therefore
// returns a typed provider handoff, while customer portal and catalog reads
// use Paddle's server API. Catalog prices determine whether a purchase is
// recurring or one-time.
package paddle

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lemmego.org/pay"
)

const (
	// APIBase is Paddle's live API root.
	APIBase = "https://api.paddle.com"
	// SandboxAPIBase is Paddle's sandbox API root.
	SandboxAPIBase = "https://sandbox-api.paddle.com"
	// SignatureHeaderName is the header Paddle uses to sign webhooks.
	SignatureHeaderName = "Paddle-Signature"
	maxResponseBody     = 1 << 20
)

// Config configures a Paddle gateway.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	Secrets    []string
	Tolerance  time.Duration
	LiveMode   bool
}

// Gateway is the Paddle implementation of pay.Gateway.
type Gateway struct {
	cfg    Config
	client *http.Client
	base   string
}

// New returns a Paddle gateway. Set BaseURL to SandboxAPIBase for sandbox
// credentials; the live API is the default.
func New(cfg Config) *Gateway {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	if base == "" {
		base = APIBase
	}
	return &Gateway{cfg: cfg, client: client, base: base}
}

// Name identifies rows written by this gateway.
func (g *Gateway) Name() string { return "paddle" }

// Livemode reports the environment configured for this gateway.
func (g *Gateway) Livemode() bool { return g.cfg.LiveMode }

// WebhookSignatureHeader returns Paddle's webhook signature header.
func (g *Gateway) WebhookSignatureHeader() string { return SignatureHeaderName }

// ConfigureWebhookSignature applies destination secrets supplied by
// pay.Provider. It is called during application setup, before requests run.
func (g *Gateway) ConfigureWebhookSignature(secrets []string, tolerance time.Duration) {
	if len(secrets) > 0 {
		g.cfg.Secrets = append([]string(nil), secrets...)
	}
	if tolerance > 0 {
		g.cfg.Tolerance = tolerance
	}
}

// AcknowledgeWebhookError prevents Paddle from retrying deliveries that fail
// signature validation. Paddle retries all non-2xx responses, but another
// attempt with the same invalid signature cannot succeed.
func (g *Gateway) AcknowledgeWebhookError(err error) bool {
	return errors.Is(err, pay.ErrBadSignature)
}

// Checkout prepares the Paddle.js handoff without creating a transaction.
// Paddle creates a transaction when Paddle.js opens the checkout, which is
// why retrying this method cannot create a second server-side transaction.
func (g *Gateway) Checkout(_ context.Context, req pay.CheckoutRequest) (*pay.Checkout, error) {
	quantity := req.Quantity
	if quantity == 0 {
		quantity = 1
	}
	if quantity < 1 || quantity > int64(^uint(0)>>1) {
		return nil, errors.New("paddle: checkout quantity must be a positive integer")
	}
	if req.PriceID == "" || req.ClientReference == "" {
		return nil, errors.New("paddle: checkout requires a price and client reference")
	}
	if req.IdempotencyKey != "" {
		return nil, fmt.Errorf("%w: Paddle.js checkout does not accept an idempotency key", pay.ErrUnsupported)
	}
	if req.TrialDays > 0 {
		return nil, fmt.Errorf("%w: configure trials on the Paddle price", pay.ErrUnsupported)
	}
	if req.CancelURL != "" {
		return nil, fmt.Errorf("%w: Paddle Checkout does not support a cancel URL", pay.ErrUnsupported)
	}

	custom := make(map[string]any, len(req.CustomData)+1)
	for key, value := range req.CustomData {
		custom[key] = value
	}
	custom["client_reference"] = req.ClientReference

	payload := checkoutPayload{
		Items:      []checkoutItem{{PriceID: req.PriceID, Quantity: int(quantity)}},
		CustomData: custom,
	}
	if req.CustomerID != "" {
		payload.Customer = &checkoutCustomer{ID: req.CustomerID}
	} else if req.Email != "" {
		payload.Customer = &checkoutCustomer{Email: req.Email}
	}
	if req.SuccessURL != "" {
		payload.Settings.SuccessURL = req.SuccessURL
	}
	return &pay.Checkout{Client: &pay.ClientCheckout{Provider: "paddle", Payload: payload}}, nil
}

// Portal creates an authenticated Paddle customer portal link. Paddle uses
// the return destination configured in its dashboard; returnURL is retained
// in the common gateway contract for providers that accept it.
func (g *Gateway) Portal(ctx context.Context, customerID, _ string) (string, error) {
	if customerID == "" {
		return "", errors.New("paddle: portal requires a customer id")
	}
	var out struct {
		Data struct {
			URLs struct {
				General struct {
					Overview string `json:"overview"`
				} `json:"general"`
			} `json:"urls"`
		} `json:"data"`
	}
	path := "/customers/" + url.PathEscape(customerID) + "/portal-sessions"
	if err := g.request(ctx, http.MethodPost, path, nil, &out); err != nil {
		return "", err
	}
	if out.Data.URLs.General.Overview == "" {
		return "", errors.New("paddle: the portal session has no overview URL")
	}
	return out.Data.URLs.General.Overview, nil
}

// Subscription reads and flattens a Paddle subscription.
func (g *Gateway) Subscription(ctx context.Context, id string) (*pay.Subscription, error) {
	if id == "" {
		return nil, errors.New("paddle: no subscription id")
	}
	var out struct {
		Data subscription `json:"data"`
	}
	if err := g.request(ctx, http.MethodGet, "/subscriptions/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out.Data.convert(), nil
}

// ChangeSubscriptionPrice replaces the expected primary item and keeps every
// other Paddle subscription item in the update payload. Paddle replaces the
// complete items list on update, so omitting an existing item would remove it.
func (g *Gateway) ChangeSubscriptionPrice(ctx context.Context, req pay.SubscriptionPriceChange) error {
	if req.SubscriptionID == "" || req.CurrentPriceID == "" || req.TargetPriceID == "" {
		return errors.New("paddle: subscription change needs subscription and price IDs")
	}
	var out struct {
		Data subscription `json:"data"`
	}
	path := "/subscriptions/" + url.PathEscape(req.SubscriptionID)
	if err := g.request(ctx, http.MethodGet, path, nil, &out); err != nil {
		return err
	}
	if out.Data.ID != req.SubscriptionID {
		return errors.New("paddle: subscription response did not match the requested subscription")
	}
	if out.Data.Status != "active" && out.Data.Status != "trialing" {
		return fmt.Errorf("paddle: cannot change a subscription with status %q", out.Data.Status)
	}
	items := make([]subscriptionUpdateItem, 0, len(out.Data.Items))
	matched := false
	for _, item := range out.Data.Items {
		priceID := item.Price.ID
		if priceID == req.CurrentPriceID {
			if matched {
				return errors.New("paddle: current price matches multiple subscription items")
			}
			priceID, matched = req.TargetPriceID, true
		}
		if priceID == "" || item.Quantity < 1 {
			return errors.New("paddle: subscription contains an invalid item")
		}
		items = append(items, subscriptionUpdateItem{PriceID: priceID, Quantity: item.Quantity})
	}
	if !matched {
		return errors.New("paddle: expected current price was not found on subscription")
	}
	if req.CurrentPriceID == req.TargetPriceID {
		return nil
	}
	mode := string(req.BillingMode)
	if mode != string(pay.ChangeProratedImmediately) && mode != string(pay.ChangeWithoutBilling) {
		return errors.New("paddle: unsupported subscription change billing mode")
	}
	body := struct {
		Items                []subscriptionUpdateItem `json:"items"`
		ProrationBillingMode string                   `json:"proration_billing_mode"`
	}{Items: items, ProrationBillingMode: mode}
	return g.request(ctx, http.MethodPatch, path, body, nil)
}

type subscriptionUpdateItem struct {
	PriceID  string `json:"price_id"`
	Quantity int    `json:"quantity"`
}

// Price reads a Paddle catalog price. A null billing cycle represents a
// one-time price and maps to an empty interval.
func (g *Gateway) Price(ctx context.Context, id string) (*pay.Price, error) {
	if id == "" {
		return nil, errors.New("paddle: no price id")
	}
	var out struct {
		Data price `json:"data"`
	}
	if err := g.request(ctx, http.MethodGet, "/prices/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	amount, err := strconv.ParseInt(out.Data.UnitPrice.Amount, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("paddle: price %q has an invalid unit amount", id)
	}
	result := &pay.Price{ID: out.Data.ID, Amount: pay.Money{Amount: amount, Currency: strings.ToLower(out.Data.UnitPrice.CurrencyCode)}}
	if out.Data.BillingCycle != nil {
		result.Interval = pay.Interval(out.Data.BillingCycle.Interval)
		result.IntervalCount = int64(out.Data.BillingCycle.Frequency)
	}
	return result, nil
}

// Verify authenticates a Paddle webhook and parses its event.
func (g *Gateway) Verify(payload []byte, signature string, now time.Time) (*pay.Event, error) {
	if err := VerifySignature(payload, signature, g.cfg.Secrets, now, g.cfg.Tolerance); err != nil {
		return nil, err
	}
	return ParseEvent(payload, g.cfg.LiveMode)
}

// VerifySignature checks Paddle's ts/h1 signature over timestamp + ':' + the
// exact request bytes, accepting the active rotation set of destination keys.
func VerifySignature(payload []byte, header string, secrets []string, now time.Time, tolerance time.Duration) error {
	if len(secrets) == 0 || header == "" {
		return fmt.Errorf("%w: Paddle signature or signing secret is missing", pay.ErrBadSignature)
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Second
	}
	var timestamp string
	var signatures []string
	for _, part := range strings.Split(header, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch key {
		case "ts":
			timestamp = value
		case "h1":
			signatures = append(signatures, value)
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || len(signatures) == 0 {
		return fmt.Errorf("%w: Paddle signature header is malformed", pay.ErrBadSignature)
	}
	signedAt := time.Unix(seconds, 0)
	if drift := now.Sub(signedAt); drift > tolerance || drift < -tolerance {
		return fmt.Errorf("%w: Paddle signature is outside the %s tolerance", pay.ErrBadSignature, tolerance)
	}
	signed := make([]byte, 0, len(timestamp)+1+len(payload))
	signed = append(signed, timestamp...)
	signed = append(signed, ':')
	signed = append(signed, payload...)
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(signed)
		for _, signature := range signatures {
			decoded, err := hex.DecodeString(signature)
			if err == nil && hmac.Equal(decoded, mac.Sum(nil)) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: no Paddle signature matched", pay.ErrBadSignature)
}

// ParseEvent decodes a previously verified Paddle event. Keep payload as the
// exact data object so applications can apply product-specific purchases.
func ParseEvent(payload []byte, liveMode bool) (*pay.Event, error) {
	var wire struct {
		ID       string          `json:"event_id"`
		Type     string          `json:"event_type"`
		Occurred string          `json:"occurred_at"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &wire); err != nil {
		return nil, fmt.Errorf("paddle: event payload is not JSON: %w", err)
	}
	if wire.ID == "" || wire.Type == "" || len(wire.Data) == 0 {
		return nil, errors.New("paddle: event payload is missing its id, type, or data")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, wire.Occurred)
	if err != nil {
		return nil, errors.New("paddle: event payload has an invalid occurred_at timestamp")
	}
	event := &pay.Event{ID: wire.ID, Type: wire.Type, CreatedAt: createdAt.UTC(), Livemode: liveMode, Data: append([]byte(nil), wire.Data...)}

	var common struct {
		ID             string         `json:"id"`
		CustomerID     string         `json:"customer_id"`
		SubscriptionID string         `json:"subscription_id"`
		CustomData     map[string]any `json:"custom_data"`
	}
	if err := json.Unmarshal(wire.Data, &common); err != nil {
		return nil, fmt.Errorf("paddle: %s event data is malformed: %w", wire.Type, err)
	}
	event.CustomerID = common.CustomerID
	event.ClientReference = stringValue(common.CustomData["client_reference"])
	if event.ClientReference == "" {
		event.ClientReference = stringValue(common.CustomData["client_reference_id"])
	}
	if strings.HasPrefix(wire.Type, "subscription.") {
		var raw subscription
		if err := json.Unmarshal(wire.Data, &raw); err != nil {
			return nil, fmt.Errorf("paddle: %s carries a malformed subscription: %w", wire.Type, err)
		}
		event.Subscription = raw.convert()
		event.CustomerID = event.Subscription.CustomerID
	} else if common.SubscriptionID != "" {
		event.Subscription = &pay.Subscription{ID: common.SubscriptionID, CustomerID: common.CustomerID}
	}
	return event, nil
}

func (g *Gateway) request(ctx context.Context, method, path string, body any, out any) error {
	if g.cfg.APIKey == "" {
		return errors.New("paddle: API key is not configured")
	}
	var encoded io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("paddle: encode request: %w", err)
		}
		encoded = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, g.base+path, encoded)
	if err != nil {
		return fmt.Errorf("paddle: create request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+g.cfg.APIKey)
	request.Header.Set("Paddle-Version", "1")
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := g.client.Do(request)
	if err != nil {
		return fmt.Errorf("paddle: API request failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBody+1))
	if err != nil {
		return fmt.Errorf("paddle: read API response: %w", err)
	}
	if len(data) > maxResponseBody {
		return errors.New("paddle: API response exceeds the size limit")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := strings.TrimSpace(string(data))
		if len(message) > 2048 {
			message = message[:2048]
		}
		return fmt.Errorf("paddle: API request failed with status %d: %s", response.StatusCode, message)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("paddle: decode API response: %w", err)
		}
	}
	return nil
}

type checkoutPayload struct {
	Items      []checkoutItem    `json:"items"`
	Customer   *checkoutCustomer `json:"customer,omitempty"`
	CustomData map[string]any    `json:"customData"`
	Settings   checkoutSettings  `json:"settings"`
}

type checkoutItem struct {
	PriceID  string `json:"priceId"`
	Quantity int    `json:"quantity"`
}

type checkoutCustomer struct {
	ID    string `json:"id,omitempty"`
	Email string `json:"email,omitempty"`
}

type checkoutSettings struct {
	SuccessURL string `json:"successUrl,omitempty"`
}

type price struct {
	ID        string `json:"id"`
	UnitPrice struct {
		Amount       string `json:"amount"`
		CurrencyCode string `json:"currency_code"`
	} `json:"unit_price"`
	BillingCycle *struct {
		Interval  string `json:"interval"`
		Frequency int    `json:"frequency"`
	} `json:"billing_cycle"`
}

type subscription struct {
	ID            string     `json:"id"`
	CustomerID    string     `json:"customer_id"`
	Status        string     `json:"status"`
	CanceledAt    *time.Time `json:"canceled_at"`
	CurrentPeriod *struct {
		EndsAt *time.Time `json:"ends_at"`
	} `json:"current_billing_period"`
	ScheduledChange *struct {
		Action string `json:"action"`
	} `json:"scheduled_change"`
	Items []struct {
		Quantity   int `json:"quantity"`
		TrialDates *struct {
			EndsAt *time.Time `json:"ends_at"`
		} `json:"trial_dates"`
		Price struct {
			ID        string `json:"id"`
			UnitPrice struct {
				Amount       string `json:"amount"`
				CurrencyCode string `json:"currency_code"`
			} `json:"unit_price"`
			BillingCycle *struct {
				Interval  string `json:"interval"`
				Frequency int    `json:"frequency"`
			} `json:"billing_cycle"`
		} `json:"price"`
	} `json:"items"`
}

func (s subscription) convert() *pay.Subscription {
	result := &pay.Subscription{ID: s.ID, CustomerID: s.CustomerID, Status: mapStatus(s.Status), Quantity: 1}
	if s.CanceledAt != nil {
		result.CanceledAt = s.CanceledAt
	}
	if s.CurrentPeriod != nil {
		result.CurrentPeriodEnd = s.CurrentPeriod.EndsAt
	}
	if s.ScheduledChange != nil && s.ScheduledChange.Action == "cancel" {
		result.CancelAtPeriodEnd = true
	}
	if len(s.Items) > 0 {
		item := s.Items[0]
		if item.TrialDates != nil {
			result.TrialEndsAt = item.TrialDates.EndsAt
		}
		result.PriceID = item.Price.ID
		result.Quantity = int64(item.Quantity)
		amount, err := strconv.ParseInt(item.Price.UnitPrice.Amount, 10, 64)
		if err == nil {
			result.UnitAmount = pay.Money{Amount: amount, Currency: strings.ToLower(item.Price.UnitPrice.CurrencyCode)}
		}
		if item.Price.BillingCycle != nil {
			result.Interval = pay.Interval(item.Price.BillingCycle.Interval)
			result.IntervalCount = int64(item.Price.BillingCycle.Frequency)
		}
	}
	result.MultipleItems = len(s.Items) > 1
	return result
}

func mapStatus(status string) pay.Status {
	switch status {
	case "active":
		return pay.StatusActive
	case "trialing":
		return pay.StatusTrialing
	case "past_due":
		return pay.StatusPastDue
	case "paused":
		return pay.StatusPaused
	case "canceled":
		return pay.StatusCanceled
	default:
		return pay.Status(status)
	}
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

var _ pay.Gateway = (*Gateway)(nil)
var _ pay.WebhookSignatureHeader = (*Gateway)(nil)
var _ pay.WebhookSignatureConfigurer = (*Gateway)(nil)
var _ pay.WebhookAcknowledgementPolicy = (*Gateway)(nil)
