package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fake API locks published releases and reports only successfully uploaded
// assets. The script runs unchanged, including cleanup in a separate process.
const fakeGitHub = `#!/usr/bin/env bash
set -eu
repo="repos/$GITHUB_REPOSITORY"
draft="$RUNNER_TEMP/server-draft"
assets="$RUNNER_TEMP/server-assets"
case "$*" in
  *'/git/matching-refs/'*)
    if [[ "$SCENARIO" == tag-exists ]]; then echo "refs/tags/$VERSION"; fi
    ;;
  *'--method POST'*)
    [[ "$*" == *"$repo/releases "* && "$*" == *"target_commitish=$GITHUB_SHA "* && "$*" == *"-F draft=true -F prerelease=$PRERELEASE "* ]]
    touch "$draft"
    echo 19
    ;;
  *'--method PATCH'*)
    [[ "$*" == *"$repo/releases/19 -f tag_name=$VERSION -f target_commitish=$GITHUB_SHA -F draft=false"* ]]
    [[ -f "$draft" && -e "$RUNNER_TEMP/svibe-draft-id.publishing" ]]
    [[ $(wc -l < "$assets") -eq 7 ]]
    if [[ "$SCENARIO" == publish-error ]]; then exit 1; fi
    rm "$draft"
    touch "$RUNNER_TEMP/server-published"
    ;;
  *'--method DELETE'*)
    [[ "$*" == *"$repo/releases/19 --silent"* && ! -e "$RUNNER_TEMP/server-published" ]]
    rm "$draft"
    ;;
  *'/releases/19/assets '*)
    if [[ "$SCENARIO" != missing-asset ]]; then cat "$assets"; fi
    ;;
  *'/releases/19 '*)
    [[ -f "$draft" ]]
    printf 'true\t%s\t%s\t%s\n' "$VERSION" "$GITHUB_SHA" "$PRERELEASE"
    ;;
  *'/releases?'*)
    if [[ "$SCENARIO" == existing-draft ]]; then
      echo "$VERSION"
    elif [[ "$*" == *'.id == 19'* && -f "$draft" ]]; then
      printf 'true\t%s\t%s\n' "$VERSION" "$GITHUB_SHA"
    elif [[ "$*" == *'.id == 19'* && -f "$RUNNER_TEMP/server-published" ]]; then
      printf 'false\t%s\t%s\n' "$VERSION" "$GITHUB_SHA"
    fi
    ;;
  *) exit 64 ;;
esac
`

const fakeUpload = `#!/usr/bin/env bash
set -eu
[[ -f "$RUNNER_TEMP/server-draft" && ! -e "$RUNNER_TEMP/server-published" ]]
[[ "$*" == *"https://uploads.github.com/repos/$GITHUB_REPOSITORY/releases/19/assets" ]]
if [[ "$SCENARIO" == upload-error ]]; then exit 1; fi
while [[ $# -gt 0 ]]; do
  if [[ "$1" == --url-query ]]; then
    printf '%s\n' "${2#name=}" >> "$RUNNER_TEMP/server-assets"
    exit
  fi
  shift
done
exit 64
`

func TestPublishImmutableRelease(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash is required for release automation")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "publish-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, scenario, prerelease string
		published, retained        bool
	}{
		{name: "immutable release", published: true},
		{name: "missing remote asset", scenario: "missing-asset"},
		{name: "upload failure rolls back only the draft", scenario: "upload-error"},
		{name: "failed prerelease retains the draft", scenario: "upload-error", prerelease: "true", retained: true},
		{name: "unknown publication outcome retains the draft", scenario: "publish-error", retained: true},
		{name: "existing release or draft", scenario: "existing-draft"},
		{name: "existing tag", scenario: "tag-exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("gh", fakeGitHub, 0o755)
			write("curl", fakeUpload, 0o755)
			if err := os.Mkdir(filepath.Join(dir, "dist"), 0o755); err != nil {
				t.Fatal(err)
			}
			version := "0.2.1"
			for _, platform := range []string{
				"linux_amd64.tar.gz", "linux_arm64.tar.gz", "darwin_amd64.tar.gz",
				"darwin_arm64.tar.gz", "windows_amd64.zip", "windows_arm64.zip",
			} {
				write("dist/svibe_"+version+"_"+platform, "asset\n", 0o644)
			}
			write("dist/checksums.txt", "checksums\n", 0o644)
			prerelease := tc.prerelease
			if prerelease == "" {
				prerelease = "false"
			}
			run := func(action string) (string, error) {
				t.Helper()
				cmd := exec.Command(bash, script, action)
				cmd.Dir = dir
				cmd.Env = append(cmd.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
					"GITHUB_REPOSITORY=example/project", "GITHUB_SHA="+strings.Repeat("a", 40), "GH_TOKEN=fake",
					"VERSION="+version, "RUNNER_TEMP="+dir, "PRERELEASE="+prerelease, "SCENARIO="+tc.scenario)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			if out, err := run("publish"); (err == nil) != tc.published {
				t.Fatalf("publish = %v\n%s", err, out)
			}
			// Also run cleanup after success to simulate cancellation while GitHub
			// has already committed publication. It must never delete the release.
			for range 2 {
				if out, err := run("cleanup"); err != nil {
					t.Fatalf("cleanup: %v\n%s", err, out)
				}
			}
			for file, want := range map[string]bool{"server-draft": tc.retained, "server-published": tc.published} {
				_, err := os.Stat(filepath.Join(dir, file))
				if (err == nil) != want {
					t.Errorf("%s: stat = %v, want present = %v", file, err, want)
				}
			}
			if tc.scenario == "existing-draft" || tc.scenario == "tag-exists" {
				if _, err := os.Stat(filepath.Join(dir, "svibe-draft-id")); !os.IsNotExist(err) {
					t.Fatalf("existing version was used: %v", err)
				}
			}
		})
	}
}
