package orgs

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// invitationsEmailMaxLength is the longest email address an invitation takes:
// the 254 characters RFC 5321 allows a path.
const invitationsEmailMaxLength = 254

// invitationsEmailTooLong is the message for an email over the limit, worded
// like the name limit's.
const invitationsEmailTooLong = "Ensure this value has at most 254 characters."

// invitationsPage is what the invitations page is rendered from.
type invitationsPage struct {
	// status is the response status, 0 for 200.
	status int
	// link is the accept link of an invitation created by this very request.
	// It is set on that one response only; no later view has it.
	link string
	// email and role re-fill the form.
	email string
	role  Role
	// errors are field errors, by field name.
	errors map[string][]string
}

// invitationsOfferedRoles are the roles the actor may hand out, in display
// order: owner only for an owner (S3b).
func invitationsOfferedRoles(actor Role) []view.InvitationRoleOption {
	offered := []view.InvitationRoleOption{
		{Value: string(RoleMember), Label: "Member"},
		{Value: string(RoleAdmin), Label: "Admin"},
	}
	if actor == RoleOwner {
		offered = append(offered, view.InvitationRoleOption{Value: string(RoleOwner), Label: "Owner"})
	}
	return offered
}

// invitationsList answers GET /o/{slug}/invitations/ (S22).
func (handlers *Handlers) invitationsList(response http.ResponseWriter, request *http.Request) {
	handlers.invitationsRender(response, request, invitationsPage{role: RoleMember})
}

// invitationsRender renders the invitations page: the accept link of a
// just-created invitation if there is one, the form, and the pending list.
func (handlers *Handlers) invitationsRender(response http.ResponseWriter, request *http.Request, page invitationsPage) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	organization := current.Organization
	pending, err := handlers.store.PendingInvitations(request.Context(), organization.ID, handlers.invitationsNow())
	if err != nil {
		respondUnavailable(response, request, "invitation list failed", err)
		return
	}
	csrfToken := web.CSRFToken(request)
	rows := make([]view.InvitationRow, 0, len(pending))
	for _, entry := range pending {
		invitedBy := entry.InvitedByUsername
		if invitedBy == "" {
			invitedBy = "unknown"
		}
		rows = append(rows, view.InvitationRow{
			Email:     entry.Invitation.Email,
			Role:      string(entry.Invitation.Role),
			InvitedBy: invitedBy,
			Expires:   entry.Invitation.ExpiresAt.UTC().Format("2006-01-02"),
			Revoke: view.ActionFormData{
				Action:    "/o/" + organization.Slug + "/invitations/" + entry.Invitation.ID + "/revoke/",
				CSRFToken: csrfToken,
				Label:     "Revoke",
			},
		})
	}
	var components []templ.Component
	if page.link != "" {
		components = append(components, view.InvitationLink(page.link))
	}
	components = append(components,
		view.InvitationForm(view.InvitationFormData{
			Action:      "/o/" + organization.Slug + "/invitations/",
			CSRFToken:   csrfToken,
			Email:       page.email,
			Role:        string(page.role),
			Roles:       invitationsOfferedRoles(current.Membership.Role),
			EmailErrors: page.errors["email"],
			RoleErrors:  page.errors["role"],
		}),
		view.InvitationTable(view.InvitationTableData{Rows: rows}),
		view.Link("/o/"+organization.Slug+"/", "Back to "+organization.Name),
	)
	renderOrgPage(response, request, "Invitations", page.status, components...)
}

// invitationsNow is the handlers' clock in UTC.
func (handlers *Handlers) invitationsNow() time.Time { return handlers.now().UTC() }

// invitationsCreate answers POST /o/{slug}/invitations/ (S23): it validates the
// form, creates the invitation, hands its link to SendInvitation, and renders
// the invitations page with 201 and the link, once.
func (handlers *Handlers) invitationsCreate(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	user, ok := web.CurrentUser(request)
	if !ok {
		web.WriteError(response, request, http.StatusUnauthorized, "authentication_required")
		return
	}
	if err := request.ParseForm(); err != nil {
		web.WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	form := web.NewForm(request.PostForm)
	email := strings.TrimSpace(form.Value("email"))
	role := RoleMember
	if submitted := strings.TrimSpace(form.Value("role")); submitted != "" {
		parsed, valid := ParseRole(submitted)
		if !valid {
			form.AddError("role", ErrInvalidRole.Error())
		}
		role = parsed
	}
	// Who may hand out which role is decided before the rest of the form is
	// judged: a non-owner asking for owner is refused whatever else is wrong.
	if role.Valid() {
		if err := CanInviteWithRole(current.Membership.Role, role); err != nil {
			respondForbidden(response, request)
			return
		}
	} else {
		role = RoleMember
	}
	form.Required("email")
	form.Email("email")
	if utf8.RuneCountInString(email) > invitationsEmailMaxLength {
		form.AddError("email", invitationsEmailTooLong)
	}
	if !form.Valid() {
		handlers.invitationsRender(response, request, invitationsPage{
			status: http.StatusUnprocessableEntity,
			email:  email,
			role:   role,
			errors: form.Errors(),
		})
		return
	}

	organization := current.Organization
	invitation, token, err := handlers.store.CreateInvitation(request.Context(), NewInvitation{
		OrganizationID: organization.ID,
		Email:          email,
		Role:           role,
		InvitedByID:    user.ID,
		Now:            handlers.invitationsNow(),
	})
	if errors.Is(err, ErrNotFound) {
		respondNotFound(response, request)
		return
	}
	if err != nil {
		respondUnavailable(response, request, "invitation create failed", err)
		return
	}

	link := "/invitations/" + token + "/"
	if err := handlers.sendInvitation(request.Context(), InvitationMessage{
		Organization: organization,
		Email:        invitation.Email,
		Role:         invitation.Role,
		InvitedBy:    user,
		URL:          link,
	}); err != nil {
		// The invitation exists and its link is shown below, so a delivery
		// failure is logged and does not fail the request. The sender's error
		// may quote the link it was given; the token never reaches the log.
		slog.ErrorContext(
			request.Context(), "invitation delivery failed",
			"request_id", web.RequestIDFromContext(request.Context()),
			"organization", organization.Slug,
			"invitation", invitation.ID,
			"error", strings.ReplaceAll(err.Error(), token, "[redacted]"),
		)
	}
	handlers.invitationsRender(response, request, invitationsPage{
		status: http.StatusCreated,
		link:   link,
		role:   RoleMember,
	})
}

// invitationsRevoke answers POST /o/{slug}/invitations/{id}/revoke/ (S24). An
// id that is not a pending invitation of this organization is a 404.
func (handlers *Handlers) invitationsRevoke(response http.ResponseWriter, request *http.Request) {
	current, ok := Current(request)
	if !ok {
		respondNotFound(response, request)
		return
	}
	err := handlers.store.RevokeInvitation(
		request.Context(), current.Organization.ID, chi.URLParam(request, "id"), handlers.invitationsNow(),
	)
	if errors.Is(err, ErrNotFound) {
		respondNotFound(response, request)
		return
	}
	if err != nil {
		respondUnavailable(response, request, "invitation revoke failed", err)
		return
	}
	redirectOrg(response, request, "/o/"+current.Organization.Slug+"/invitations/")
}
