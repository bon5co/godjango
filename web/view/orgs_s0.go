package view

// ActionFormData describes a one-button POST form.
type ActionFormData struct {
	Action    string
	CSRFToken string
	// Label is the button text.
	Label string
	// Hidden are extra values submitted with the button, in order.
	Hidden []HiddenField
}

// HiddenField is one hidden input of an ActionForm.
type HiddenField struct {
	Name  string
	Value string
}
