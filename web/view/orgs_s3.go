package view

import "github.com/a-h/templ"

// MemberTableData describes the member table of an organization's Members
// page.
type MemberTableData struct {
	Rows []MemberRow
}

// MemberRow is one member of a MemberTable. TestID is the row's data-testid.
// Role is shown as text; Actions are the controls the viewer may use on this
// member (each its own form), rendered in the last column and left empty when
// the viewer may do nothing to this member.
type MemberRow struct {
	TestID   string
	Username string
	Email    string
	Role     string
	Joined   string
	Actions  []templ.Component
}

// MemberRoleFormData describes a one-select POST form that changes a member's
// role. It carries the CSRF token and posts like a plain browser form, so the
// server's 303 redirect (or HX-Redirect for HTMX) lands the user on the next
// page.
type MemberRoleFormData struct {
	Action    string
	CSRFToken string
	// Field is the select's name.
	Field string
	// Label names the select for assistive technology, for example
	// "Role of alice".
	Label string
	// Options are the roles the viewer may choose, in order.
	Options []MemberRoleOption
	// SubmitLabel is the button text.
	SubmitLabel string
}

// MemberRoleOption is one choice of a MemberRoleForm.
type MemberRoleOption struct {
	Value    string
	Label    string
	Selected bool
}
