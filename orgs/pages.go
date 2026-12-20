package orgs

import (
	"log/slog"
	"net/http"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
)

// The page helpers every organization page is built from. They keep the
// built-in pages consistent: a full HTML page through view.Render with
// view.NoStore, an h1 equal to the title, the CSRF token on the response, 422
// when a form has errors, a 303 (or HX-Redirect and 204 for HTMX) after
// success, and web.WriteError for 401, 403 and 404.

// renderOrgPage renders a full page whose title and h1 are title. Status 0
// means 200.
func renderOrgPage(response http.ResponseWriter, request *http.Request, title string, status int, components ...templ.Component) {
	response.Header().Set("X-CSRF-Token", web.CSRFToken(request))
	err := view.Render(response, request, view.RenderOptions{
		Title:       title,
		Content:     view.Page(title, components...),
		CSRFToken:   web.CSRFToken(request),
		CachePolicy: view.NoStore,
		Status:      status,
	})
	if err != nil {
		slog.ErrorContext(request.Context(), "organization page render failed", "title", title, "error", err)
	}
}

// renderOrgForm renders a page holding one form, with status 422 when errors
// is not empty. Errors under the "" key go to the form's error summary. An
// HTMX request gets just the form, to swap in place, as the auth forms do.
func renderOrgForm(response http.ResponseWriter, request *http.Request, title string, form view.FormData, errors map[string][]string) {
	response.Header().Set("X-CSRF-Token", web.CSRFToken(request))
	form.CSRFToken = web.CSRFToken(request)
	if form.Method == "" {
		form.Method = http.MethodPost
	}
	form.ErrorSummary = errors[""]
	for index := range form.Fields {
		form.Fields[index].Errors = errors[form.Fields[index].Name]
	}
	status := http.StatusOK
	if len(errors) > 0 {
		status = http.StatusUnprocessableEntity
	}
	content := view.Page(title, view.Form(form))
	if view.IsHTMX(request) {
		content = view.Form(form)
	}
	err := view.Render(response, request, view.RenderOptions{
		Title:       title,
		Content:     content,
		CSRFToken:   web.CSRFToken(request),
		CachePolicy: view.NoStore,
		Status:      status,
	})
	if err != nil {
		slog.ErrorContext(request.Context(), "organization form render failed", "title", title, "error", err)
	}
}

// signOutForm is the Sign out button (S15a): a form posting to
// /accounts/logout/ with the CSRF token, the same logout the login page's
// session uses. The default organization home and the organization list carry
// it, so a signed-in user is never left without a way out.
func signOutForm(request *http.Request) templ.Component {
	return view.ActionForm(view.ActionFormData{
		Action:    "/accounts/logout/",
		CSRFToken: web.CSRFToken(request),
		Label:     "Sign out",
	})
}

// redirectOrg answers a successful POST: 303 for a browser form, HX-Redirect
// with 204 for an HTMX request.
func redirectOrg(response http.ResponseWriter, request *http.Request, target string) {
	if view.IsHTMX(request) {
		response.Header().Set("HX-Redirect", target)
		response.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(response, request, target, http.StatusSeeOther)
}

// respondNotFound answers 404 not_found, the same body for a missing
// organization and for one the user may not see.
func respondNotFound(response http.ResponseWriter, request *http.Request) {
	web.WriteError(response, request, http.StatusNotFound, "not_found")
}

// respondForbidden answers 403 permission_denied.
func respondForbidden(response http.ResponseWriter, request *http.Request) {
	web.WriteError(response, request, http.StatusForbidden, "permission_denied")
}

// respondUnavailable answers 500 after logging why. The cause stays in the
// log; the client learns only that the request failed.
func respondUnavailable(response http.ResponseWriter, request *http.Request, what string, err error) {
	slog.ErrorContext(
		request.Context(), what,
		"request_id", web.RequestIDFromContext(request.Context()),
		"error", err,
	)
	web.WriteError(response, request, http.StatusInternalServerError, "organization_unavailable")
}
