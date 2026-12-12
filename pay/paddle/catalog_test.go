package paddle_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"lemmego.org/pay/paddle"
)

func TestProductReadsACatalogProduct(t *testing.T) {
	gateway, _ := serve(t, func(_ *http.Request, path string) (int, string) {
		if path != "/products/pro_01" {
			t.Errorf("path = %q", path)
		}
		return 200, `{"data":{"id":"pro_01","name":"Growth","description":"For growing teams","status":"active"}}`
	})
	product, err := gateway.Product(context.Background(), "pro_01")
	if err != nil {
		t.Fatal(err)
	}
	want := &paddle.CatalogProduct{ID: "pro_01", Name: "Growth", Description: "For growing teams", Status: "active"}
	if !reflect.DeepEqual(product, want) {
		t.Fatalf("product = %+v, want %+v", product, want)
	}
}

// Paddle sends a product without a description as null.
func TestProductWithANullDescription(t *testing.T) {
	gateway, _ := serve(t, func(*http.Request, string) (int, string) {
		return 200, `{"data":{"id":"pro_02","name":"Starter","description":null,"status":"active"}}`
	})
	product, err := gateway.Product(context.Background(), "pro_02")
	if err != nil || product.Description != "" || product.Name != "Starter" {
		t.Fatalf("product = %+v, %v", product, err)
	}
}

// ProductPrices follows Paddle's pagination to the end, and reads a one-time
// price as having no interval.
func TestProductPricesFollowsEveryPage(t *testing.T) {
	var requests []string
	gateway, _ := serve(t, func(r *http.Request, path string) (int, string) {
		requests = append(requests, path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("after") == "" {
			if r.URL.Query().Get("product_id") != "pro_01" {
				t.Errorf("first page asked for product %q", r.URL.Query().Get("product_id"))
			}
			next := fmt.Sprintf("http://%s/prices?product_id=pro_01&after=pri_month", r.Host)
			return 200, `{"data":[{"id":"pri_month","name":"Monthly","description":"Growth monthly","status":"active",
				"unit_price":{"amount":"2900","currency_code":"USD"},"billing_cycle":{"interval":"month","frequency":1}}],
				"meta":{"pagination":{"next":"` + next + `","has_more":true}}}`
		}
		return 200, `{"data":[{"id":"pri_life","name":null,"description":"Lifetime","status":"archived",
			"unit_price":{"amount":"29900","currency_code":"EUR"},"billing_cycle":null}],
			"meta":{"pagination":{"next":"ignored","has_more":false}}}`
	})

	prices, err := gateway.ProductPrices(context.Background(), "pro_01")
	if err != nil {
		t.Fatal(err)
	}
	want := []paddle.CatalogPrice{
		{ID: "pri_month", Name: "Monthly", Description: "Growth monthly", Interval: "month", Amount: 2900, Currency: "usd", Status: "active"},
		{ID: "pri_life", Description: "Lifetime", Amount: 29900, Currency: "eur", Status: "archived"},
	}
	if !reflect.DeepEqual(prices, want) {
		t.Fatalf("prices = %+v\nwant     %+v", prices, want)
	}
	if len(requests) != 2 || !strings.Contains(requests[1], "after=pri_month") {
		t.Fatalf("requests = %v, want the first page and the one it pointed to", requests)
	}
}

func TestProductPricesRefusesABadAmount(t *testing.T) {
	gateway, _ := serve(t, func(*http.Request, string) (int, string) {
		return 200, `{"data":[{"id":"pri_bad","unit_price":{"amount":"lots","currency_code":"USD"}}],"meta":{"pagination":{"has_more":false}}}`
	})
	if _, err := gateway.ProductPrices(context.Background(), "pro_01"); err == nil {
		t.Fatal("ProductPrices accepted a nonnumeric amount")
	}
}

func TestCatalogCallsRequireAnID(t *testing.T) {
	gateway := paddle.New(paddle.Config{APIKey: "k"})
	if _, err := gateway.Product(context.Background(), ""); err == nil {
		t.Error("Product accepted an empty id")
	}
	if _, err := gateway.ProductPrices(context.Background(), ""); err == nil {
		t.Error("ProductPrices accepted an empty id")
	}
}

func TestCatalogCallsSurfaceAPIErrors(t *testing.T) {
	gateway, _ := serve(t, func(*http.Request, string) (int, string) {
		return 404, `{"error":{"type":"request_error","code":"not_found","detail":"Entity pro_x not found"}}`
	})
	if _, err := gateway.Product(context.Background(), "pro_x"); err == nil {
		t.Error("Product swallowed a 404")
	}
	if _, err := gateway.ProductPrices(context.Background(), "pro_x"); err == nil {
		t.Error("ProductPrices swallowed a 404")
	}
}
