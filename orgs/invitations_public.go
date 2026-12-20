package orgs

import (
	"errors"
	"net/http"

	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

// invitationsGone is the text of the page for every token that cannot be used:
// unknown, revoked, accepted or expired. The four cases are not told apart.
const invitationsGone = "This invitation is no longer valid."

// invitationsRenderGone answers 404 with the page for an unusable token.
func invitationsRenderGone(response http.ResponseWriter, request *http.Request) {
	renderOrgPage(
		response, request, "Invitation unavailable", http.StatusNotFound,
		view.Paragraph(invitationsGone),
		view.Paragraph("Ask the person who invited you to send a new link."),
		view.Link("/", "Home"),
	)
}

// invitationsShow answers GET /invitations/{token}/ (S25), outside /o/. An
// anonymous visitor with a valid token gets the Join page with the links to
// log in or sign up and come back; a signed-in user gets the Accept form.
func (handlers *Handlers) invitationsShow(response http.ResponseWriter, request *http.Request) {
	token := chi.URLParam(request, "token")
	detail, err := handlers.store.InvitationByToken(request.Context(), token, handlers.invitationsNow())
	if errors.Is(err, ErrNotFound) {
		invitationsRenderGone(response, request)
		return
	}
	if err != nil {
		respondUnavailable(response, request, "invitation lookup failed", err)
		return
	}
	title := "Join " + detail.Organization.Name
	summary := view.Paragraph(
		"You have been invited to join " + detail.Organization.Name + " as " + string(detail.Invitation.Role) + ".",
	)
	path := "/invitations/" + token + "/"
	if _, signedIn := web.CurrentUser(request); !signedIn {
		renderOrgPage(response, request, title, 0,
			summary,
			view.List(
				view.Link("/accounts/login/?next="+path, "Sign in"),
				view.Link("/accounts/signup/?next="+path, "Sign up"),
			),
		)
		return
	}
	renderOrgPage(response, request, title, 0,
		summary,
		view.ActionForm(view.ActionFormData{
			Action:    path,
			CSRFToken: web.CSRFToken(request),
			Label:     "Accept invitation",
		}),
	)
}

// invitationsAccept answers POST /invitations/{token}/ (S26) for a signed-in
// user: one transaction creates the membership and marks the invitation
// accepted, then the user is sent to the organization. A token that cannot be
// used, including one a concurrent request just used, is the 404 page.
func (handlers *Handlers) invitationsAccept(response http.ResponseWriter, request *http.Request) {
	user, ok := web.CurrentUser(request)
	if !ok {
		web.WriteError(response, request, http.StatusUnauthorized, "authentication_required")
		return
	}
	organization, err := handlers.store.AcceptInvitation(
		request.Context(), chi.URLParam(request, "token"), user.ID, handlers.invitationsNow(),
	)
	if errors.Is(err, ErrNotFound) {
		invitationsRenderGone(response, request)
		return
	}
	if err != nil {
		respondUnavailable(response, request, "invitation accept failed", err)
		return
	}
	redirectOrg(response, request, "/o/"+organization.Slug+"/")
}
