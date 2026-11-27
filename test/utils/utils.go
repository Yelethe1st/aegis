// Package utils holds helpers shared by the Kind e2e suite and the local lab
// tooling in hack/. As in the Kubebuilder e2e scaffold, the cluster is driven
// through kubectl so specs exercise the same path an operator would.
package utils

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// KubeContext is the kubeconfig context created by make local-up.
const KubeContext = "kind-aegis"

// commandTimeout bounds every external command, matching the previous
// script-based suites.
const commandTimeout = 2 * time.Minute

// Result is the outcome of an external command. A non-zero exit is reported
// in ExitCode rather than as an error, because several checks (kubectl auth
// can-i, expected admission rejections) depend on it.
type Result struct {
	Command  string
	Stdout   string
	Stderr   string
	ExitCode int
}

// Err returns a descriptive error when the command exited non-zero.
func (r Result) Err() error {
	if r.ExitCode == 0 {
		return nil
	}
	return fmt.Errorf("%s: exit %d: %s", r.Command, r.ExitCode, strings.TrimSpace(r.Stderr))
}

// Run executes name with args from the project root, feeding stdin if given.
// It returns an error only if the command could not be run at all.
func Run(stdin []byte, name string, args ...string) (Result, error) {
	root, err := ProjectDir()
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = root
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := Result{Command: name + " " + strings.Join(args, " ")}
	err = cmd.Run()
	res.Stdout, res.Stderr = stdout.String(), stderr.String()
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case err != nil:
		return res, fmt.Errorf("%s: %w", res.Command, err)
	}
	return res, nil
}

// Kubectl runs kubectl against the lab cluster.
func Kubectl(args ...string) (Result, error) {
	return Run(nil, "kubectl", append([]string{"--context", KubeContext}, args...)...)
}

// KubectlStdin runs kubectl against the lab cluster with stdin.
func KubectlStdin(stdin []byte, args ...string) (Result, error) {
	return Run(stdin, "kubectl", append([]string{"--context", KubeContext}, args...)...)
}

// MustKubectl runs kubectl and fails on a non-zero exit.
func MustKubectl(args ...string) (string, error) {
	res, err := Kubectl(args...)
	if err != nil {
		return "", err
	}
	return res.Stdout, res.Err()
}

// GetJSON decodes `kubectl get -o json` for one object into out.
func GetJSON(out any, namespace, kind, name string) error {
	stdout, err := MustKubectl("-n", namespace, "get", kind, name, "-o", "json")
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(stdout), out)
}

// ProjectDir returns the repository root: the nearest ancestor of the working
// directory containing go.mod.
func ProjectDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found above the working directory")
		}
		dir = parent
	}
}
