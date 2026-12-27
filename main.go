// Command aiorepo scrapes many AltStore sources and merges their apps into
// repo.json (main source) and repo++.json (spam apps only).
//
// Usage:
//
//	aiorepo            build the sources
//	aiorepo discover   search GitHub for new sources and queue them in candidates.json
//	aiorepo candidates [-n N] [-min-stars N]
//	                   print the top N queued sources that are not audited yet
//	aiorepo check URL... | -f FILE
//	                   print facts about candidate sources as JSON, for an audit
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/RagingEnby/AioRepo/internal/aiorepo"
)

func main() {
	if err := aiorepo.Run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
