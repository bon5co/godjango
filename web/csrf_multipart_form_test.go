package web

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type sessUpload struct {
	contentType string
	body        []byte
}

// sessMultipart builds a form with the given fields and one file of size bytes.
func sessMultipart(t *testing.T, fields map[string]string, fileField string, content []byte) sessUpload {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	file, err := writer.CreateFormFile(fileField, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return sessUpload{contentType: writer.FormDataContentType(), body: body.Bytes()}
}

func TestCSRFReadsTheTokenOfAMultipartForm(t *testing.T) {
	// Temporary files of this test go to a directory of their own.
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	left := func() int {
		entries, err := os.ReadDir(temporary)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}

	csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf"})
	if err != nil {
		t.Fatal(err)
	}
	var seen func(r *http.Request)
	handler := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && seen != nil {
			seen(r)
		}
		_, _ = io.WriteString(w, CSRFToken(r))
	}))
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	token, cookie := page.Body.String(), page.Result().Cookies()[0]

	post := func(serve http.Handler, upload sessUpload, header string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(upload.body))
		request.Header.Set("Content-Type", upload.contentType)
		if header != "" {
			request.Header.Set("X-CSRF-Token", header)
		}
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		serve.ServeHTTP(response, request)
		return response
	}
	// Larger than what is held in memory, so part of it goes to a file.
	large := bytes.Repeat([]byte("a"), csrfFormMemory+1)

	var onDisk bool
	seen = func(r *http.Request) {
		if r.PostForm.Get("title") != "report" {
			t.Errorf("title = %q", r.PostForm.Get("title"))
		}
		file, header, err := r.FormFile("attachment")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if header.Size != int64(len(large)) {
			t.Errorf("file of %d bytes", header.Size)
		}
		_, onDisk = file.(*os.File)
	}
	accepted := post(handler, sessMultipart(t, map[string]string{"csrf_token": token, "title": "report"}, "attachment", large), "")
	if accepted.Code != http.StatusOK || !onDisk {
		t.Errorf("valid token = %d, file on disk %v", accepted.Code, onDisk)
	}
	if left() != 0 {
		t.Errorf("%d temporary files left after the request", left())
	}

	seen = func(*http.Request) { t.Error("a refused request reached the handler") }
	for name, upload := range map[string]sessUpload{
		"no token":         sessMultipart(t, nil, "attachment", large),
		"a wrong token":    sessMultipart(t, map[string]string{"csrf_token": strings.Repeat("A", 86)}, "attachment", large),
		"the token a file": sessMultipart(t, nil, "csrf_token", []byte(token)),
	} {
		response := post(handler, upload, "")
		if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "csrf_failed") {
			t.Errorf("%s = %d %s", name, response.Code, response.Body.String())
		}
		if left() != 0 {
			t.Errorf("%s: %d temporary files left", name, left())
		}
	}

	// A handler that panics leaves no file either.
	seen = func(*http.Request) { panic("boom") }
	func() {
		defer func() { _ = recover() }()
		post(handler, sessMultipart(t, map[string]string{"csrf_token": token}, "attachment", large), "")
	}()
	if left() != 0 {
		t.Errorf("%d temporary files left after a panic", left())
	}

	// With the header the body is left for the handler to stream.
	seen = func(r *http.Request) {
		if r.MultipartForm != nil || r.PostForm != nil {
			t.Error("the body was parsed")
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reader.NextPart(); err != nil {
			t.Error(err)
		}
	}
	if response := post(handler, sessMultipart(t, map[string]string{"title": "report"}, "attachment", large), token); response.Code != http.StatusOK {
		t.Errorf("with the header = %d", response.Code)
	}

	seen = func(*http.Request) { t.Error("a refused request reached the handler") }
	valid := sessMultipart(t, map[string]string{"csrf_token": token}, "attachment", large)
	for name, test := range map[string]struct {
		serve  http.Handler
		upload sessUpload
		status int
		code   string
	}{
		"over the limit":  {BodyLimit(csrfFormMemory)(handler), valid, http.StatusRequestEntityTooLarge, "body_too_large"},
		"cut off":         {handler, sessUpload{valid.contentType, valid.body[:len(valid.body)/2]}, http.StatusBadRequest, "invalid_form"},
		"no boundary":     {handler, sessUpload{"multipart/form-data", valid.body}, http.StatusBadRequest, "invalid_form"},
		"not a multipart": {handler, sessUpload{valid.contentType, []byte("csrf_token=" + token)}, http.StatusBadRequest, "invalid_form"},
	} {
		request := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(bytes.NewReader(test.upload.body)))
		request.Header.Set("Content-Type", test.upload.contentType)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		test.serve.ServeHTTP(response, request)
		if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) {
			t.Errorf("%s = %d %s, want %d %s", name, response.Code, response.Body.String(), test.status, test.code)
		}
		if left() != 0 {
			t.Errorf("%s: %d temporary files left", name, left())
		}
	}
}
