package git

import (
	"fmt"
	"strings"
)

// BranchEntry holds branch metadata for the branch switcher.
type BranchEntry struct {
	Name       string
	IsLocal    bool // exists in refs/heads/
	IsRemote   bool // exists in refs/remotes/origin/
	IsCurrent  bool
	IsWorktree bool   // checked out in another worktree
	Date       string // relative date (e.g., "3 days ago")
}

// AllBranches returns all local and remote branches sorted for the interactive switcher.
// Order: current → local+remote → local-only → remote-only (each group by committerdate).
func AllBranches() ([]BranchEntry, error) {
	current, _ := CurrentBranch()
	wtBranches := worktreeBranches()

	// Local branches with upstream info
	localOut, err := Run("for-each-ref", "--format=%(refname:short)\t%(upstream)\t%(committerdate:relative)", "--sort=-committerdate", "refs/heads/")
	if err != nil {
		return nil, err
	}

	localSet, currentEntry, localRemote, localOnly := parseLocalBranches(localOut, current, wtBranches)

	// Remote branches (only those not already local)
	remoteOut, _ := Run("for-each-ref", "--format=%(refname:short)\t%(committerdate:relative)", "--sort=-committerdate", "refs/remotes/origin/")
	remoteOnly := parseRemoteBranches(remoteOut, localSet)

	// Assemble: current → local+remote → local-only → remote-only
	var result []BranchEntry
	if currentEntry != nil {
		result = append(result, *currentEntry)
	}
	result = append(result, localRemote...)
	result = append(result, localOnly...)
	result = append(result, remoteOnly...)

	return result, nil
}

func parseLocalBranches(output, current string, wtBranches map[string]bool) (localSet map[string]bool, currentEntry *BranchEntry, localRemote, localOnly []BranchEntry) {
	localSet = make(map[string]bool)
	for _, line := range strings.Split(output, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		name := parts[0]
		upstream := ""
		date := ""
		if len(parts) > 1 {
			upstream = parts[1]
		}
		if len(parts) > 2 {
			date = parts[2]
		}
		localSet[name] = true

		entry := BranchEntry{
			Name:       name,
			IsLocal:    true,
			IsRemote:   upstream != "",
			IsCurrent:  name == current,
			IsWorktree: wtBranches[name] && name != current,
			Date:       date,
		}

		if entry.IsCurrent {
			currentEntry = &entry
		} else if entry.IsRemote {
			localRemote = append(localRemote, entry)
		} else {
			localOnly = append(localOnly, entry)
		}
	}
	return
}

func parseRemoteBranches(output string, localSet map[string]bool) []BranchEntry {
	var remoteOnly []BranchEntry
	for _, line := range strings.Split(output, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		fullName := parts[0]
		date := ""
		if len(parts) > 1 {
			date = parts[1]
		}
		name := strings.TrimPrefix(fullName, "origin/")
		if name == "HEAD" || name == fullName || localSet[name] {
			continue
		}
		remoteOnly = append(remoteOnly, BranchEntry{
			Name:     name,
			IsRemote: true,
			Date:     date,
		})
	}
	return remoteOnly
}

// BranchInfo holds branch metadata for clean command.
type BranchInfo struct {
	OriginOID string // Expected tip for an origin deletion. Empty for local branches.
	Name      string
	Tag       string // "gone", "merged", "local", "gone+merged"
	Date      string // last commit date
}

// CurrentBranch returns the current branch name.
func CurrentBranch() (string, error) {
	return Run("rev-parse", "--abbrev-ref", "HEAD")
}

// DefaultBranch detects the default branch (main/master).
func DefaultBranch() string {
	// Try origin/HEAD
	out, err := Run("symbolic-ref", "refs/remotes/origin/HEAD")
	if err == nil {
		parts := strings.Split(out, "/")
		return parts[len(parts)-1]
	}
	// Fallback: check if main exists
	if _, err := Run("rev-parse", "--verify", "refs/heads/main"); err == nil {
		return "main"
	}
	return "master"
}

// defaultProtected is the built-in list of protected branch names.
var defaultProtected = []string{"main", "prod", "stg", "dev"}

// DefaultProtectedBranches returns the built-in default protected branch names,
// excluding any that appear in the exclude-defaults list.
func DefaultProtectedBranches() []string {
	excluded := excludedDefaultSet()
	var result []string
	for _, b := range defaultProtected {
		if !excluded[b] {
			result = append(result, b)
		}
	}
	return result
}

// AllDefaultProtectedBranches returns all built-in defaults without filtering.
func AllDefaultProtectedBranches() []string {
	return append([]string{}, defaultProtected...)
}

// ExcludedDefaultBranches returns the list of default branches excluded by the user.
func ExcludedDefaultBranches() []string {
	raw, err := GetConfig("ge.protected-branches.exclude-defaults")
	if err != nil || raw == "" {
		return nil
	}
	var result []string
	for _, b := range strings.Split(raw, ",") {
		b = strings.TrimSpace(b)
		if b != "" {
			result = append(result, b)
		}
	}
	return result
}

func excludedDefaultSet() map[string]bool {
	m := make(map[string]bool)
	for _, b := range ExcludedDefaultBranches() {
		m[b] = true
	}
	return m
}

// IsDefaultProtected checks if a branch is in the built-in default list (regardless of exclusion).
func IsDefaultProtected(branch string) bool {
	for _, b := range defaultProtected {
		if branch == b {
			return true
		}
	}
	return false
}

// ExcludeDefaultBranch adds a default branch to the exclude list.
func ExcludeDefaultBranch(name string, global bool) error {
	existing := ExcludedDefaultBranches()
	for _, b := range existing {
		if b == name {
			return nil // already excluded
		}
	}
	newList := append(existing, name)
	value := strings.Join(newList, ",")
	if global {
		return SetConfigGlobal("ge.protected-branches.exclude-defaults", value)
	}
	return SetConfigLocal("ge.protected-branches.exclude-defaults", value)
}

// RestoreDefaultBranch removes a default branch from the exclude list.
func RestoreDefaultBranch(name string, global bool) error {
	existing := ExcludedDefaultBranches()
	var remaining []string
	found := false
	for _, b := range existing {
		if b == name {
			found = true
			continue
		}
		remaining = append(remaining, b)
	}
	if !found {
		return nil
	}
	if len(remaining) == 0 {
		if global {
			return UnsetConfigGlobal("ge.protected-branches.exclude-defaults")
		}
		return UnsetConfigLocal("ge.protected-branches.exclude-defaults")
	}
	value := strings.Join(remaining, ",")
	if global {
		return SetConfigGlobal("ge.protected-branches.exclude-defaults", value)
	}
	return SetConfigLocal("ge.protected-branches.exclude-defaults", value)
}

// CustomProtectedBranches returns user-configured protected branch names.
func CustomProtectedBranches() []string {
	custom, err := GetConfig("ge.protected-branches")
	if err != nil || custom == "" {
		// Fallback: read legacy config key
		custom, err = GetConfig("ge.clean.protected")
		if err != nil || custom == "" {
			return nil
		}
	}

	var branches []string
	for _, b := range strings.Split(custom, ",") {
		b = strings.TrimSpace(b)
		if b != "" {
			branches = append(branches, b)
		}
	}
	return branches
}

// ProtectedBranches returns the list of protected branch names.
func ProtectedBranches() []string {
	protected := DefaultProtectedBranches()
	protected = append(protected, CustomProtectedBranches()...)
	return protected
}

// IsProtected checks if a branch name is in the protected list.
func IsProtected(branch string) bool {
	for _, p := range ProtectedBranches() {
		if branch == p {
			return true
		}
	}
	return false
}

// GoneBranches returns branches whose upstream tracking is gone.
func GoneBranches() ([]BranchInfo, error) {
	out, err := Run("for-each-ref", "--format=%(refname:short) %(upstream:track)", "refs/heads/")
	if err != nil {
		return nil, err
	}

	current, _ := CurrentBranch()
	wtBranches := worktreeBranches()
	var branches []BranchInfo
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "[gone]") {
			continue
		}
		name := strings.Fields(line)[0]
		if name == current || IsProtected(name) {
			continue
		}
		if wtBranches[name] {
			continue
		}
		date := branchDate(name)
		branches = append(branches, BranchInfo{Name: name, Tag: "gone", Date: date})
	}
	return branches, nil
}

// MergedBranches returns branches merged into the default branch.
func MergedBranches() ([]BranchInfo, error) {
	def := DefaultBranch()
	out, err := Run("branch", "--merged", def)
	if err != nil {
		return nil, err
	}

	current, _ := CurrentBranch()
	wtBranches := worktreeBranches()
	var branches []BranchInfo
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		name = strings.TrimPrefix(name, "* ")
		name = strings.TrimPrefix(name, "+ ")
		if name == "" || name == current || IsProtected(name) {
			continue
		}
		if wtBranches[name] {
			continue
		}
		date := branchDate(name)
		branches = append(branches, BranchInfo{Name: name, Tag: "merged", Date: date})
	}
	return branches, nil
}

// LocalOnlyBranches returns branches with no upstream tracking.
func LocalOnlyBranches() ([]BranchInfo, error) {
	out, err := Run("for-each-ref", "--format=%(refname:short) %(upstream)", "refs/heads/")
	if err != nil {
		return nil, err
	}

	current, _ := CurrentBranch()
	wtBranches := worktreeBranches()
	var branches []BranchInfo
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		hasUpstream := len(fields) > 1 && fields[1] != ""
		if hasUpstream || name == current || IsProtected(name) {
			continue
		}
		if wtBranches[name] {
			continue
		}
		date := branchDate(name)
		branches = append(branches, BranchInfo{Name: name, Tag: "local", Date: date})
	}
	return branches, nil
}

// DeleteBranch deletes a local branch. Use force for unmerged branches.
func DeleteBranch(name string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := Run("branch", flag, name)
	return err
}

// HasRemoteBranch checks if a branch exists on origin.
func HasRemoteBranch(name string) bool {
	_, err := Run("rev-parse", "--verify", "refs/remotes/origin/"+name)
	return err == nil
}

// DeleteBranchFull deletes a branch locally and/or remotely.
// Returns (deletedLocal, deletedRemote, error).
func DeleteBranchFull(name string) (bool, bool, error) {
	var deletedLocal, deletedRemote bool

	// Delete local if exists
	if _, err := Run("rev-parse", "--verify", "refs/heads/"+name); err == nil {
		if err := DeleteBranch(name, true); err != nil {
			return false, false, fmt.Errorf("failed to delete local branch '%s': %w", name, err)
		}
		deletedLocal = true
	}

	// Delete remote if exists
	if HasRemoteBranch(name) {
		if _, err := Run("push", "origin", "--delete", name); err != nil {
			return deletedLocal, false, fmt.Errorf("failed to delete remote branch '%s': %w", name, err)
		}
		deletedRemote = true
	}

	if !deletedLocal && !deletedRemote {
		return false, false, fmt.Errorf("branch '%s' not found", name)
	}

	return deletedLocal, deletedRemote, nil
}

// worktreeBranches returns a set of branch names checked out in worktrees.
func worktreeBranches() map[string]bool {
	wts, err := ListWorktrees()
	if err != nil {
		return nil
	}
	m := make(map[string]bool)
	for _, wt := range wts {
		if wt.Branch != "" {
			m[wt.Branch] = true
		}
	}
	return m
}

func branchDate(name string) string {
	out, err := Run("log", "-1", "--format=%cr", name)
	if err != nil {
		return ""
	}
	return out
}

// LocalBranchConfigSections lists branch names with repository-local settings.
func LocalBranchConfigSections() (map[string]bool, error) {
	out, err := Run("config", "--local", "--null", "--name-only", "--list")
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool)
	for key := range strings.SplitSeq(out, "\x00") {
		if rest, ok := strings.CutPrefix(key, "branch."); ok {
			if dot := strings.LastIndexByte(rest, '.'); dot > 0 {
				names[rest[:dot]] = true
			}
		}
	}
	return names, nil
}
