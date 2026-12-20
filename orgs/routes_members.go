package orgs

import (
	"net/http"

	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// Members: the member list, role changes, removal, leaving. This file is owned
// by the members slice (S18-S21); the foundation registers one real route so
// the file is wired behind the middleware.
//
// root is the project's router (routes outside /o/); organization is the
// /o/{slug} sub-router, already behind the org middleware.
func (handlers *Handlers) membersRoutes(root, organization chi.Router) {
	_ = root
	organization.With(RequirePermission(ViewMember)).Get("/members/", handlers.membersList)
}

// membersList is a placeholder for the member list (S18).
func (handlers *Handlers) membersList(response http.ResponseWriter, request *http.Request) {
	renderOrgPage(response, request, "Members", 0, view.Paragraph("The organization's members will be listed here."))
}
