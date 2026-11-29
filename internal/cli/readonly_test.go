package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// writeVerbs are client-go and controller-runtime client methods that change
// cluster state. aegisctl must never call them.
var writeVerbs = map[string]bool{
	"Create": true, "Update": true, "UpdateStatus": true, "Patch": true,
	"Apply": true, "ApplyStatus": true, "Delete": true, "DeleteCollection": true,
	"Evict": true, "Bind": true,
}

// TestSourceUsesNoWriteVerbs fails if any non-test file in the CLI calls a
// method named like a client-go write verb. It is deliberately broad: a false
// positive should be resolved by renaming, not by weakening the check.
func TestSourceUsesNoWriteVerbs(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && writeVerbs[sel.Sel.Name] {
				t.Errorf("%s: aegisctl must not call %s; all changes go through Git and Argo CD", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}

// TestTransportRefusesWrites checks the runtime guard installed on every
// client: a write request never reaches the server.
func TestTransportRefusesWrites(t *testing.T) {
	var reached []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method)
	}))
	defer server.Close()
	client := &http.Client{Transport: readOnly(http.DefaultTransport)}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequest(method, server.URL+"/apis/platform.aegishq.dev/v1alpha1/namespaces/team/platformapplications/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			t.Errorf("%s was allowed", method)
		} else if !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%s: unexpected error %v", method, err)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET refused: %v", err)
	}
	resp.Body.Close()
	if strings.Join(reached, ",") != http.MethodGet {
		t.Fatalf("server saw %v; want only GET", reached)
	}
}

func TestVersionAndCompletion(t *testing.T) {
	old := version
	version = "v9.9.9-test"
	defer func() { version = old }()
	var out strings.Builder
	if err := run([]string{"--version"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "aegisctl version v9.9.9-test\n" {
		t.Fatalf("--version printed %q", got)
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		out.Reset()
		if err := run([]string{"completion", shell}, &out); err != nil {
			t.Fatalf("completion %s: %v", shell, err)
		}
		if !strings.Contains(out.String(), "aegisctl") {
			t.Fatalf("completion %s output does not mention aegisctl", shell)
		}
	}
}
