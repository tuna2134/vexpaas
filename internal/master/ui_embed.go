package master

import "embed"

// embeddedUIFS embeds the Next.js static export output (`output: 'export'`).
// Run `make build-ui` to populate internal/master/dist from web/out.
//
//go:embed all:dist
var embeddedUIFS embed.FS
