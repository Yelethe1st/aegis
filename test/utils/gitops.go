package utils

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Applications are the Argo CD Applications that track the local fixture.
var Applications = []string{"aegis-payments-dev", "aegis-orders-dev"}

// Fixture is the local Git repository that Argo CD reads through the
// in-cluster aegis-git server. It is never pushed to a remote.
type Fixture struct {
	Root string // project root
	Repo string // .local/gitops/repo
}

func NewFixture() (*Fixture, error) {
	root, err := ProjectDir()
	if err != nil {
		return nil, err
	}
	return &Fixture{Root: root, Repo: filepath.Join(root, ".local", "gitops", "repo")}, nil
}

// PaymentsDeclaration is the payments application file inside the fixture.
func (f *Fixture) PaymentsDeclaration() string {
	return filepath.Join(f.Repo, "environments", "dev", "team-payments", "application.yaml")
}

// Git runs git in the fixture repository and returns trimmed stdout.
func (f *Fixture) Git(args ...string) (string, error) {
	res, err := Run(nil, "git", append([]string{"-C", f.Repo}, args...)...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), res.Err()
}

func (f *Fixture) Head() (string, error) { return f.Git("rev-parse", "HEAD") }

// Commit stages everything, commits and publishes, returning the revision.
func (f *Fixture) Commit(message string) (string, error) {
	if _, err := f.Git("add", "."); err != nil {
		return "", err
	}
	if _, err := f.Git("commit", "-m", message); err != nil {
		return "", err
	}
	return f.Publish()
}

// Seed creates the fixture from gitops/environments on first use and keeps
// existing history otherwise.
func (f *Fixture) Seed() error {
	if isDir(filepath.Join(f.Repo, ".git")) {
		fmt.Printf("Keeping existing fixture history in %s\n", f.Repo)
		return nil
	}
	if _, err := os.Stat(f.Repo); err == nil {
		return fmt.Errorf("refusing to overwrite non-repository %s", f.Repo)
	}
	if err := os.MkdirAll(f.Repo, 0o755); err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(f.Repo, "environments"), os.DirFS(filepath.Join(f.Root, "gitops", "environments"))); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--initial-branch=main"},
		{"config", "user.name", "Aegis local lab"},
		{"config", "user.email", "lab@aegis.invalid"},
		{"config", "commit.gpgsign", "false"},
		{"add", "."},
		{"commit", "-m", "Declare both Aegis development applications"},
	} {
		if _, err := f.Git(args...); err != nil {
			return err
		}
	}
	head, err := f.Head()
	fmt.Printf("Created local Git fixture: %s\n", head)
	return err
}

// Publish uploads the committed HEAD to the in-cluster Git server as an
// immutable revision directory and switches repo.git to it atomically.
// Uncommitted changes are refused: only commits deploy. Only administrators
// can upload; the Git daemon does not enable receive-pack.
func (f *Fixture) Publish() (string, error) {
	if !isDir(filepath.Join(f.Repo, ".git")) {
		return "", errors.New("run make gitops-up first")
	}
	branch, err := f.Git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if branch != "main" {
		return "", errors.New("the local Applications follow main; switch to main before publishing")
	}
	if dirty, err := f.Git("status", "--porcelain"); err != nil || dirty != "" {
		return "", errors.Join(err, errors.New("commit fixture changes before publishing; uncommitted changes are not deployed"))
	}
	revision, err := f.Head()
	if err != nil {
		return "", err
	}

	work, err := os.MkdirTemp("", "aegis-git-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	name := "revision-" + revision
	bare := filepath.Join(work, name)
	if res, err := Run(nil, "git", "clone", "--bare", "--no-hardlinks", f.Repo, bare); err != nil || res.Err() != nil {
		return "", errors.Join(err, res.Err())
	}
	upload := "upload-" + randomHex(16)
	archive, err := tarDir(bare, upload)
	if err != nil {
		return "", err
	}
	if res, err := KubectlStdin(archive, "-n", "argocd", "exec", "-i", "deployment/aegis-git", "--", "tar", "xf", "-", "-C", "/git"); err != nil || res.Err() != nil {
		return "", errors.Join(err, res.Err())
	}
	if _, err := MustKubectl("-n", "argocd", "exec", "deployment/aegis-git", "--", "sh", "-ec",
		`if [ -d "/git/$1" ]; then rm -rf "/git/$2"; else mv "/git/$2" "/git/$1"; fi; `+
			`ln -sfn "$1" /git/next.git; mv -Tf /git/next.git /git/repo.git`,
		"sh", name, upload); err != nil {
		return "", err
	}
	RefreshApplications()
	fmt.Printf("Published local commit %s\n", revision)
	return revision, nil
}

// RefreshApplications asks Argo CD to re-read Git now instead of waiting for
// its polling interval. Failures are ignored: the next poll catches up.
func RefreshApplications() {
	for _, app := range Applications {
		_, _ = Kubectl("-n", "argocd", "annotate", "application", app, "argocd.argoproj.io/refresh=hard", "--overwrite")
	}
}

// ApplicationStatus is the part of an Argo CD Application's status the
// suites assert on.
type ApplicationStatus struct {
	Revision string
	Sync     string
	Health   string
}

func (s ApplicationStatus) String() string {
	return fmt.Sprintf("revision=%.8s sync=%s health=%s", s.Revision, s.Sync, s.Health)
}

func GetApplicationStatus(app string) (ApplicationStatus, error) {
	var obj struct {
		Status struct {
			Sync   struct{ Status, Revision string } `json:"sync"`
			Health struct{ Status string }           `json:"health"`
		} `json:"status"`
	}
	if err := GetJSON(&obj, "argocd", "application", app); err != nil {
		return ApplicationStatus{}, err
	}
	return ApplicationStatus{Revision: obj.Status.Sync.Revision, Sync: obj.Status.Sync.Status, Health: obj.Status.Health.Status}, nil
}

// WaitSynced polls until every Application is Synced and Healthy at revision.
// The e2e suite uses Gomega's Eventually instead; this serves hack/ tooling.
func WaitSynced(revision string, timeout time.Duration) error {
	for _, app := range Applications {
		deadline := time.Now().Add(timeout)
		for {
			s, err := GetApplicationStatus(app)
			if err == nil && s.Revision == revision && s.Sync == "Synced" && s.Health == "Healthy" {
				fmt.Printf("PASS %s: commit %.8s Synced/Healthy\n", app, revision)
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s at %.8s: %v %v", app, revision, s, err)
			}
			time.Sleep(2 * time.Second)
		}
	}
	return nil
}

// tarDir archives dir under prefix, preserving modes, for `tar xf` in the
// Git server container.
func tarDir(dir, prefix string) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join(prefix, rel))
		if d.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(tw, file)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// LoadImageToKind builds nothing; it loads an already-built image into the
// lab's Kind cluster, as the Kubebuilder e2e utilities do.
func LoadImageToKind(image string) error {
	kind := "kind"
	if v, ok := os.LookupEnv("KIND"); ok {
		kind = v
	}
	if _, err := exec.LookPath(kind); err != nil {
		return err
	}
	res, err := Run(nil, kind, "load", "docker-image", "--name", "aegis", image)
	if err != nil {
		return err
	}
	return res.Err()
}
