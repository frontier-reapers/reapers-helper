// Package tmpl is a minimal no-op replacement for git.sr.ht/~jackmordaunt/go-toast/v2/tmpl.
package tmpl

import "text/template"

// XMLTemplate is an empty template stub satisfying Wails's Windows notification code.
var XMLTemplate = template.Must(template.New("toast-xml").Parse(""))
