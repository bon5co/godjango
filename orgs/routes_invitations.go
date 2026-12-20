package orgs

import (
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// Invitations: inviting, revoking, and the public accept pages (S22-S26).
//
// root is the project's router: the public /invitations/{token}/ pages live
// there, outside /o/. organization is the /o/{slug} sub-router, already behind
// the org middleware, where inviting and revoking need orgs.invite_member.
func (handlers *Handlers) invitationsRoutes(root, organization chi.Router) {
	inviting := organization.With(RequirePermission(InviteMember))
	inviting.Get("/invitations/", handlers.invitationsList)
	inviting.Post("/invitations/", handlers.invitationsCreate)
	inviting.Post("/invitations/{id}/revoke/", handlers.invitationsRevoke)

	root.Get("/invitations/{token}/", handlers.invitationsShow)
	root.With(web.RequireAuthentication()).Post("/invitations/{token}/", handlers.invitationsAccept)
}
