package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestReleaseWorkflowPublishesOnlyAfterValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On   map[string]any `yaml:"on"`
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				If   string            `yaml:"if"`
				Run  string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	if _, ok := workflow.On["workflow_dispatch"]; !ok || len(workflow.On) != 1 {
		t.Fatalf("release must be started manually, before publication: %v", workflow.On)
	}

	steps := workflow.Jobs["release"].Steps
	checkout, ci, verify, smoke, publish := -1, -1, -1, -1, -1
	for i, step := range steps {
		switch {
		case strings.HasPrefix(step.Uses, "actions/checkout@"):
			if step.With["ref"] != "${{ github.sha }}" {
				t.Fatal("release checkout must pin the dispatch SHA")
			}
			checkout = i
		case strings.Contains(step.Run, "workflows/ci.yml/runs?head_sha=$GITHUB_SHA&status=success"):
			ci = i
		case strings.Contains(step.Run, "make dist-verify"):
			verify = i
		case strings.Contains(step.Run, "validate --json"):
			smoke = i
		case strings.Contains(step.Run, "scripts/publish-release.sh publish"):
			publish = i
		}
	}
	if checkout < 0 || checkout >= ci || ci >= verify || verify >= smoke || smoke >= publish || publish != len(steps)-2 {
		t.Fatal("the release must verify CI and artifacts before publishing, with only cleanup after publication")
	}
	cleanup := steps[publish+1]
	if cleanup.If != "failure() || cancelled()" || !strings.Contains(cleanup.Run, "scripts/publish-release.sh cleanup") {
		t.Fatal("failure and cancellation must reach draft cleanup")
	}
}
