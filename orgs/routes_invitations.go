package orgs

import (
	"net/http"

	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// Invitations: inviting, revoking, and the public accept pages. This file is
// owned by the invitations slice (S22-S26); the foundation registers one real
// route so the file is wired behind the middleware.
//
// root is the project's router (the public /invitations/{token}/ pages go
// there); organization is the /o/{slug} sub-router, already behind the org
// middleware.
func (handlers *Handlers) invitationsRoutes(root, organization chi.Router) {
	_ = root
	organization.With(RequirePermission(InviteMember)).Get("/invitations/", handlers.invitationsList)
}

// invitationsList is a placeholder for the invitations page (S22).
func (handlers *Handlers) invitationsList(response http.ResponseWriter, request *http.Request) {
	renderOrgPage(response, request, "Invitations", 0, view.Paragraph("Pending invitations will be listed here."))
}
