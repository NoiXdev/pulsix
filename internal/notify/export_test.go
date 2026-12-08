package notify

// RenderEmailForTest exposes renderEmail to the external test package.
func RenderEmailForTest(ev Event) (subject, body string) { return renderEmail(ev) }

// RenderWebhookBodyForTest exposes renderWebhookBody.
func RenderWebhookBodyForTest(tmpl string, ev Event) ([]byte, error) {
	return renderWebhookBody(tmpl, ev)
}

// CheckBodyTemplateForTest exposes checkBodyTemplate.
func CheckBodyTemplateForTest(tmpl string, jsonContentType bool) error {
	return checkBodyTemplate(tmpl, jsonContentType)
}

// TagBox is the tests' sealer (tagBox), shared with the external tests.
type TagBox = tagBox
