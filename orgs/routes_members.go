package orgs

import (
	"github.com/go-chi/chi/v5"
)

// Members: the member list, role changes, removal, leaving (S18-S21), and the
// role rules S3b-S3e on every write. The handlers are in members_list.go and
// members_actions.go; the locked writes are in store_members.go.
//
// root is the project's router (routes outside /o/); organization is the
// /o/{slug} sub-router, already behind the org middleware.
func (handlers *Handlers) membersRoutes(root, organization chi.Router) {
	_ = root
	organization.With(RequirePermission(ViewMember)).Get("/members/", handlers.membersList)
	organization.With(RequirePermission(ChangeMemberRole)).Post("/members/{user_id}/role/", handlers.membersChangeRole)
	organization.With(RequirePermission(RemoveMember)).Post("/members/{user_id}/remove/", handlers.membersRemove)
	// Leaving needs no permission beyond being a member, which the org
	// middleware has already checked.
	organization.Post("/leave/", handlers.membersLeave)
}
