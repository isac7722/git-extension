package clean

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/isac7722/git-extension/internal/git"
)

func TestParallelDeletionCleansTrackingConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-qm", "base")
	run("branch", "--track", "keep", "main")
	var branches []git.BranchInfo
	for i := range 24 {
		name := fmt.Sprintf("topic.%d", i)
		run("branch", "--track", name, "main")
		branches = append(branches, git.BranchInfo{Name: name, Tag: "merged"})
	}
	run("pack-refs", "--all")
	if err := deleteBranches(branches); err != nil {
		t.Fatal(err)
	}
	if got := run("branch", "--format=%(refname:short)"); got != "keep\nmain" {
		t.Fatalf("remaining branches: %s", got)
	}
	if got := run("config", "--local", "--name-only", "--get-regexp", "^branch\\."); got != "branch.keep.remote\nbranch.keep.merge" {
		t.Fatalf("remaining branch settings: %s", got)
	}
}
