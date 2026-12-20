package accounts

import (
	"net/http"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
	"github.com/go-chi/chi/v5"
)

const (
	publishPermission = auth.Permission("library.publish_book")
	reviewPermission  = auth.Permission("library.review_book")
)

type runtime struct {
	services web.RuntimeServices
}

func (*App) RoutesWithServices(router chi.Router, services web.RuntimeServices) {
	current := runtime{services: services}
	router.Get("/", current.home)
	router.With(web.RequirePermission(publishPermission)).Get(
		"/publish/",
		current.publish,
	)
	router.With(web.RequirePermission(reviewPermission)).Get(
		"/review/",
		current.review,
	)
}

func (current runtime) home(response http.ResponseWriter, request *http.Request) {
	user, authenticated := web.CurrentUser(request)
	if !authenticated {
		current.render(response, request, http.StatusOK, "Bookshelf",
			view.Page("Bookshelf",
				view.Paragraph("Anonymous"),
				view.Link("/accounts/signup/", "Sign up"),
				view.Link("/accounts/login/", "Sign in"),
			),
		)
		return
	}
	current.render(response, request, http.StatusOK, "Bookshelf",
		view.Page("Bookshelf",
			view.Paragraph("Signed in as "+user.Username),
			view.Link("/publish/", "Publish"),
			view.Link("/review/", "Review"),
			view.Link("/accounts/password-change/", "Change password"),
			view.Form(view.FormData{
				Action:      "/accounts/logout/",
				Method:      http.MethodPost,
				CSRFToken:   web.CSRFToken(request),
				SubmitLabel: "Sign out",
			}),
		),
	)
}

func (current runtime) publish(response http.ResponseWriter, request *http.Request) {
	current.render(response, request, http.StatusOK, "Publish",
		view.Page("Publish", view.Paragraph("Publishing allowed.")),
	)
}

func (current runtime) review(response http.ResponseWriter, request *http.Request) {
	current.render(response, request, http.StatusOK, "Review",
		view.Page("Review", view.Paragraph("Review allowed.")),
	)
}

func (current runtime) render(
	response http.ResponseWriter,
	request *http.Request,
	status int,
	title string,
	content templ.Component,
) {
	_ = view.Render(response, request, view.RenderOptions{
		Title:       title,
		Content:     content,
		CSRFToken:   web.CSRFToken(request),
		CachePolicy: view.NoStore,
		Status:      status,
	})
}
