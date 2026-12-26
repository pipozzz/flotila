// Package flotila holds files of the repository's root that the binary
// embeds: Go embeds only files at or below a package's directory.
package flotila

import _ "embed"

// Changelog is CHANGELOG.md, parsed by internal/changelog for the UI's
// What's new dialog (GET /api/system/whats-new).
//
//go:embed CHANGELOG.md
var Changelog string
