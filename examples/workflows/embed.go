// Package workflows embeds the example workflow definitions so tools such as
// kairos-demo can register them without reading files at run time.
package workflows

import _ "embed"

// Settlement fans out to three card networks, then reconciles and reports.
//
//go:embed settlement.json
var Settlement string

// Dunning charges a card and branches on the outcome.
//
//go:embed dunning.json
var Dunning string
