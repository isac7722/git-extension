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
	Short: "Clean up stale branches",
	Long: `Remove branches that are gone from remote, merged, or local-only.
Select stale local branches to delete in parallel.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		gone, _ := cmd.Flags().GetBool("gone")
		merged, _ := cmd.Flags().GetBool("merged")
		local, _ := cmd.Flags().GetBool("local")
		all, _ := cmd.Flags().GetBool("all")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		force, _ := cmd.Flags().GetBool("force")

		// Default to all if no specific filter
		if !gone && !merged && !local {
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

		if len(candidates) == 0 {
			fmt.Println("✔ No stale branches found.")
			return nil
		}

		// Dry run: just display
		if dryRun {
			fmt.Printf("Found %d stale branch(es):\n", len(candidates))
			for _, b := range candidates {
				date := ""
				if b.Date != "" {
					date = fmt.Sprintf("  (%s)", b.Date)
				}
				fmt.Printf("  %s  [%s]%s\n", b.Name, b.Tag, date)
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
					Label:   b.Name,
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

		return deleteBranches(toDelete)
	},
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
			fmt.Fprintf(os.Stderr, "✗ Failed to delete %s: %v\n", branches[i].Name, err)
			continue
		}
		name := branches[i].Name
		if remaining[name] {
			if _, err := git.Run("config", "--local", "--remove-section", "branch."+name); err != nil {
				configErr = errors.Join(configErr, err)
			}
		}
		fmt.Fprintf(os.Stderr, "✔ Deleted %s\n", name)
		deleted++
	}
	fmt.Fprintf(os.Stderr, "\nDeleted %d branch(es).\n", deleted)
	if deleted != len(branches) {
		return errors.Join(configErr, fmt.Errorf("failed to delete %d branch(es)", len(branches)-deleted))
	}
	return configErr
}

func init() {
	Cmd.Flags().Bool("gone", false, "Only branches whose remote tracking is gone")
	Cmd.Flags().Bool("merged", false, "Only branches merged into default branch")
	Cmd.Flags().Bool("local", false, "Only branches with no upstream")
	Cmd.Flags().BoolP("all", "a", false, "All stale branches (default)")
	Cmd.Flags().Bool("dry-run", false, "Preview without deleting")
	Cmd.Flags().BoolP("force", "f", false, "Skip confirmation, delete all")
}
