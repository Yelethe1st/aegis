package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pmezard/go-difflib/difflib"
	yaml "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/api/resource"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
)

// maxDeclarationFile bounds the files the change tools read.
const maxDeclarationFile = 1 << 20

// changeRequest is everything a change may touch: replicas, the
// application container's CPU and memory, and autoscaling bounds. The image,
// security settings, secrets and exposure are not here, so no change can
// reach them.
type changeRequest struct {
	Namespace     string             `json:"namespace" jsonschema:"tenant namespace"`
	Name          string             `json:"name" jsonschema:"PlatformApplication name"`
	Replicas      *int32             `json:"replicas,omitempty" jsonschema:"replica count; not allowed while autoscaling owns it"`
	CPURequest    string             `json:"cpuRequest,omitempty" jsonschema:"CPU request per Pod, such as 250m"`
	CPULimit      string             `json:"cpuLimit,omitempty" jsonschema:"CPU limit per Pod"`
	MemoryRequest string             `json:"memoryRequest,omitempty" jsonschema:"memory request per Pod, such as 128Mi"`
	MemoryLimit   string             `json:"memoryLimit,omitempty" jsonschema:"memory limit per Pod"`
	Autoscaling   *autoscalingChange `json:"autoscaling,omitempty" jsonschema:"autoscaling bounds; minReplicas and maxReplicas are required to turn autoscaling on"`
}

type autoscalingChange struct {
	MinReplicas                    *int32 `json:"minReplicas,omitempty"`
	MaxReplicas                    *int32 `json:"maxReplicas,omitempty"`
	TargetCPUUtilizationPercentage *int32 `json:"targetCPUUtilizationPercentage,omitempty"`
}

type previewOutput struct {
	File  string `json:"file"`
	Diff  string `json:"diff"`
	Token string `json:"token"`
	Next  string `json:"next"`
}

type writeInput struct {
	Change changeRequest `json:"change" jsonschema:"the change exactly as previewed"`
	Token  string        `json:"token" jsonschema:"the token preview_change returned"`
}

type writeOutput struct {
	File string `json:"file"`
	Next string `json:"next"`
}

func (t *tools) previewChange(_ context.Context, _ *mcp.CallToolRequest, in changeRequest) (*mcp.CallToolResult, previewOutput, error) {
	p, err := t.plan(in)
	if err != nil {
		return nil, previewOutput{}, err
	}
	return nil, previewOutput{File: p.rel, Diff: p.diff, Token: p.token,
		Next: "Show this diff to the user. Call write_change with the same change and this token only after they approve it."}, nil
}

func (t *tools) writeChange(_ context.Context, _ *mcp.CallToolRequest, in writeInput) (*mcp.CallToolResult, writeOutput, error) {
	p, err := t.plan(in.Change)
	if err != nil {
		return nil, writeOutput{}, err
	}
	if in.Token == "" || in.Token != p.token {
		return nil, writeOutput{}, errors.New("the token does not match this change and the file's current content: preview the change again and ask the user to approve the new diff")
	}
	info, err := os.Stat(p.path)
	if err != nil {
		return nil, writeOutput{}, err
	}
	if err := os.WriteFile(p.path, p.updated, info.Mode().Perm()); err != nil {
		return nil, writeOutput{}, err
	}
	return nil, writeOutput{File: p.rel,
		Next: "Written to the local checkout only. The user reviews it (git diff), commits and pushes it through the usual review; Argo CD then applies it."}, nil
}

type plan struct {
	path, rel, diff, token string
	updated                []byte
}

// plan finds the application's file, applies the change in memory, checks
// it and returns the diff. The token binds the change to the file's current
// content, so a write cannot apply something other than what was previewed.
func (t *tools) plan(in changeRequest) (*plan, error) {
	if t.repo == "" {
		return nil, errors.New("this server has no --repo, so it cannot change declarations")
	}
	if err := t.allowed(in.Namespace); err != nil {
		return nil, err
	}
	if err := checkLimits(in, t.limits); err != nil {
		return nil, err
	}
	path, err := findDeclaration(t.repo, in.Namespace, in.Name)
	if err != nil {
		return nil, err
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	updated, doc, err := applyChange(original, in)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if bytes.Equal(original, updated) {
		return nil, errors.New("the change leaves the declaration as it is")
	}
	// The same two layers as aegisctl validate.
	if _, _, err := validateRules(doc); err != nil {
		return nil, fmt.Errorf("the changed declaration is rejected by shared validation: %w", err)
	}
	if err := validateSchema(path, doc); err != nil {
		return nil, fmt.Errorf("the changed declaration is rejected by the CRD schema: %w", err)
	}
	rel, err := filepath.Rel(t.repo, path)
	if err != nil {
		return nil, err
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: difflib.SplitLines(string(original)), B: difflib.SplitLines(string(updated)),
		FromFile: "a/" + filepath.ToSlash(rel), ToFile: "b/" + filepath.ToSlash(rel), Context: 3,
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(rel + "\x00" + string(original) + "\x00" + string(updated)))
	return &plan{path: path, rel: rel, diff: diff, token: hex.EncodeToString(sum[:10]), updated: updated}, nil
}

// checkLimits applies the server's caps, which are tighter than the API's.
func checkLimits(in changeRequest, l changeLimits) error {
	if in.Replicas == nil && in.CPURequest == "" && in.CPULimit == "" && in.MemoryRequest == "" && in.MemoryLimit == "" && in.Autoscaling == nil {
		return errors.New("the change sets nothing")
	}
	if in.Replicas != nil && in.Autoscaling != nil {
		return errors.New("set replicas or autoscaling, not both: autoscaling owns the replica count")
	}
	if in.Replicas != nil && (*in.Replicas < 1 || *in.Replicas > l.MaxReplicas) {
		return fmt.Errorf("replicas must be between 1 and %d: this server never scales to zero or past its cap", l.MaxReplicas)
	}
	for _, q := range []struct {
		field, value string
		max          resource.Quantity
	}{
		{"cpuRequest", in.CPURequest, l.MaxCPU}, {"cpuLimit", in.CPULimit, l.MaxCPU},
		{"memoryRequest", in.MemoryRequest, l.MaxMemory}, {"memoryLimit", in.MemoryLimit, l.MaxMemory},
	} {
		if q.value == "" {
			continue
		}
		v, err := resource.ParseQuantity(q.value)
		if err != nil || v.Sign() <= 0 {
			return fmt.Errorf("%s %q must be a positive quantity", q.field, q.value)
		}
		if v.Cmp(q.max) > 0 {
			return fmt.Errorf("%s %s is above this server's cap of %s", q.field, q.value, q.max.String())
		}
	}
	if a := in.Autoscaling; a != nil {
		if a.MinReplicas == nil && a.MaxReplicas == nil && a.TargetCPUUtilizationPercentage == nil {
			return errors.New("autoscaling sets nothing")
		}
		if a.MinReplicas != nil && (*a.MinReplicas < 1 || *a.MinReplicas > l.MaxReplicas) {
			return fmt.Errorf("autoscaling.minReplicas must be between 1 and %d", l.MaxReplicas)
		}
		if a.MaxReplicas != nil && (*a.MaxReplicas < 1 || *a.MaxReplicas > l.MaxReplicas) {
			return fmt.Errorf("autoscaling.maxReplicas must be between 1 and %d", l.MaxReplicas)
		}
		if a.TargetCPUUtilizationPercentage != nil && (*a.TargetCPUUtilizationPercentage < 1 || *a.TargetCPUUtilizationPercentage > 100) {
			return errors.New("autoscaling.targetCPUUtilizationPercentage must be between 1 and 100")
		}
	}
	return nil
}

// findDeclaration returns the one file under repo that declares the
// application. It skips .git, symbolic links and large files, and never
// leaves repo.
func findDeclaration(repo, ns, name string) (string, error) {
	var found []string
	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if !d.Type().IsRegular() || (ext != ".yaml" && ext != ".yml") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxDeclarationFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		docs, err := decodeDocuments(data)
		if err != nil {
			return nil // not YAML this tool can edit
		}
		for _, doc := range docs {
			if declares(doc, ns, name) {
				found = append(found, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no file under the repository declares PlatformApplication %s/%s", ns, name)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("more than one file declares PlatformApplication %s/%s: %s", ns, name, strings.Join(found, ", "))
}

func decodeDocuments(data []byte) ([]*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []*yaml.Node
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if err == io.EOF {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, &n)
	}
}

func root(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		return doc.Content[0]
	}
	return nil
}

func declares(doc *yaml.Node, ns, name string) bool {
	m := root(doc)
	if m == nil {
		return false
	}
	meta := get(m, "metadata")
	return scalar(get(m, "apiVersion")) == platform.GroupVersion.String() && scalar(get(m, "kind")) == "PlatformApplication" &&
		meta != nil && scalar(get(meta, "name")) == name && scalar(get(meta, "namespace")) == ns
}

// applyChange edits the application's document in place, keeping comments
// and the other documents, and returns the whole file and the edited
// document on its own.
func applyChange(data []byte, in changeRequest) (file, doc []byte, err error) {
	docs, err := decodeDocuments(data)
	if err != nil {
		return nil, nil, err
	}
	var target *yaml.Node
	for _, d := range docs {
		if declares(d, in.Namespace, in.Name) {
			target = d
		}
	}
	if target == nil {
		return nil, nil, fmt.Errorf("does not declare %s/%s", in.Namespace, in.Name)
	}
	spec := child(root(target), "spec")
	if in.Replicas != nil {
		if get(spec, "autoscaling") != nil && in.Autoscaling == nil {
			return nil, nil, errors.New("autoscaling owns the replica count: change autoscaling.minReplicas or maxReplicas instead")
		}
		set(spec, "replicas", intNode(*in.Replicas))
	}
	for _, q := range []struct{ kind, resource, value string }{
		{"requests", "cpu", in.CPURequest}, {"limits", "cpu", in.CPULimit},
		{"requests", "memory", in.MemoryRequest}, {"limits", "memory", in.MemoryLimit},
	} {
		if q.value != "" {
			set(child(child(spec, "resources"), q.kind), q.resource, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: q.value})
		}
	}
	if a := in.Autoscaling; a != nil {
		if get(spec, "autoscaling") == nil && (a.MinReplicas == nil || a.MaxReplicas == nil) {
			return nil, nil, errors.New("turning autoscaling on needs both minReplicas and maxReplicas")
		}
		as := child(spec, "autoscaling")
		if a.MinReplicas != nil {
			set(as, "minReplicas", intNode(*a.MinReplicas))
		}
		if a.MaxReplicas != nil {
			set(as, "maxReplicas", intNode(*a.MaxReplicas))
		}
		if a.TargetCPUUtilizationPercentage != nil {
			set(as, "targetCPUUtilizationPercentage", intNode(*a.TargetCPUUtilizationPercentage))
		}
		// The autoscaler owns the count; a fixed one would be ignored.
		remove(spec, "replicas")
	}
	if doc, err = encode([]*yaml.Node{target}); err != nil {
		return nil, nil, err
	}
	if file, err = encode(docs); err != nil {
		return nil, nil, err
	}
	return file, doc, nil
}

func encode(docs []*yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for _, d := range docs {
		if err := enc.Encode(d); err != nil {
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func scalar(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// child returns the mapping at key, creating it (or replacing a null) if
// needed.
func child(m *yaml.Node, key string) *yaml.Node {
	if c := get(m, key); c != nil && c.Kind == yaml.MappingNode {
		return c
	}
	c := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	set(m, key, c)
	return c
}

func set(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			// Keep a comment on the old value.
			v.LineComment, v.HeadComment, v.FootComment = m.Content[i+1].LineComment, m.Content[i+1].HeadComment, m.Content[i+1].FootComment
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

func remove(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func intNode(v int32) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(int(v))}
}
