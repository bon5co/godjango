package web

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
)

// siteRoutes names the embedded field: chi.Routes has a method of its own name.
type siteRoutes = chi.Routes

// siteCountedRoutes counts how often the routes of a router are listed.
type siteCountedRoutes struct {
	siteRoutes
	listed *atomic.Int32
}

func (routes siteCountedRoutes) Routes() []chi.Route {
	routes.listed.Add(1)
	return routes.siteRoutes.Routes()
}

func TestHeadRoutesAreReadOnceAtTheFirstHeadRequest(t *testing.T) {
	router := chi.NewRouter()
	var listed atomic.Int32
	router.Use(headAsGet(siteCountedRoutes{router, &listed}))
	// Registered after the middleware, as the routes of apps are.
	router.Get("/page", func(http.ResponseWriter, *http.Request) {})
	mounted := chi.NewRouter()
	mounted.Get("/", func(http.ResponseWriter, *http.Request) {})
	mounted.Head("/own", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusAccepted)
	})
	router.Mount("/below", mounted)

	serve := func(method, path string) int {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, nil))
		return response.Code
	}
	serve(http.MethodGet, "/page")
	if got := listed.Load(); got != 0 {
		t.Fatalf("routes listed %d times before a HEAD request", got)
	}
	var requests sync.WaitGroup
	for range 20 {
		requests.Go(func() {
			for path, want := range map[string]int{
				"/page": http.StatusOK, "/below/": http.StatusOK, "/below/own": http.StatusAccepted,
			} {
				if got := serve(http.MethodHead, path); got != want {
					t.Errorf("HEAD %s = %d, want %d", path, got, want)
				}
			}
		})
	}
	requests.Wait()
	if got := listed.Load(); got != 1 {
		t.Errorf("routes listed %d times for 60 HEAD requests, want once", got)
	}
}
