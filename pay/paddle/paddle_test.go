package paddle_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lemmego.org/pay"
	"lemmego.org/pay/paddle"
)

func TestCheckoutBuildsPaddleClientHandoffAndRejectsUnsupportedOptions(t *testing.T) {
	gateway := paddle.New(paddle.Config{})
	checkout, err := gateway.Checkout(context.Background(), pay.CheckoutRequest{
		PriceID: "pri_1", ClientReference: "user-9", Email: "ada@example.com", Quantity: 2,
		SuccessURL: "https://app.test/paid", CustomData: map[string]any{"source": "upgrade"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if checkout.Client == nil || checkout.Client.Provider != "paddle" {
		t.Fatalf("checkout handoff = %+v", checkout)
	}
	var payload map[string]any
	encoded, err := json.Marshal(checkout.Client.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	items := payload["items"].([]any)
	item := items[0].(map[string]any)
	if item["priceId"] != "pri_1" || item["quantity"] != float64(2) {
		t.Fatalf("checkout items = %+v", items)
	}
	customer := payload["customer"].(map[string]any)
	if customer["email"] != "ada@example.com" {
		t.Fatalf("customer = %+v", customer)
	}
	custom := payload["customData"].(map[string]any)
	if custom["client_reference"] != "user-9" || custom["source"] != "upgrade" {
		t.Fatalf("custom data = %+v", custom)
	}

	for _, req := range []pay.CheckoutRequest{
		{PriceID: "p", ClientReference: "u", Quantity: -1},
		{PriceID: "", ClientReference: "u"},
		{PriceID: "p", ClientReference: ""},
		{PriceID: "p", ClientReference: "u", IdempotencyKey: "key"},
		{PriceID: "p", ClientReference: "u", TrialDays: 7},
		{PriceID: "p", ClientReference: "u", CancelURL: "https://app.test/cancel"},
	} {
		if _, err := gateway.Checkout(context.Background(), req); err == nil {
			t.Errorf("Checkout(%+v) succeeded", req)
		}
	}
	defaultQuantity, err := gateway.Checkout(context.Background(), pay.CheckoutRequest{PriceID: "p", ClientReference: "u"})
	if err != nil || defaultQuantity == nil {
		t.Fatalf("default quantity checkout = %+v, %v", defaultQuantity, err)
	}
}

func TestPriceAndSubscriptionDecodeCatalogAndRecurringState(t *testing.T) {
	t.Run("one time price", func(t *testing.T) {
		gateway, _ := serve(t, func(_ *http.Request, path string) (int, string) {
			if path != "/prices/pri%2Fone" {
				t.Errorf("path = %q", path)
			}
			return 200, `{"data":{"id":"pri-one","unit_price":{"amount":"2500","currency_code":"USD"},"billing_cycle":null}}`
		})
		price, err := gateway.Price(context.Background(), "pri/one")
		if err != nil || price.ID != "pri-one" || price.Amount.Amount != 2500 || price.Amount.Currency != "usd" || price.Interval != "" {
			t.Fatalf("price = %+v, %v", price, err)
		}
	})
	t.Run("subscription", func(t *testing.T) {
		gateway, _ := serve(t, func(_ *http.Request, _ string) (int, string) {
			return 200, `{"data":{"id":"sub_1","customer_id":"cus_1","status":"active","current_billing_period":{"ends_at":"2027-01-01T00:00:00Z"},"scheduled_change":{"action":"cancel"},"items":[{"quantity":3,"trial_dates":{"ends_at":"2026-12-20T00:00:00Z"},"price":{"id":"pri_1","unit_price":{"amount":"1900","currency_code":"USD"},"billing_cycle":{"interval":"month","frequency":1}}},{"quantity":1,"price":{"id":"pri_addon","unit_price":{"amount":"500","currency_code":"USD"}}}]}}`
		})
		sub, err := gateway.Subscription(context.Background(), "sub_1")
		if err != nil || sub.ID != "sub_1" || sub.CustomerID != "cus_1" || sub.Status != pay.StatusActive || sub.Quantity != 3 || sub.PriceID != "pri_1" || sub.UnitAmount.Currency != "usd" || sub.Interval != pay.Monthly || !sub.CancelAtPeriodEnd || !sub.MultipleItems {
			t.Fatalf("subscription = %+v, %v", sub, err)
		}
		if sub.CurrentPeriodEnd == nil || sub.TrialEndsAt == nil || sub.IntervalCount != 1 {
			t.Fatalf("subscription dates/interval = %+v", sub)
		}
	})
	t.Run("bad price amount", func(t *testing.T) {
		gateway, _ := serve(t, func(_ *http.Request, _ string) (int, string) {
			return 200, `{"data":{"id":"p","unit_price":{"amount":"x","currency_code":"USD"}}}`
		})
		if _, err := gateway.Price(context.Background(), "p"); err == nil {
			t.Fatal("Price accepted a nonnumeric amount")
		}
	})
	if _, err := paddle.New(paddle.Config{}).Price(context.Background(), ""); err == nil {
		t.Fatal("Price accepted an empty ID")
	}
	if _, err := paddle.New(paddle.Config{}).Subscription(context.Background(), ""); err == nil {
		t.Fatal("Subscription accepted an empty ID")
	}
}

func TestChangeSubscriptionPricePreservesUnchangedItems(t *testing.T) {
	var methods, bodies []string
	gateway, _ := serve(t, func(r *http.Request, _ string) (int, string) {
		methods = append(methods, r.Method)
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if r.Method == http.MethodGet {
			return 200, `{"data":{"id":"sub_1","status":"active","items":[{"quantity":2,"price":{"id":"old"}},{"quantity":1,"price":{"id":"addon"}}]}}`
		}
		return 200, `{"data":{}}`
	})
	err := gateway.ChangeSubscriptionPrice(context.Background(), pay.SubscriptionPriceChange{
		SubscriptionID: "sub_1", CurrentPriceID: "old", TargetPriceID: "new", BillingMode: pay.ChangeWithoutBilling,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, ",") != "GET,PATCH" {
		t.Fatalf("methods = %v", methods)
	}
	var body struct {
		Items []struct {
			PriceID  string `json:"price_id"`
			Quantity int    `json:"quantity"`
		} `json:"items"`
		Proration string `json:"proration_billing_mode"`
	}
	if err := json.Unmarshal([]byte(bodies[1]), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 2 || body.Items[0].PriceID != "new" || body.Items[0].Quantity != 2 || body.Items[1].PriceID != "addon" || body.Items[1].Quantity != 1 || body.Proration != string(pay.ChangeWithoutBilling) {
		t.Fatalf("update payload = %+v", body)
	}
}

func TestChangeSubscriptionPriceRejectsStaleOrUnsupportedChanges(t *testing.T) {
	for _, tc := range []struct {
		name, body string
	}{
		{"wrong subscription", `{"data":{"id":"other","status":"active","items":[]}}`},
		{"inactive subscription", `{"data":{"id":"sub","status":"paused","items":[]}}`},
		{"price absent", `{"data":{"id":"sub","status":"active","items":[{"quantity":1,"price":{"id":"other"}}]}}`},
		{"duplicate price", `{"data":{"id":"sub","status":"active","items":[{"quantity":1,"price":{"id":"old"}},{"quantity":1,"price":{"id":"old"}}]}}`},
		{"invalid item", `{"data":{"id":"sub","status":"active","items":[{"quantity":0,"price":{"id":"old"}}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway, _ := serve(t, func(_ *http.Request, _ string) (int, string) { return 200, tc.body })
			err := gateway.ChangeSubscriptionPrice(context.Background(), pay.SubscriptionPriceChange{SubscriptionID: "sub", CurrentPriceID: "old", TargetPriceID: "new", BillingMode: pay.ChangeWithoutBilling})
			if err == nil {
				t.Fatal("ChangeSubscriptionPrice succeeded")
			}
		})
	}
	gateway, rec := serve(t, func(_ *http.Request, _ string) (int, string) {
		return 200, `{"data":{"id":"sub","status":"active","items":[{"quantity":1,"price":{"id":"same"}}]}}`
	})
	if err := gateway.ChangeSubscriptionPrice(context.Background(), pay.SubscriptionPriceChange{SubscriptionID: "sub", CurrentPriceID: "same", TargetPriceID: "same"}); err != nil {
		t.Fatal(err)
	}
	if len(rec.methods) != 1 {
		t.Fatalf("same-price request made %d API calls, want only the lookup", len(rec.methods))
	}
	if err := gateway.ChangeSubscriptionPrice(context.Background(), pay.SubscriptionPriceChange{SubscriptionID: "sub", CurrentPriceID: "same", TargetPriceID: "next", BillingMode: "unsupported"}); err == nil {
		t.Fatal("unsupported billing mode was accepted")
	}
	for _, req := range []pay.SubscriptionPriceChange{{}, {SubscriptionID: "sub", CurrentPriceID: "old", TargetPriceID: "new"}} {
		if err := gateway.ChangeSubscriptionPrice(context.Background(), req); err == nil {
			t.Errorf("ChangeSubscriptionPrice(%+v) succeeded", req)
		}
	}
}

func TestPaddleWebhookSignatureRotationFreshnessAndPayloadParsing(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	payload := []byte(`{"event_id":"evt_1","event_type":"subscription.updated","occurred_at":"2026-12-08T11:59:00Z","data":{"id":"sub_1","customer_id":"cus_1","status":"active","custom_data":{"client_reference":"acct-3"},"items":[{"quantity":1,"price":{"id":"pri","unit_price":{"amount":"900","currency_code":"USD"},"billing_cycle":{"interval":"month","frequency":1}}}]}}`)
	header := signatureHeader(payload, "new-secret", now.Unix())
	rotated := strings.TrimSuffix(header, ";h1=")
	rotated = strings.Replace(rotated, "ts=", "h1=00;ts=", 1)
	rotated += ";h1=" + signatureValue(payload, "old-secret", now.Unix())
	if err := paddle.VerifySignature(payload, rotated, []string{"old-secret", "new-secret"}, now, time.Minute); err != nil {
		t.Fatalf("rotated signature rejected: %v", err)
	}
	event, err := paddle.New(paddle.Config{Secrets: []string{"new-secret"}, LiveMode: true, Tolerance: time.Minute}).Verify(payload, header, now)
	if err != nil {
		t.Fatal(err)
	}
	if event.ID != "evt_1" || event.Type != "subscription.updated" || event.CustomerID != "cus_1" || event.ClientReference != "acct-3" || !event.Livemode || event.Subscription == nil || event.Subscription.ID != "sub_1" {
		t.Fatalf("event = %+v", event)
	}
	if err := paddle.VerifySignature(payload, header, []string{"secret"}, now.Add(time.Minute*10), time.Second); !errors.Is(err, pay.ErrBadSignature) {
		t.Errorf("stale signature error = %v", err)
	}
	for _, tc := range []struct{ payload, header string }{
		{string(payload), ""}, {string(payload), "ts=nope;h1=bad"}, {"{}", "ts=1;h1=00"},
	} {
		if err := paddle.VerifySignature([]byte(tc.payload), tc.header, nil, now, 0); !errors.Is(err, pay.ErrBadSignature) {
			t.Errorf("invalid signature error = %v", err)
		}
	}
	for _, invalid := range []string{
		"{", `{"event_id":"e"}`, `{"event_id":"e","event_type":"x","occurred_at":"bad","data":{}}`,
	} {
		if _, err := paddle.ParseEvent([]byte(invalid), false); err == nil {
			t.Errorf("ParseEvent accepted %s", invalid)
		}
	}
	other, err := paddle.ParseEvent([]byte(`{"event_id":"e2","event_type":"payment.completed","occurred_at":"2026-12-08T00:00:00Z","data":{"customer_id":"cus","subscription_id":"sub","custom_data":{"client_reference_id":"legacy"}}}`), false)
	if err != nil || other.ClientReference != "legacy" || other.Subscription == nil || other.Subscription.ID != "sub" {
		t.Fatalf("generic event = %+v, %v", other, err)
	}
}

func TestPaddleRequestRequiresKeyAndSurfacesAPIErrors(t *testing.T) {
	if _, err := paddle.New(paddle.Config{}).Portal(context.Background(), "cus", ""); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("missing API key error = %v", err)
	}
	if _, err := paddle.New(paddle.Config{}).Portal(context.Background(), "", ""); err == nil {
		t.Fatal("Portal accepted an empty customer ID")
	}
	gateway, rec := serve(t, func(_ *http.Request, _ string) (int, string) { return 403, `{"error":"forbidden"}` })
	if _, err := gateway.Portal(context.Background(), "cus", ""); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("API error = %v", err)
	}
	if got := rec.headers[0].Get("Paddle-Version"); got != "1" {
		t.Errorf("Paddle-Version = %q", got)
	}
	if got := paddle.New(paddle.Config{LiveMode: true}).Livemode(); !got {
		t.Error("Livemode ignored configuration")
	}
	if got := paddle.New(paddle.Config{}).Name(); got != "paddle" {
		t.Errorf("Name = %q", got)
	}
}

type recorder struct {
	methods []string
	headers []*http.Header
}

func serve(t *testing.T, respond func(*http.Request, string) (int, string)) (*paddle.Gateway, *recorder) {
	t.Helper()
	rec := &recorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.methods = append(rec.methods, r.Method)
		h := r.Header.Clone()
		rec.headers = append(rec.headers, &h)
		status, body := respond(r, r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return paddle.New(paddle.Config{APIKey: "test-key", BaseURL: server.URL, Secrets: []string{"secret"}}), rec
}

func signatureHeader(payload []byte, secret string, timestamp int64) string {
	return fmt.Sprintf("ts=%d;h1=%s", timestamp, signatureValue(payload, secret, timestamp))
}

func signatureValue(payload []byte, secret string, timestamp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%d:", timestamp)
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}
