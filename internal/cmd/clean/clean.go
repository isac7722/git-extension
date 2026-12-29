package clean

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/isac7722/git-extension/internal/git"
	"github.com/isac7722/git-extension/internal/tui"
	"github.com/spf13/cobra"
)

// Cmd is the clean command.
var Cmd = &cobra.Command{
	Use:   "clean",
	Short: "Clean up local and origin branches",
	Long: `Select stale local branches and origin branches independently for parallel deletion.
Origin branches include unmerged work and require confirmation.
--gone, --merged, --local and --force apply to local branches only.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		gone, _ := cmd.Flags().GetBool("gone")
		merged, _ := cmd.Flags().GetBool("merged")
		local, _ := cmd.Flags().GetBool("local")
		remote, _ := cmd.Flags().GetBool("remote")
		all, _ := cmd.Flags().GetBool("all")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		force, _ := cmd.Flags().GetBool("force")

		// Default to all if no specific filter
		if !gone && !merged && !local && !remote {
			all = true
		}

		// Fetch and prune first
		fmt.Fprintf(os.Stderr, "Fetching and pruning...\n")
		if _, err := git.Run("fetch", "--prune"); err != nil {
			fmt.Fprintf(os.Stderr, "⚠ fetch --prune failed: %v\n", err)
		}

		// Show protected branches
		protectedList := git.ProtectedBranches()
		if len(protectedList) > 0 {
			fmt.Fprintf(os.Stderr, "ℹ Protected branches (skipped): %s\n", strings.Join(protectedList, ", "))
		}

		// Collect branches
		var candidates []git.BranchInfo
		seen := make(map[string]bool)

		addBranches := func(branches []git.BranchInfo, err error) {
			if err != nil {
				fmt.Fprintf(os.Stderr, "⚠ %v\n", err)
				return
			}
			for _, b := range branches {
				if seen[b.Name] {
					// Merge tags
					for i, c := range candidates {
						if c.Name == b.Name {
							candidates[i].Tag = c.Tag + "+" + b.Tag
							break
						}
					}
					continue
				}
				seen[b.Name] = true
				candidates = append(candidates, b)
			}
		}

		if all || gone {
			addBranches(git.GoneBranches())
		}
		if all || merged {
			addBranches(git.MergedBranches())
		}
		if all || local {
			addBranches(git.LocalOnlyBranches())
		}

		// Append separately so a local branch and its origin counterpart never merge.
		if remote || (all && !force) {
			branches, err := originBranches()
			if err != nil {
				if remote {
					return err
				}
				fmt.Fprintf(os.Stderr, "⚠ Skipping origin: %v\n", err)
			} else {
				candidates = append(candidates, branches...)
			}
		}

		if len(candidates) == 0 {
			fmt.Println("✔ No deletable branches found.")
			return nil
		}

		// Dry run: just display
		if dryRun {
			fmt.Printf("Found %d branch(es):\n", len(candidates))
			for _, b := range candidates {
				date := ""
				if b.Date != "" {
					date = fmt.Sprintf("  (%s)", b.Date)
				}
				fmt.Printf("  %s  [%s]%s\n", label(b), b.Tag, date)
			}
			return nil
		}

		// Determine which branches to delete
		var toDelete []git.BranchInfo

		if force {
			toDelete = candidates
		} else {
			// Interactive multi-select
			var items []tui.MultiItem
			for _, b := range candidates {
				hint := b.Tag
				if b.Date != "" {
					hint += "  " + b.Date
				}
				items = append(items, tui.MultiItem{
					Label:   label(b),
					Value:   b.Name,
					Hint:    hint,
					Checked: false,
				})
			}

			indices, err := tui.RunMultiSelector(items, "Select branches to delete:")
			if err != nil {
				return err
			}
			if indices == nil {
				fmt.Println("Cancelled.")
				return nil
			}

			for _, i := range indices {
				toDelete = append(toDelete, candidates[i])
			}
		}

		if len(toDelete) == 0 {
			fmt.Println("No branches selected.")
			return nil
		}

		var origins []string
		for _, b := range toDelete {
			if b.OriginOID != "" {
				origins = append(origins, label(b))
			}
		}
		if len(origins) > 0 {
			msg := fmt.Sprintf("Delete all %d selections, including %s?", len(toDelete), strings.Join(origins, ", "))
			ok, err := tui.RunConfirm(msg)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Println("Cancelled.")
				return nil
			}
		}
		return deleteBranches(toDelete)
	},
}

func label(b git.BranchInfo) string {
	if b.OriginOID != "" {
		return "origin/" + b.Name
	}
	return b.Name
}

// Query origin directly so stale tracking refs and limited fetch refspecs
// cannot change which remote branches are offered.
func originBranches() ([]git.BranchInfo, error) {
	out, err := git.Run("ls-remote", "--symref", "origin", "HEAD", "refs/heads/*")
	if err != nil {
		return nil, err
	}
	worktrees, err := git.ListWorktrees()
	if err != nil {
		return nil, err
	}
	skip := map[string]bool{"HEAD": true}
	for _, name := range git.ProtectedBranches() {
		skip[name] = true
	}
	for _, wt := range worktrees {
		skip[wt.Branch] = true
	}
	var branches []git.BranchInfo
	for line := range strings.SplitSeq(out, "\n") {
		value, ref, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if ref == "HEAD" && strings.HasPrefix(value, "ref: refs/heads/") {
			skip[strings.TrimPrefix(value, "ref: refs/heads/")] = true
			continue
		}
		name, head := strings.CutPrefix(ref, "refs/heads/")
		if head && !skip[name] {
			branches = append(branches, git.BranchInfo{Name: name, Tag: "remote", OriginOID: value})
		}
	}
	return branches, nil
}

func deleteBranches(branches []git.BranchInfo) error {
	// Keep Git subprocesses bounded and report results in selection order.
	errs := make([]error, len(branches))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(4, len(branches)) {
		workers.Go(func() {
			for i := range jobs {
				b := branches[i]
				if b.OriginOID != "" {
					// Refuse deletion if someone pushed after the selection was shown.
					ref := "refs/heads/" + b.Name
					lease := "--force-with-lease=" + ref + ":" + b.OriginOID
					_, errs[i] = git.Run("push", lease, "origin", ":"+ref)
					continue
				}
				errs[i] = git.DeleteBranch(b.Name, b.Tag != "merged")
			}
		})
	}
	for i := range branches {
		jobs <- i
	}
	close(jobs)
	workers.Wait()

	// Concurrent git branch processes can remove their refs successfully but
	// contend on .git/config while removing the associated branch sections.
	remaining, configErr := git.LocalBranchConfigSections()
	deleted := 0
	for i, err := range errs {
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ Failed to delete %s: %v\n", label(branches[i]), err)
			continue
		}
		name := branches[i].Name
		if branches[i].OriginOID == "" && remaining[name] {
			if _, err := git.Run("config", "--local", "--remove-section", "branch."+name); err != nil {
				configErr = errors.Join(configErr, err)
			}
		}
		fmt.Fprintf(os.Stderr, "✔ Deleted %s\n", label(branches[i]))
		deleted++
	}
	fmt.Fprintf(os.Stderr, "\nDeleted %d branch(es).\n", deleted)
	if deleted != len(branches) {
		return errors.Join(configErr, fmt.Errorf("failed to delete %d branch(es)", len(branches)-deleted))
	}
	return configErr
}

func init() {
	Cmd.Flags().Bool("remote", false, "Select branches on origin")
	Cmd.Flags().Bool("gone", false, "Only branches whose remote tracking is gone")
	Cmd.Flags().Bool("merged", false, "Only branches merged into default branch")
	Cmd.Flags().Bool("local", false, "Only branches with no upstream")
	Cmd.Flags().BoolP("all", "a", false, "Stale local branches and origin branches (default)")
	Cmd.Flags().Bool("dry-run", false, "Preview without deleting")
	Cmd.Flags().BoolP("force", "f", false, "Delete matching local branches without confirmation")
	Cmd.MarkFlagsMutuallyExclusive("remote", "force")
}
