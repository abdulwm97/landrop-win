package web

import (
	"embed"
	"html/template"
	texttmpl "text/template"
)

//go:embed inbox.html setup.html manifest.json
var files embed.FS

var (
	inboxTmpl    = template.Must(template.ParseFS(files, "inbox.html"))
	setupTmpl    = template.Must(template.ParseFS(files, "setup.html"))
	manifestTmpl = textTmpl()
)

func textTmpl() *texttmpl.Template {
	return texttmpl.Must(texttmpl.ParseFS(files, "manifest.json"))
}

// InboxTemplate returns the parsed HTML template for GET /inbox.
func InboxTemplate() *template.Template {
	return inboxTmpl
}

// SetupTemplate returns the parsed HTML template for GET /setup.
func SetupTemplate() *template.Template {
	return setupTmpl
}

// ManifestTemplate returns the parsed JSON text template for GET /manifest.json.
func ManifestTemplate() *texttmpl.Template {
	return manifestTmpl
}
