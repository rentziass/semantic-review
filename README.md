# semantic-review

Review Git changes by Go symbols and file-local imports, grouped by package.
Includes a JSON CLI and a small Neovim view; the full Git diff stays available.

## Install

Requires Go 1.23+, Git, and Neovim 0.10+ for the view.

```sh
git clone https://github.com/rentziass/semantic-review.git ~/semantic-review
cd ~/semantic-review
go build -o bin/semantic-review ./cmd/semantic-review
```

The repository is private; authenticate with a GitHub account that has access.

## Use

In Neovim, from the repository you want to review:

```vim
:luafile ~/semantic-review/review.lua
:SemanticReview HEAD~1 HEAD
```

For a branch/PR-style review, choose the target ref explicitly (fetch it first
if needed): `:SemanticReviewPR origin/main` compares its merge base with `HEAD`
to `HEAD`. Use your repository's target branch; no branch name is assumed.

Select an entry, then `Enter` for its diff, `Tab` to toggle source, `o` to open
source, `gr` for references through your existing LSP, or `d` for the full diff.
Press `q` to close. Source navigation requires a clean file and the reviewed
head checked out.

For JSON instead:

```sh
~/semantic-review/bin/semantic-review -repo /path/to/repo HEAD~1 HEAD
```

Both revisions must be commits. Other file changes remain visible. Renames and
moves are not guessed; focused patches are for inspection, not staging.
Optional `-references` analyzes saved working-tree Go files, not review revisions
or unsaved buffers. It can use substantial memory; check `reference_analysis.status`
and each entry's reference status before treating an empty result as zero uses.
