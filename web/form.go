package web

import (
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strings"
)

type Form struct {
	values url.Values
	errors map[string][]string
}

// NewForm copies the submitted values. A null character in any of them is a
// form error from the start, as in Django's CharField: neither database stores
// one in text, so a value that got past the form would fail in the first query
// that uses it.
func NewForm(values url.Values) *Form {
	form := &Form{values: make(url.Values, len(values)), errors: make(map[string][]string)}
	for name, current := range values {
		form.values[name] = append([]string(nil), current...)
		if slices.ContainsFunc(current, func(value string) bool { return strings.IndexByte(value, 0) >= 0 }) {
			form.AddError(name, "Null characters are not allowed.")
		}
	}
	return form
}

func (form *Form) Value(name string) string {
	return form.values.Get(name)
}

func (form *Form) Required(names ...string) {
	for _, name := range names {
		if strings.TrimSpace(form.Value(name)) == "" {
			form.AddError(name, "This field is required.")
		}
	}
}

func (form *Form) Email(name string) {
	value := strings.TrimSpace(form.Value(name))
	if value == "" {
		return
	}
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != value || !strings.Contains(address.Address, "@") {
		form.AddError(name, "Enter a valid email address.")
	}
}

func (form *Form) MinLength(name string, minimum int) {
	value := form.Value(name)
	if value != "" && len([]rune(value)) < minimum {
		form.AddError(
			name,
			fmt.Sprintf("Ensure this value has at least %d characters.", minimum),
		)
	}
}

func (form *Form) AddError(name, message string) {
	form.errors[name] = append(form.errors[name], message)
}

func (form *Form) Valid() bool {
	return len(form.errors) == 0
}

func (form *Form) Errors() map[string][]string {
	cloned := make(map[string][]string, len(form.errors))
	for name, messages := range form.errors {
		cloned[name] = append([]string(nil), messages...)
	}
	return cloned
}
