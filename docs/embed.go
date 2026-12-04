package docs

import "embed"

// GuidesFS embeds all Markdown guides in docs/ so the API binary can search
// LMA's own documentation even in minimal container deployments.
//
//go:embed *.md
var GuidesFS embed.FS
