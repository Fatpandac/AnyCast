// Package scripts embeds the inbox userscript.
package scripts

import _ "embed"

//go:embed anycast.user.js
var Userscript string
