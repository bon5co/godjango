package web

import (
	"log/slog"
	"net/http"
)

// serverError answers with a 500 and logs the reason. The visitor gets the code
// and the request id, the log gets the error under the same request id. err must
// not hold a password, a token or a secret.
func serverError(response http.ResponseWriter, request *http.Request, code string, err error) {
	slog.ErrorContext(
		request.Context(),
		"request failed",
		"request_id",
		RequestIDFromContext(request.Context()),
		"code",
		code,
		"error",
		err,
	)
	WriteError(response, request, http.StatusInternalServerError, code)
}
