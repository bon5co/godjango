package web

import (
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

type RouteProvider interface {
	Routes(chi.Router)
}

// RuntimeServices are long-lived dependencies owned by the production server.
// Apps receive them explicitly at route registration and must not close them.
type RuntimeServices struct {
	Database  *database.DB
	Users     *auth.Manager
	AuthStore *auth.BunStore
	// Login signs the user into the session of the request. The server that
	// Site runs changes the session at once and records the login when it saves
	// the session, so Login works inside database.RunInTx; when the record
	// fails, the save has failed and nobody is signed in. The time of the login
	// is that of the call: user.LastLogin holds it at once and it is what gets
	// stored, so a token made from user afterwards stays valid.
	Login func(*http.Request, *auth.User) error
}

type RuntimeRouteProvider interface {
	RoutesWithServices(chi.Router, RuntimeServices)
}

type RouterConfig struct {
	Project    *project.Project
	Middleware []Middleware
	Services   RuntimeServices
}

func NewRouter(config RouterConfig) (chi.Router, error) {
	if config.Project == nil {
		return nil, errors.New("godjango web: configured project is required")
	}
	router := chi.NewRouter()
	for _, middleware := range config.Middleware {
		if middleware == nil {
			return nil, errors.New("godjango web: middleware is nil")
		}
		router.Use(middleware)
	}
	router.Use(headAsGet(router))
	router.Handle("/static/godjango/*", view.Assets())
	for _, app := range config.Project.Apps() {
		if routes, ok := app.(RuntimeRouteProvider); ok {
			routes.RoutesWithServices(router, config.Services)
			continue
		}
		if routes, ok := app.(RouteProvider); ok {
			routes.Routes(router)
		}
	}
	return router, nil
}

// headAsGet answers HEAD wherever GET is answered, in mounted routers too: a
// HEAD request that no route registered for HEAD serves is routed as a GET. The
// request keeps its method, and net/http sends no body for it.
func headAsGet(router chi.Routes) Middleware {
	// Routes are all registered before a server serves, so what is registered
	// for HEAD is read once, at the first HEAD request.
	explicit := sync.OnceValue(func() *headRoutes { return newHeadRoutes(router) })
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			routing := chi.RouteContext(request.Context())
			if request.Method == http.MethodHead && routing != nil {
				path := routing.RoutePath
				if path == "" {
					path = request.URL.RawPath
				}
				if path == "" {
					path = request.URL.Path
				}
				if !explicit().serves(path) {
					routing.RouteMethod = http.MethodGet
				}
			}
			next.ServeHTTP(response, request)
		})
	}
}

// headRoutes is what one level of a router serves for HEAD by itself. Asking
// chi is not enough: the address a router is mounted on matches every method,
// whatever the mounted router has behind it. So each level holds its HEAD
// routes and the addresses of its mounted routers alone.
type headRoutes struct {
	level   *chi.Mux
	mounted map[string]*headRoutes
}

func newHeadRoutes(routes chi.Routes) *headRoutes {
	lookup := &headRoutes{level: chi.NewRouter(), mounted: make(map[string]*headRoutes)}
	for _, route := range routes.Routes() {
		if route.SubRoutes == nil {
			if _, ok := route.Handlers[http.MethodHead]; ok {
				lookup.level.Method(http.MethodHead, route.Pattern, http.NotFoundHandler())
			}
			continue
		}
		// A mounted router answers its address with and without the slash,
		// and everything below it.
		below := newHeadRoutes(route.SubRoutes)
		base := strings.TrimSuffix(route.Pattern, "/*")
		for _, pattern := range []string{base, base + "/", route.Pattern} {
			if pattern != "" {
				lookup.mounted[pattern] = below
				lookup.level.Method(http.MethodHead, pattern, http.NotFoundHandler())
			}
		}
	}
	return lookup
}

// serves reports whether a route registered for HEAD serves path.
func (lookup *headRoutes) serves(path string) bool {
	matched := chi.NewRouteContext()
	pattern := lookup.level.Find(matched, http.MethodHead, path)
	if below, ok := lookup.mounted[pattern]; ok {
		return below.serves("/" + matched.URLParam("*"))
	}
	return pattern != ""
}

func RequirePermission(permission auth.Permission) func(http.Handler) http.Handler {
	permissions := auth.ModelBackend{RegisteredPermissions: []auth.Permission{permission}}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			user, authenticated := CurrentUser(request)
			if !authenticated {
				WriteError(response, request, http.StatusUnauthorized, "authentication_required")
				return
			}
			if !permissions.HasPermission(user, permission) {
				WriteError(response, request, http.StatusForbidden, "permission_denied")
				return
			}
			next.ServeHTTP(response, request)
		})
	}
}
