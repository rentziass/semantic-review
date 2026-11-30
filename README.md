# semantic-review

Review Git changes by Go symbols and file-local imports, grouped by package.
Includes a JSON CLI, a local browser UI, and a small Neovim view; the full Git diff
stays available.

## Install

Requires Go 1.23+ and Git. The editor view also requires Neovim 0.10+.

```sh
git clone https://github.com/rentziass/semantic-review.git ~/semantic-review
cd ~/semantic-review
go build -o bin/semantic-review ./cmd/semantic-review
```

The repository is private; authenticate with a GitHub account that has access.

## Use

### Browser

After building, run this from the repository you want to review:

```sh
~/semantic-review/bin/semantic-review -web -repo "$PWD" HEAD~1 HEAD
```

Open the localhost URL printed in the terminal. The server listens only on
`127.0.0.1`, uses an available port by default (`-port 8080` chooses one), and
stops with Ctrl+C. No hosted service, frontend build, or external assets are used.

Browse changes by package, with imports first, then variables/constants, types,
functions/methods, and unmatched files. Search names or file paths and mark entries
reviewed. Choose **System**, **Light**, or **Dark** in the header; the theme choice
is remembered in this browser. Use **Unmatched / files** for file-level changes,
**Full diff** for the ordinary Git patch, and **Download patch** to save the
displayed patch. Focused patches are for inspection, not staging.
Review marks survive reloads in the same
browser tab; they do not modify the repository.

The browser shows an immutable snapshot of the two committed revisions. Base and
head locations refer to those revisions, not the current checkout. Restart with
different revisions to change the comparison. For a branch-style review, run
this from the reviewed repository with the branch to review checked out:

```sh
git fetch origin main
base=$(git merge-base origin/main HEAD)
~/semantic-review/bin/semantic-review -web -repo "$PWD" "$base" HEAD
```

Replace `main` with the review's target branch. This compares only changes since
the common ancestor; it does not switch branches or modify the working tree.
Browser source
navigation and reference analysis are not provided; `-references` remains a
JSON-only option. Binary and unsupported files stay accessible through file
entries and the full patch.

### Neovim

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

### JSON

```sh
~/semantic-review/bin/semantic-review -repo /path/to/repo HEAD~1 HEAD
```

Both revisions must be commits. Other file changes remain visible. Renames and
moves are not guessed; focused patches are for inspection, not staging.
Optional `-references` analyzes saved working-tree Go files, not review revisions
or unsaved buffers. It can use substantial memory; check `reference_analysis.status`
and each entry's reference status before treating an empty result as zero uses.
