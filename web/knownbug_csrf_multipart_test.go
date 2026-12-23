package web

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

func TestIssue68MultipartFormFieldTokenIsAccepted(t *testing.T) {
	knownbug.Expect(t, 68, "multipart POST with a valid csrf_token field = 403")
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	handler := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, CSRFToken(r))
	}))
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/upload", nil))
	token := page.Body.String()

	// <form method="post" enctype="multipart/form-data"> with the hidden field
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("csrf_token", token); err != nil {
		t.Fatal(err)
	}
	file, err := writer.CreateFormFile("attachment", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(file, "hello")
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "/upload", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(page.Result().Cookies()[0])
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Errorf("multipart POST with a valid csrf_token field = %d %s", response.Code, response.Body.String())
	}
}
