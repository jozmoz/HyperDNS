// Package scripts embeds the terminal menu in the verified release binary.
package scripts

import _ "embed"

//go:embed jozmozdns-menu.sh
var Menu []byte
