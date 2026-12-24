package view

import (
	"net/http"
	"strings"
)

// WantsFragment reports whether htmx puts the answer into a part of the page.
// Boosted links and forms, and a page restored after it has left the history
// cache, are requests of htmx as well, but they replace the whole body and
// therefore need the whole document.
func WantsFragment(request *http.Request) bool {
	return IsHTMX(request) &&
		!htmxFlag(request, "HX-Boosted") &&
		!htmxFlag(request, "HX-History-Restore-Request")
}

func htmxFlag(request *http.Request, name string) bool {
	return strings.EqualFold(strings.TrimSpace(request.Header.Get(name)), "true")
}
