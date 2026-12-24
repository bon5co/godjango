package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

type siteHeadSettings struct{}

func (siteHeadSettings) Validate() error { return nil }

// siteNamed answers with the name of the route that served the request.
func siteNamed(name string) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("X-Route", name)
		response.Header().Set("X-Method", request.Method)
		response.Header().Set("X-Parameters", chi.URLParam(request, "slug")+" "+chi.URLParam(request, "item"))
		response.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(response, "body of "+name)
	}
}

func siteHeadRouter(t *testing.T) chi.Router {
	t.Helper()
	configured, err := project.New(siteHeadSettings{})
	if err != nil {
		t.Fatal(err)
	}
	router, err := web.NewRouter(web.RouterConfig{Project: configured})
	if err != nil {
		t.Fatal(err)
	}
	router.Get("/", siteNamed("root"))
	router.Get("/page", siteNamed("page"))
	router.Get("/items/{item:[0-9]+}", siteNamed("item"))
	router.Get("/own", siteNamed("own-get"))
	router.Head("/own", siteNamed("own-head"))
	router.Get("/files/{item}", siteNamed("file-get"))
	router.Head("/files/special", siteNamed("special-head"))
	router.Head("/only-head", siteNamed("only-head"))
	router.Post("/only-post", siteNamed("only-post"))
	router.Handle("/any", siteNamed("any"))
	router.Group(func(group chi.Router) {
		group.Use(func(next http.Handler) http.Handler { return next })
		group.Get("/grouped", siteNamed("grouped"))
	})

	organization := chi.NewRouter()
	organization.Get("/", siteNamed("organization"))
	organization.Get("/members/", siteNamed("members"))
	organization.Get("/own", siteNamed("organization-own-get"))
	organization.Head("/own", siteNamed("organization-own-head"))
	nested := chi.NewRouter()
	nested.Get("/", siteNamed("nested"))
	nested.Get("/{item}", siteNamed("nested-item"))
	organization.Mount("/nested", nested)
	router.Mount("/o/{slug}", organization)

	headed := chi.NewRouter()
	headed.Get("/", siteNamed("headed-get"))
	headed.Head("/", siteNamed("headed-head"))
	router.Mount("/headed", headed)
	router.Mount("/handler", siteNamed("mounted-handler"))
	return router
}

func TestHeadHasTheStatusAndHeadersOfGet(t *testing.T) {
	server := httptest.NewServer(siteHeadRouter(t))
	defer server.Close()
	for _, path := range []string{
		"/", "/page", "/items/7", "/items/x", "/any", "/grouped", "/files/a",
		"/o/acme", "/o/acme/", "/o/acme/members/", "/o/acme/missing",
		"/o/acme/nested", "/o/acme/nested/", "/o/acme/nested/9",
		"/handler", "/handler/", "/handler/below", "/missing",
		"/static/godjango/godjango.css",
	} {
		get, getBody := siteRequest(t, server, http.MethodGet, path)
		head, headBody := siteRequest(t, server, http.MethodHead, path)
		if head.StatusCode != get.StatusCode {
			t.Errorf("HEAD %s = %d, GET = %d", path, head.StatusCode, get.StatusCode)
		}
		for _, name := range []string{"X-Route", "X-Parameters", "Content-Type", "Content-Length", "Allow"} {
			if head.Header.Get(name) != get.Header.Get(name) {
				t.Errorf("%s: %s of HEAD = %q, of GET = %q", path, name, head.Header.Get(name), get.Header.Get(name))
			}
		}
		if get.Header.Get("X-Route") != "" && head.Header.Get("X-Method") != http.MethodHead {
			t.Errorf("HEAD %s reached its handler as %q", path, head.Header.Get("X-Method"))
		}
		if headBody != "" {
			t.Errorf("HEAD %s has the body %q (GET %q)", path, headBody, getBody)
		}
	}
}

func TestARouteRegisteredForHeadKeepsItsHandler(t *testing.T) {
	server := httptest.NewServer(siteHeadRouter(t))
	defer server.Close()
	for path, route := range map[string]string{
		"/own":           "own-head",
		"/only-head":     "only-head",
		"/files/special": "special-head",
		"/o/acme/own":    "organization-own-head",
		"/headed":        "headed-head",
		"/headed/":       "headed-head",
		"/any":           "any",
	} {
		response, _ := siteRequest(t, server, http.MethodHead, path)
		if got := response.Header.Get("X-Route"); got != route {
			t.Errorf("HEAD %s was served by %q, want %q", path, got, route)
		}
	}
}

func TestHeadOfARouteWithoutGetIsRefused(t *testing.T) {
	server := httptest.NewServer(siteHeadRouter(t))
	defer server.Close()
	response, _ := siteRequest(t, server, http.MethodHead, "/only-post")
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("HEAD /only-post = %d, want 405", response.StatusCode)
	}
}

// The router also answers HEAD when another chi router holds it.
func TestHeadThroughAnOuterRouter(t *testing.T) {
	outer := chi.NewRouter()
	outer.Mount("/app", siteHeadRouter(t))
	server := httptest.NewServer(outer)
	defer server.Close()
	for path, route := range map[string]string{
		"/app/page": "page", "/app/own": "own-head", "/app/o/acme/": "organization",
	} {
		response, _ := siteRequest(t, server, http.MethodHead, path)
		if got := response.Header.Get("X-Route"); got != route {
			t.Errorf("HEAD %s = %d by %q, want %q", path, response.StatusCode, got, route)
		}
	}
}

func siteRequest(t *testing.T, server *httptest.Server, method, path string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}
