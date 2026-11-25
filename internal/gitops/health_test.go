package gitops

import (
	"os"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func TestApplicationHealth(t *testing.T) {
	script, err := os.ReadFile("../../deploy/argocd/health.lua")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, object, want string }{
		{"missing generation", `{metadata={},status={conditions={{type="Ready",status="True"}}}}`, "Progressing"},
		{"missing status", `{metadata={generation=2}}`, "Progressing"},
		{"stale status", `{metadata={generation=2},status={observedGeneration=1,conditions={{type="Ready",status="True",observedGeneration=1}}}}`, "Progressing"},
		{"stale condition", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="True",observedGeneration=1}}}}`, "Progressing"},
		{"ready", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="True",observedGeneration=2}}}}`, "Healthy"},
		{"scaled to zero", `{metadata={generation=2},spec={replicas=0},status={observedGeneration=2,readyReplicas=0,conditions={{type="Ready",status="True",observedGeneration=2}}}}`, "Healthy"},
		{"invalid spec", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="False",reason="InvalidSpec",observedGeneration=2}}}}`, "Degraded"},
		{"API failure", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="False",reason="ReconcileFailed",observedGeneration=2}}}}`, "Degraded"},
		{"failed rollout", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="False",reason="RolloutFailed",observedGeneration=2}}}}`, "Degraded"},
		{"rolling out", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="False",reason="Progressing",observedGeneration=2}}}}`, "Progressing"},
		{"unknown readiness", `{metadata={generation=2},status={observedGeneration=2,conditions={{type="Ready",status="Unknown",observedGeneration=2}}}}`, "Progressing"},
		{"deleting", `{metadata={generation=2,deletionTimestamp="now"},status={observedGeneration=2,conditions={{type="Ready",status="True",observedGeneration=2}}}}`, "Progressing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := lua.NewState()
			defer state.Close()
			if err := state.DoString("obj = " + tc.object); err != nil {
				t.Fatal(err)
			}
			if err := state.DoString(string(script)); err != nil {
				t.Fatal(err)
			}
			result, ok := state.Get(-1).(*lua.LTable)
			if !ok {
				t.Fatal("health script must return a table")
			}
			if got := result.RawGetString("status").String(); got != tc.want {
				t.Fatalf("got %s; want %s", got, tc.want)
			}
		})
	}
}
