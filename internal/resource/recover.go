package resource

import (
	"fmt"
	"log"
	"runtime/debug"
)

// Recover turns a panic while handling one page into an error, so that page
// cannot close the browser. Call it directly with defer. The stack is logged.
func Recover(what string, err *error) {
	if p := recover(); p != nil {
		log.Printf("recovered panic in %s: %v\n%s", what, p, debug.Stack())
		*err = fmt.Errorf("%s failed", what)
	}
}
