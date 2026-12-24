package orgs

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
)

// lifecycleConfirmMessage is the 422 text of a delete whose confirmation is not
// the slug (S17).
const lifecycleConfirmMessage = "Type the organization's slug to confirm."

// lifecycleCleanSlug trims what a person typed or pasted around a slug; the
// slug itself is checked as given (S4).
func lifecycleCleanSlug(raw string) string { return strings.TrimSpace(raw) }

// lifecycleApplyErrors puts form errors on the form's fields and summary.
func lifecycleApplyErrors(form *view.FormData, errs map[string][]string) {
	form.ErrorSummary = errs[""]
	for index := range form.Fields {
		form.Fields[index].Errors = errs[form.Fields[index].Name]
	}
}

// lifecycleRenderPage renders a page of components with status 422 when
// invalid, 200 otherwise. A refused form that htmx swaps in place gets only the
// form that was posted, as the auth forms do; a page asked for, over htmx too,
// is sent whole.
func lifecycleRenderPage(
	response http.ResponseWriter, request *http.Request,
	title string, invalid bool, fragment *view.FormData, components ...templ.Component,
) {
	status := http.StatusOK
	if invalid {
		status = http.StatusUnprocessableEntity
	}
	if view.WantsFragment(request) && invalid && fragment != nil {
		response.Header().Set("X-CSRF-Token", web.CSRFToken(request))
		err := view.Render(response, request, view.RenderOptions{
			Title:       title,
			Content:     view.Form(*fragment),
			CSRFToken:   web.CSRFToken(request),
			CachePolicy: view.NoStore,
			Status:      status,
		})
		if err != nil {
			slog.ErrorContext(request.Context(), "organization form render failed", "title", title, "error", err)
		}
		return
	}
	renderOrgPage(response, request, title, status, components...)
}

// lifecycleRenderNew renders the create form (S14), with the values typed so
// far and the field errors, status 422 when there are errors.
func lifecycleRenderNew(response http.ResponseWriter, request *http.Request, name, slug string, errs map[string][]string) {
	form := view.FormData{
		Action: "/orgs/new/",
		Method: http.MethodPost,
		Fields: []view.Field{
			{Name: "name", Label: "Name", Value: name},
			{Name: "slug", Label: "Slug", Value: slug},
		},
		SubmitLabel: "Create organization",
		CSRFToken:   web.CSRFToken(request),
	}
	lifecycleApplyErrors(&form, errs)
	lifecycleRenderPage(response, request, "New organization", len(errs) > 0, &form,
		view.Paragraph("The slug is the address of the organization, /o/slug/. Optional: derived from the name when empty."),
		view.Form(form),
	)
}

// lifecycleSettingsState is what the settings page shows beyond the current
// organization: the name typed in the rename form, the errors of either form,
// and a notice for a refusal no form field owns.
type lifecycleSettingsState struct {
	name         string
	renameErrors map[string][]string
	deleteErrors map[string][]string
	notice       string
}

// lifecycleRenderSettings renders the settings page (S16, S17): the slug shown
// read-only, the rename form, and the delete form for a caller who may delete
// a non-personal organization. Status 422 when anything failed.
func lifecycleRenderSettings(response http.ResponseWriter, request *http.Request, current Context, state lifecycleSettingsState) {
	organization := current.Organization
	token := web.CSRFToken(request)
	rename := view.FormData{
		Action:      "/o/" + organization.Slug + "/settings/",
		Method:      http.MethodPost,
		Fields:      []view.Field{{Name: "name", Label: "Name", Value: state.name}},
		SubmitLabel: "Save",
		CSRFToken:   token,
	}
	lifecycleApplyErrors(&rename, state.renameErrors)
	components := []templ.Component{view.Paragraph("Slug: " + organization.Slug)}
	if state.notice != "" {
		components = append(components, view.FlashMessages([]view.Flash{{Level: view.FlashError, Message: state.notice}}))
	}
	components = append(components, view.Form(rename))

	var removal *view.FormData
	if HasPermission(request, DeleteOrganization) && !organization.IsPersonal() {
		form := view.FormData{
			Action:      "/o/" + organization.Slug + "/delete/",
			Method:      http.MethodPost,
			Fields:      []view.Field{{Name: "confirm", Label: "Type the slug " + organization.Slug + " to confirm"}},
			SubmitLabel: "Delete organization",
			CSRFToken:   token,
		}
		lifecycleApplyErrors(&form, state.deleteErrors)
		removal = &form
		components = append(components,
			view.Paragraph("Deleting an organization removes its members and invitations. This cannot be undone."),
			view.Form(form),
		)
	}
	// The form that was posted, which htmx swaps: the delete form when it has
	// errors, the rename form otherwise.
	fragment := &rename
	if removal != nil && len(state.deleteErrors) > 0 {
		fragment = removal
	}
	if state.notice != "" {
		fragment = nil
	}
	invalid := len(state.renameErrors) > 0 || len(state.deleteErrors) > 0 || state.notice != ""
	lifecycleRenderPage(response, request, "Settings", invalid, fragment, components...)
}
