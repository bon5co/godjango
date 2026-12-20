package orgs

import (
	"net/http"

	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// Organization lifecycle: the list, creating, renaming, deleting. This file
// is owned by the lifecycle slice (S13-S17); the foundation registers one real
// route so the file is wired behind the middleware.
//
// root is the project's router (routes outside /o/); organization is the
// /o/{slug} sub-router, already behind the org middleware.
func (handlers *Handlers) lifecycleRoutes(root, organization chi.Router) {
	_ = organization
	root.With(web.RequireAuthentication()).Get("/orgs/", handlers.lifecycleList)
}

// lifecycleList is a placeholder for the organization list (S13).
func (handlers *Handlers) lifecycleList(response http.ResponseWriter, request *http.Request) {
	renderOrgPage(response, request, "Organizations", 0, view.Paragraph("Your organizations will be listed here."))
}
