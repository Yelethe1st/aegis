// gitops-fixture manages the local GitOps lab repository that Argo CD reads
// through the in-cluster Git server. It never pushes to a remote.
//
//	go run ./hack/gitops-fixture seed     create .local/gitops/repo from gitops/environments
//	go run ./hack/gitops-fixture publish  upload the committed HEAD to the cluster
//	go run ./hack/gitops-fixture wait     wait until both Applications are Synced/Healthy at HEAD
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/Yelethe1st/aegis/test/utils"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: gitops-fixture {seed|publish|wait}")
	}
	f, err := utils.NewFixture()
	if err != nil {
		return err
	}
	switch args[0] {
	case "seed":
		return f.Seed()
	case "publish":
		_, err := f.Publish()
		return err
	case "wait":
		head, err := f.Head()
		if err != nil {
			return err
		}
		return utils.WaitSynced(head, 4*time.Minute)
	default:
		return fmt.Errorf("unknown command %q; usage: gitops-fixture {seed|publish|wait}", args[0])
	}
}
