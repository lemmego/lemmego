package provider_test

import (
	"net/http"
	"testing"
)

// A connection that names no channel is the client's mistake. It used to
// answer 500, which logged a server error and read as an outage.
func TestAConnectionWithNoChannelIsABadRequest(t *testing.T) {
	server, _ := boot(t, "42")

	request, _ := http.NewRequest(http.MethodGet, server.URL+"/broadcast/sse", nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("requesting: %v", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("got status %d, want 400", response.StatusCode)
	}
}
