package orgs

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// InvitationMessage is what Config.SendInvitation receives when an invitation
// is created. URL is the path the invited person opens, /invitations/{token}/;
// prefix it with the site's public origin to put it in an email.
type InvitationMessage struct {
	Organization Organization
	Email        string
	Role         Role
	InvitedBy    *auth.User
	URL          string
}

// Config is everything the built-in organization pages need.
type Config struct {
	// Store is required.
	Store *Store
	// Roles are the project's application permissions per role. They are
	// validated when the handlers are built.
	Roles RolePermissions
	// SendInvitation delivers an invitation. It is required: the generated
	// project logs the link; plug real delivery in there. An error is logged
	// and does not fail the request.
	SendInvitation func(context.Context, InvitationMessage) error
	// Home optionally replaces the organization home page (GET /o/{slug}/).
	// The replacement still runs behind the org middleware, so it can call
	// Current.
	Home http.Handler
	// Now is the clock, for tests of expiry. Nil means time.Now in UTC.
	Now func() time.Time
}

// Handlers serves the organization pages and API.
type Handlers struct {
	store          *Store
	roles          RolePermissions
	sendInvitation func(context.Context, InvitationMessage) error
	home           http.Handler
	now            func() time.Time
}

// NewHandlers validates the configuration. A bad role entry, a missing store
// or a missing invitation sender is an error here, so the server refuses to
// start rather than failing a request later.
func NewHandlers(config Config) (*Handlers, error) {
	switch {
	case config.Store == nil:
		return nil, errors.New("godjango orgs: store is required")
	case config.SendInvitation == nil:
		return nil, errors.New("godjango orgs: invitation sender is required")
	}
	if err := ValidateRoles(config.Roles); err != nil {
		return nil, errors.New("godjango orgs: invalid OrganizationRoles(): " + err.Error())
	}
	now := config.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Handlers{
		store:          config.Store,
		roles:          config.Roles,
		sendInvitation: config.SendInvitation,
		home:           config.Home,
		now:            now,
	}, nil
}

// RouteProvider is implemented by an app that has organization-scoped routes.
// Its routes are mounted inside the /o/{slug} sub-router, after the org
// middleware: a route registered as /books/ answers at /o/{slug}/books/ and
// never at /books/.
type RouteProvider interface {
	OrgRoutes(chi.Router, web.RuntimeServices)
}

// Routes registers every organization route on the project's router: the root
// redirect (S12), the organization list and lifecycle pages, the public
// invitation pages, and the /o/{slug} sub-router with the org middleware, the
// org home page, the members and invitations pages, and the OrgRoutes of every
// app of the project that implements RouteProvider. Call it once, after
// web.NewRouter and before serving.
func (handlers *Handlers) Routes(router chi.Router, configured *project.Project, services web.RuntimeServices) {
	router.Get("/", handlers.root)

	organization := chi.NewRouter()
	organization.Use(handlers.Middleware())
	if handlers.home != nil {
		organization.Method(http.MethodGet, "/", handlers.home)
	} else {
		organization.Get("/", handlers.organizationHome)
	}
	handlers.lifecycleRoutes(router, organization)
	handlers.membersRoutes(router, organization)
	handlers.invitationsRoutes(router, organization)
	if configured != nil {
		for _, app := range configured.Apps() {
			if provider, ok := app.(RouteProvider); ok {
				provider.OrgRoutes(organization, services)
			}
		}
	}
	// RULING(Handler 2026-12-20): the current organization is resolved from the URL, /o/{slug}/...
	router.Mount("/o/{slug}", organization)
}

// Middleware resolves the organization from /o/{slug}/ for every request that
// reaches the sub-router (S5), in this order: no signed-in user is 401
// authentication_required; an unknown slug is 404 not_found; a user without a
// membership is the identical 404; otherwise the organization and membership
// go on the request context (Current), the organization becomes the session's
// last-used one, and the next handler runs. Membership is read from the
// database on every request, so a removed member's next request is a 404 and a
// demoted member's next request has the new role.
func (handlers *Handlers) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			user, ok := web.CurrentUser(request)
			if !ok {
				web.WriteError(response, request, http.StatusUnauthorized, "authentication_required")
				return
			}
			slug := chi.URLParam(request, "slug")
			if !ValidSlug(slug) {
				respondNotFound(response, request)
				return
			}
			found, err := handlers.store.OrganizationBySlug(request.Context(), slug)
			var membership *Membership
			if err == nil {
				membership, err = handlers.store.Membership(request.Context(), found.ID, user.ID)
			}
			if errors.Is(err, ErrNotFound) {
				respondNotFound(response, request)
				return
			}
			if err != nil {
				respondUnavailable(response, request, "organization lookup failed", err)
				return
			}
			RememberOrganization(request, found.ID)
			next.ServeHTTP(response, withCurrent(request, Context{
				Organization: *found,
				Membership:   *membership,
			}, handlers.roles))
		})
	}
}

// root answers GET / in a project with organizations (S12): an anonymous
// visitor goes to the login page, a signed-in user to the organization they
// last opened if they are still a member of it, otherwise to their personal
// organization.
func (handlers *Handlers) root(response http.ResponseWriter, request *http.Request) {
	user, ok := web.CurrentUser(request)
	if !ok {
		redirectOrg(response, request, "/accounts/login/")
		return
	}
	ctx := request.Context()
	if id, remembered := LastOrganizationID(request); remembered {
		found, err := handlers.store.OrganizationByID(ctx, id)
		if err == nil {
			_, err = handlers.store.Membership(ctx, found.ID, user.ID)
		}
		switch {
		case err == nil:
			redirectOrg(response, request, "/o/"+found.Slug+"/")
			return
		case !errors.Is(err, ErrNotFound):
			respondUnavailable(response, request, "last organization lookup failed", err)
			return
		}
	}
	personal, err := handlers.store.PersonalOrganization(ctx, user.ID)
	switch {
	case err == nil:
		redirectOrg(response, request, "/o/"+personal.Slug+"/")
	case errors.Is(err, ErrNotFound):
		// A user created before organizations were enabled has no personal
		// organization; the list still works and offers New organization.
		redirectOrg(response, request, "/orgs/")
	default:
		respondUnavailable(response, request, "personal organization lookup failed", err)
	}
}

// organizationHome is the default GET /o/{slug}/ page (S15).
func (handlers *Handlers) organizationHome(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	organization := current.Organization
	components := []templ.Component{
		view.Paragraph("Your role: " + string(current.Membership.Role)),
	}
	if organization.IsPersonal() {
		components = append(components, view.Paragraph("This is your personal organization."))
	}
	links := []templ.Component{view.Link("/o/"+organization.Slug+"/members/", "Members")}
	if HasPermission(request, ChangeOrganization) || HasPermission(request, DeleteOrganization) {
		links = append(links, view.Link("/o/"+organization.Slug+"/settings/", "Settings"))
	}
	links = append(links, view.Link("/orgs/", "All organizations"))
	components = append(components, view.List(links...), signOutForm(request))
	renderOrgPage(response, request, organization.Name, 0, components...)
}
