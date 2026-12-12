package paddle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CatalogProduct is a Paddle catalog product.
type CatalogProduct struct {
	ID          string
	Name        string
	Description string
	Status      string
}

// CatalogPrice is one of a product's prices. Interval is "month", "year" and
// so on, or empty for a one-time price; Amount is in the currency's minor
// units, as Paddle returns it.
type CatalogPrice struct {
	ID          string
	Name        string
	Description string
	Interval    string
	Amount      int64
	Currency    string
	Status      string
}

// Product reads a catalog product.
func (g *Gateway) Product(ctx context.Context, id string) (*CatalogProduct, error) {
	if id == "" {
		return nil, errors.New("paddle: no product id")
	}
	var out struct {
		Data struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Description *string `json:"description"`
			Status      string  `json:"status"`
		} `json:"data"`
	}
	if err := g.request(ctx, http.MethodGet, "/products/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	product := &CatalogProduct{ID: out.Data.ID, Name: out.Data.Name, Status: out.Data.Status}
	if out.Data.Description != nil {
		product.Description = *out.Data.Description
	}
	return product, nil
}

type catalogPricePage struct {
	Data []struct {
		price
		Name        *string `json:"name"`
		Description string  `json:"description"`
		Status      string  `json:"status"`
	} `json:"data"`
	Meta struct {
		Pagination struct {
			Next    string `json:"next"`
			HasMore bool   `json:"has_more"`
		} `json:"pagination"`
	} `json:"meta"`
}

// ProductPrices lists every price of a product, following Paddle's pages.
func (g *Gateway) ProductPrices(ctx context.Context, productID string) ([]CatalogPrice, error) {
	if productID == "" {
		return nil, errors.New("paddle: no product id")
	}
	path := "/prices?product_id=" + url.QueryEscape(productID) + "&per_page=200"
	var prices []CatalogPrice
	for page := 0; path != "" && page < 50; page++ {
		var out catalogPricePage
		if err := g.request(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		for _, item := range out.Data {
			converted, err := catalogPrice(item.price, item.Name, item.Description, item.Status)
			if err != nil {
				return nil, err
			}
			prices = append(prices, converted)
		}
		path = ""
		if out.Meta.Pagination.HasMore && out.Meta.Pagination.Next != "" {
			path = strings.TrimPrefix(out.Meta.Pagination.Next, g.base)
		}
	}
	return prices, nil
}

func catalogPrice(p price, name *string, description, status string) (CatalogPrice, error) {
	amount, err := strconv.ParseInt(p.UnitPrice.Amount, 10, 64)
	if err != nil {
		return CatalogPrice{}, fmt.Errorf("paddle: price %q has an invalid unit amount", p.ID)
	}
	converted := CatalogPrice{ID: p.ID, Description: description, Amount: amount,
		Currency: strings.ToLower(p.UnitPrice.CurrencyCode), Status: status}
	if name != nil {
		converted.Name = *name
	}
	if p.BillingCycle != nil {
		converted.Interval = p.BillingCycle.Interval
	}
	return converted, nil
}
