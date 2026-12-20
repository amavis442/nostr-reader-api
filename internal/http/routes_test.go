package http

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi"
)

// TestRoutesRegistersClientEndpoints checks that every endpoint the Svelte
// client calls is registered on the router with the expected method.
func TestRoutesRegistersClientEndpoints(t *testing.T) {
	router := routes(&Controller{}, "8080", &ServerConfig{})

	registered := map[string]bool{}
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		registered[method+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walking routes: %v", err)
	}

	want := []string{
		"GET /api/getbookmarked",
		"GET /api/sync",
	}
	for _, route := range want {
		if !registered[route] {
			t.Errorf("route %q is not registered", route)
		}
	}
}
