package clean

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/isac7722/git-extension/internal/git"
)

func testRepo(t *testing.T) func(...string) string {
	t.Helper()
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
	return run
}

func TestParallelDeletionCleansTrackingConfig(t *testing.T) {
	run := testRepo(t)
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

func TestOriginDeletion(t *testing.T) {
	run := testRepo(t)
	run("init", "--bare", "-b", "trunk", "remote.git")
	run("remote", "add", "origin", "remote.git")
	run("switch", "-c", "current")
	run("worktree", "add", "-b", "busy", "other")
	run("config", "ge.protected-branches", "protected")
	run("push", "origin", "HEAD:trunk", "HEAD:protected", "HEAD:current", "HEAD:busy",
		"HEAD:topic/a", "HEAD:topic/b", "HEAD:changed", "HEAD:dev")
	run("branch", "--track", "topic/a", "origin/topic/a")
	run("tag", "topic/a")
	branches, err := originBranches()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range branches {
		names = append(names, label(b))
	}
	if strings.Join(names, ",") != "origin/changed,origin/topic/a,origin/topic/b" {
		t.Fatalf("unexpected candidates: %v", names)
	}

	run("-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-qm", "new tip")
	run("push", "origin", "HEAD:changed")
	if err := deleteBranches(branches); err == nil {
		t.Fatal("expected a stale lease failure")
	}
	if got := run("ls-remote", "--heads", "origin", "refs/heads/topic/*"); got != "" {
		t.Fatalf("remote topics remain: %s", got)
	}
	if run("--git-dir=remote.git", "rev-parse", "refs/heads/changed") != run("rev-parse", "HEAD") {
		t.Fatal("updated branch lost")
	}
	run("rev-parse", "--verify", "refs/heads/topic/a")
	if run("config", "branch.topic/a.remote") != "origin" {
		t.Fatal("local upstream config lost")
	}
}
