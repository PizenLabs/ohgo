package main

import (
	"github.com/PizenLabs/ohgo/internal/startup"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// gitStatusOf projects one measured repository state into the chrome fields.
func gitStatusOf(git startup.GitState) tui.GitStatus {
	branch, status := git.BranchStatus()
	return tui.GitStatus{
		Branch:    branch,
		Status:    status,
		Staged:    git.Summary.Staged,
		Modified:  git.Summary.Unstaged,
		Untracked: git.Summary.Untracked,
		Known:     git.Known,
	}
}

// gitStatusReader builds the on-demand repository reader behind the workspace
// footer. It reuses startup.DescribeGit, so the footer refresh measures the
// same branch and counts the startup snapshot publishes.
func gitStatusReader(root string) func() tui.GitStatus {
	return func() tui.GitStatus {
		return gitStatusOf(startup.DescribeGit(root))
	}
}
