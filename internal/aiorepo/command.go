// Package aiorepo builds AltStore feeds and maintains the source audit queue.
package aiorepo

import (
	"context"
	"fmt"
)

// Run executes the command named in args. An empty args slice updates the feeds.
func Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return runUpdate(ctx)
	}

	switch args[0] {
	case "discover":
		return runDiscover(ctx)
	case "candidates":
		return runCandidates(args[1:])
	case "check":
		return runCheck(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
