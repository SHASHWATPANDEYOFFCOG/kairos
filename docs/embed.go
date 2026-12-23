// Package docs ships the runbooks and architecture decision records inside
// the server binary, so the global knowledge corpus is always present and
// always matches the running version.
package docs

import "embed"

// Corpus holds runbooks/*.md and adr/*.md.
//
//go:embed runbooks/*.md adr/*.md
var Corpus embed.FS
