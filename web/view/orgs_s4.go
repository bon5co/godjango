package view

// InvitationRoleOption is one choice of the invitation form's role select.
type InvitationRoleOption struct {
	// Value is the submitted role, owner, admin or member.
	Value string
	// Label is the text shown for it.
	Label string
}

// InvitationFormData describes the form that invites someone into an
// organization: an email address and a role.
type InvitationFormData struct {
	Action    string
	CSRFToken string
	// Email re-fills the email field after a refused submission.
	Email string
	// Role is the selected role value.
	Role string
	// Roles are the roles the signed-in user may hand out, in display order.
	Roles []InvitationRoleOption
	// EmailErrors and RoleErrors are shown under their fields.
	EmailErrors []string
	RoleErrors  []string
}

// InvitationRow is one pending invitation of an organization.
type InvitationRow struct {
	Email string
	Role  string
	// InvitedBy is the username of the inviter.
	InvitedBy string
	// Expires is the expiry date, YYYY-MM-DD.
	Expires string
	// Revoke is the one-button form that revokes the invitation.
	Revoke ActionFormData
}

// InvitationTableData is an organization's pending invitations, newest first.
type InvitationTableData struct {
	Rows []InvitationRow
}
