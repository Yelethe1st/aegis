// aegisctl renders manifests and reads application status; it never writes to a cluster.
package main

import (
	"fmt"
	"os"

	"aegis.dev/aegis/internal/cli"
)

func main() {
	if err := cli.NewRootCommand().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
