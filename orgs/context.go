package orgs

import (
	"context"
	"net/http"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/web"
)

// Context is what a request inside /o/{slug}/ is about: the organization the
// URL names and the signed-in user's membership in it.
type Context struct {
	Organization Organization
	Membership   Membership
}

type currentContextKey struct{}

type currentValue struct {
	Context
	roles RolePermissions
}

func withCurrent(request *http.Request, current Context, roles RolePermissions) *http.Request {
	value := &currentValue{Context: current, roles: roles}
	return request.WithContext(context.WithValue(request.Context(), currentContextKey{}, value))
}

func currentFrom(request *http.Request) (*currentValue, bool) {
	if request == nil {
		return nil, false
	}
	value, ok := request.Context().Value(currentContextKey{}).(*currentValue)
	return value, ok && value != nil
}

// Current returns the organization and membership the org middleware put on
// the request. Outside /o/{slug}/ it reports false.
func Current(request *http.Request) (Context, bool) {
	value, ok := currentFrom(request)
	if !ok {
		return Context{}, false
	}
	return value.Context, true
}

// HasPermission reports whether the request carries a membership whose role
// holds the permission: the built-in table plus the project's declared
// permissions, cumulative by role. It is false for every permission when there
// is no membership, including for a superuser: is_superuser, is_staff and
// global permissions grant nothing inside an organization.
func HasPermission(request *http.Request, permission auth.Permission) bool {
	value, ok := currentFrom(request)
	if !ok {
		return false
	}
	return Allowed(value.Membership.Role, permission, value.roles)
}

// RequirePermission is middleware for routes inside /o/{slug}/. A request
// without a membership is answered 404 not_found, so it cannot tell an
// organization from a missing one; a member without the permission is answered
// 403 permission_denied.
func RequirePermission(permission auth.Permission) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if _, ok := currentFrom(request); !ok {
				web.WriteError(response, request, http.StatusNotFound, "not_found")
				return
			}
			if !HasPermission(request, permission) {
				web.WriteError(response, request, http.StatusForbidden, "permission_denied")
				return
			}
			next.ServeHTTP(response, request)
		})
	}
}

// SessionLastOrganizationKey is the session key holding the id of the
// organization the user last opened.
const SessionLastOrganizationKey = "orgs_last_organization_id"

// LastOrganizationID returns the id of the organization the user last opened,
// as recorded in the session.
func LastOrganizationID(request *http.Request) (string, bool) {
	session := web.SessionFromRequest(request)
	if session == nil {
		return "", false
	}
	id, ok := session.Get(SessionLastOrganizationKey)
	return id, ok && id != ""
}

// RememberOrganization records the organization as the user's last-used one.
// It writes only when the value changes, so browsing inside one organization
// does not rewrite the session row on every request.
func RememberOrganization(request *http.Request, organizationID string) {
	session := web.SessionFromRequest(request)
	if session == nil {
		return
	}
	if current, ok := session.Get(SessionLastOrganizationKey); ok && current == organizationID {
		return
	}
	session.Put(SessionLastOrganizationKey, organizationID)
}

// ForgetOrganization clears the last-used organization when it is the given
// one, for use after a user leaves it or it is deleted.
func ForgetOrganization(request *http.Request, organizationID string) {
	session := web.SessionFromRequest(request)
	if session == nil {
		return
	}
	if current, ok := session.Get(SessionLastOrganizationKey); ok && current == organizationID {
		session.Delete(SessionLastOrganizationKey)
	}
}
