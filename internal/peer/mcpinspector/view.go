package mcpinspector

import _ "embed"

// View contains no engagement-specific data. Private evidence arrives only via
// same-server read callbacks after the independent Apps handshake.
//
//go:embed view.html
var View string
