package orgs

import (
	"errors"
	"net/http"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// membersActor returns the organization and the signed-in user of a request
// that passed the org middleware, or answers 404 and reports false.
func membersActor(response http.ResponseWriter, request *http.Request) (Context, *auth.User, bool) {
	current, ok := Current(request)
	user, userOK := web.CurrentUser(request)
	if !ok || !userOK {
		respondNotFound(response, request)
		return Context{}, nil, false
	}
	return current, user, true
}

// membersChangeRole answers POST /o/{slug}/members/{user_id}/role/ (S19). The
// route's middleware has already answered 403 for a caller without
// orgs.change_member_role. Then, in this order: an unknown or non-member
// user_id is 404, an invalid role is 422, S3b (only an owner grants or removes
// owner), S3e (a personal owner's role never changes) and S3d (the last owner
// is never demoted). The checks and the write run under the organization's
// row lock (Store.ChangeMemberRole).
func (handlers *Handlers) membersChangeRole(response http.ResponseWriter, request *http.Request) {
	current, user, ok := membersActor(response, request)
	if !ok {
		return
	}
	if err := request.ParseForm(); err != nil {
		web.WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	role := Role(request.PostForm.Get("role"))
	err := handlers.store.ChangeMemberRole(
		request.Context(), current.Organization.ID, user.ID, chi.URLParam(request, "user_id"), role,
		func(facts MemberFacts) error {
			return CanChangeRole(facts.Actor.Role, facts.TargetRule(), role, facts.Owners)
		},
	)
	if err != nil {
		handlers.membersFail(response, request, err)
		return
	}
	redirectOrg(response, request, "/o/"+current.Organization.Slug+"/members/")
}

// membersRemove answers POST /o/{slug}/members/{user_id}/remove/ (S20). The
// route's middleware has already answered 403 for a caller without
// orgs.remove_member. Then an unknown or non-member user_id is 404, and the
// rules apply under the row lock: removing oneself is 403 (leaving is its own
// route), an admin removing anyone but a plain member is 403 (S3c), a personal
// owner is never removed (S3e), the last owner is never removed (S3d).
func (handlers *Handlers) membersRemove(response http.ResponseWriter, request *http.Request) {
	current, user, ok := membersActor(response, request)
	if !ok {
		return
	}
	err := handlers.store.RemoveMember(
		request.Context(), current.Organization.ID, user.ID, chi.URLParam(request, "user_id"),
		func(facts MemberFacts) error {
			return CanRemove(facts.Actor.Role, facts.SelfAction(), facts.TargetRule(), facts.Owners)
		},
	)
	if err != nil {
		handlers.membersFail(response, request, err)
		return
	}
	redirectOrg(response, request, "/o/"+current.Organization.Slug+"/members/")
}

// membersLeave answers POST /o/{slug}/leave/ (S21) for any member. A personal
// owner cannot leave (S3e) and the last owner cannot leave (S3d), decided
// under the row lock. On success the session's last-used organization is
// cleared, because the middleware has just recorded this one as the last used.
func (handlers *Handlers) membersLeave(response http.ResponseWriter, request *http.Request) {
	current, user, ok := membersActor(response, request)
	if !ok {
		return
	}
	err := handlers.store.LeaveOrganization(
		request.Context(), current.Organization.ID, user.ID,
		func(facts MemberFacts) error {
			return CanLeave(facts.TargetRule(), facts.Owners)
		},
	)
	if err != nil {
		handlers.membersFail(response, request, err)
		return
	}
	ForgetOrganization(request, current.Organization.ID)
	redirectOrg(response, request, "/orgs/")
}

// membersFail answers a failed member change: ErrNotAllowed is 403, ErrNotFound
// is 404, a rule violation re-renders the Members page with 422 and the rule's
// message, anything else is a 500 whose cause stays in the log.
func (handlers *Handlers) membersFail(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotAllowed):
		respondForbidden(response, request)
	case errors.Is(err, ErrNotFound):
		respondNotFound(response, request)
	case membersRuleViolation(err):
		handlers.membersRender(response, request, http.StatusUnprocessableEntity, err.Error())
	default:
		respondUnavailable(response, request, "member change failed", err)
	}
}

func membersRuleViolation(err error) bool {
	for _, violation := range []error{
		ErrInvalidRole, ErrLastOwner, ErrPersonalOwnerRole, ErrPersonalOwnerRemoval, ErrPersonalLeave,
	} {
		if errors.Is(err, violation) {
			return true
		}
	}
	return false
}
