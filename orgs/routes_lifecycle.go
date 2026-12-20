package orgs

import (
	"errors"
	"net/http"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// Organization lifecycle: the list (S13), creating (S14, S4b), renaming (S16)
// and deleting (S17).
//
// root is the project's router (routes outside /o/); organization is the
// /o/{slug} sub-router, already behind the org middleware.
func (handlers *Handlers) lifecycleRoutes(root, organization chi.Router) {
	signedIn := root.With(web.RequireAuthentication())
	signedIn.Get("/orgs/", handlers.lifecycleList)
	signedIn.Get("/orgs/new/", handlers.lifecycleNewForm)
	signedIn.Post("/orgs/new/", handlers.lifecycleCreate)

	organization.With(RequirePermission(ChangeOrganization)).Get("/settings/", handlers.lifecycleSettings)
	organization.With(RequirePermission(ChangeOrganization)).Post("/settings/", handlers.lifecycleRename)
	organization.With(RequirePermission(DeleteOrganization)).Post("/delete/", handlers.lifecycleDelete)
}

// lifecycleList answers GET /orgs/ (S13): one link per membership, ordered by
// organization name then slug, each followed by the role, and New organization.
func (handlers *Handlers) lifecycleList(response http.ResponseWriter, request *http.Request) {
	user, ok := web.CurrentUser(request)
	if !ok {
		web.WriteError(response, request, http.StatusUnauthorized, "authentication_required")
		return
	}
	memberships, err := handlers.store.UserMemberships(request.Context(), user.ID)
	if err != nil {
		respondUnavailable(response, request, "organization list failed", err)
		return
	}
	items := make([]templ.Component, 0, len(memberships))
	for _, membership := range memberships {
		items = append(items, view.LinkWithNote(
			"/o/"+membership.Organization.Slug+"/", membership.Organization.Name, string(membership.Role),
		))
	}
	components := make([]templ.Component, 0, 2)
	if len(items) > 0 {
		components = append(components, view.List(items...))
	}
	components = append(components, view.Link("/orgs/new/", "New organization"), signOutForm(request))
	renderOrgPage(response, request, "Organizations", 0, components...)
}

// lifecycleNewForm answers GET /orgs/new/ (S14).
func (handlers *Handlers) lifecycleNewForm(response http.ResponseWriter, request *http.Request) {
	lifecycleRenderNew(response, request, "", "", nil)
}

// lifecycleCreate answers POST /orgs/new/ (S14, S4b): the name is required,
// trimmed and at most 100 characters; a given slug must be valid and free; the
// organization and the creator's owner membership are written in one
// transaction.
func (handlers *Handlers) lifecycleCreate(response http.ResponseWriter, request *http.Request) {
	user, ok := web.CurrentUser(request)
	if !ok {
		web.WriteError(response, request, http.StatusUnauthorized, "authentication_required")
		return
	}
	if err := request.ParseForm(); err != nil {
		web.WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	name, nameErrors := CleanName(request.PostForm.Get("name"))
	slug := lifecycleCleanSlug(request.PostForm.Get("slug"))
	errs := map[string][]string{}
	if len(nameErrors) > 0 {
		errs["name"] = nameErrors
	}
	if slug != "" {
		switch {
		case !ValidSlug(slug):
			errs["slug"] = []string{SlugInvalidMessage}
		default:
			taken, err := handlers.store.SlugTaken(request.Context(), slug)
			if err != nil {
				respondUnavailable(response, request, "slug lookup failed", err)
				return
			}
			if taken {
				errs["slug"] = []string{SlugTakenMessage}
			}
		}
	}
	if len(errs) > 0 {
		lifecycleRenderNew(response, request, name, slug, errs)
		return
	}
	created, err := handlers.store.CreateOrganization(request.Context(), NewOrganization{
		Name: name, Slug: slug, OwnerID: user.ID,
	})
	switch {
	case err == nil:
		redirectOrg(response, request, "/o/"+created.Slug+"/")
	case errors.Is(err, ErrInvalidSlug):
		lifecycleRenderNew(response, request, name, slug, map[string][]string{"slug": {SlugInvalidMessage}})
	case errors.Is(err, ErrSlugTaken):
		// Lost a race for the slug between the check above and the insert.
		lifecycleRenderNew(response, request, name, slug, map[string][]string{"slug": {SlugTakenMessage}})
	default:
		respondUnavailable(response, request, "organization create failed", err)
	}
}

// lifecycleSettings answers GET /o/{slug}/settings/ (S16).
func (handlers *Handlers) lifecycleSettings(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	lifecycleRenderSettings(response, request, current, lifecycleSettingsState{name: current.Organization.Name})
}

// lifecycleRename answers POST /o/{slug}/settings/ (S16): the same name rules
// as creating, then back to the settings page. The slug never changes.
func (handlers *Handlers) lifecycleRename(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	if err := request.ParseForm(); err != nil {
		web.WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	name, nameErrors := CleanName(request.PostForm.Get("name"))
	if len(nameErrors) > 0 {
		lifecycleRenderSettings(response, request, current, lifecycleSettingsState{
			name: name, renameErrors: map[string][]string{"name": nameErrors},
		})
		return
	}
	err := handlers.store.RenameOrganization(request.Context(), current.Organization.ID, name)
	switch {
	case err == nil:
		redirectOrg(response, request, "/o/"+current.Organization.Slug+"/settings/")
	case errors.Is(err, ErrNotFound):
		respondNotFound(response, request)
	default:
		respondUnavailable(response, request, "organization rename failed", err)
	}
}

// lifecycleDelete answers POST /o/{slug}/delete/ (S17). The permission gate
// has already answered 403; a personal organization is refused before the
// confirmation is looked at, because no confirmation could make it valid.
func (handlers *Handlers) lifecycleDelete(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	if err := request.ParseForm(); err != nil {
		web.WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	organization := current.Organization
	state := lifecycleSettingsState{name: organization.Name}
	switch err := CanDelete(current.Membership.Role, organization.IsPersonal()); {
	case errors.Is(err, ErrNotAllowed):
		respondForbidden(response, request)
		return
	case err != nil:
		state.notice = err.Error()
		lifecycleRenderSettings(response, request, current, state)
		return
	}
	if request.PostForm.Get("confirm") != organization.Slug {
		state.deleteErrors = map[string][]string{"confirm": {lifecycleConfirmMessage}}
		lifecycleRenderSettings(response, request, current, state)
		return
	}
	err := handlers.store.DeleteOrganization(request.Context(), organization.ID)
	switch {
	case err == nil:
		ForgetOrganization(request, organization.ID)
		redirectOrg(response, request, "/orgs/")
	case errors.Is(err, ErrNotFound):
		respondNotFound(response, request)
	case errors.Is(err, ErrPersonalDelete):
		state.notice = err.Error()
		lifecycleRenderSettings(response, request, current, state)
	default:
		respondUnavailable(response, request, "organization delete failed", err)
	}
}
