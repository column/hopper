package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// reflogDepth bounds how far back FindChange looks in HEAD's reflog.
const reflogDepth = 50

// Change is the work of the commits Base..Tip.
type Change struct {
	Base string
	Tip  string
}

func (c Change) String() string {
	return short(c.Base) + ".." + short(c.Tip)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// HeadChange is the work HEAD carries: from where it left origin's default
// branch to HEAD. Base and Tip are the same when it carries none.
func HeadChange(ctx context.Context, dir string) (Change, error) {
	return changeOf(ctx, dir, "HEAD")
}

func changeOf(ctx context.Context, dir, rev string) (Change, error) {
	head, err := OriginHead(ctx, dir)
	if err != nil {
		return Change{}, err
	}
	tip, err := Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return Change{}, err
	}
	base, err := Output(ctx, dir, "merge-base", head, tip)
	if err != nil {
		return Change{}, err
	}
	return Change{Base: base, Tip: tip}, nil
}

// CommitChange is commit's own work, from its first parent to it.
func CommitChange(ctx context.Context, dir, commit string) (Change, error) {
	if strings.HasPrefix(commit, "-") {
		return Change{}, fmt.Errorf("%q is not a commit", commit)
	}
	tip, err := Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
	if err != nil {
		return Change{}, err
	}
	base, err := Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", tip+"^1")
	if err != nil {
		return Change{}, err
	}
	return Change{Base: base, Tip: tip}, nil
}

// Diff is the change's unified diff, as DiffFromBase writes one.
func (c Change) Diff(ctx context.Context, dir string) ([]byte, error) {
	return Run(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", c.Base, c.Tip, "--")
}

// PatchID is the change's PatchID: the same for the same work on any base,
// unless the lines around it differ.
func (c Change) PatchID(ctx context.Context, dir string) (string, error) {
	diff, err := c.Diff(ctx, dir)
	if err != nil {
		return "", err
	}
	return PatchIDOf(ctx, dir, diff)
}

// Replays reports whether now is was replayed onto now's base with nothing
// resolved by hand: a three-way merge of was onto that base is clean and
// gives now's tree exactly. A rebase that only moved the lines around the
// work passes; a conflict, wherever its resolution put the work, does not.
func Replays(ctx context.Context, dir string, was, now Change) (bool, error) {
	out, err := Run(ctx, dir, "merge-tree", "--write-tree", "--merge-base="+was.Base, now.Base, was.Tip)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	merged, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	tree, err := Output(ctx, dir, "rev-parse", "--verify", now.Tip+"^{tree}")
	if err != nil {
		return false, err
	}
	return merged == tree, nil
}

// FindChange is the newest change in HEAD's recent reflog, measured from
// where it left origin's default branch, whose exact patch ID is patch: the
// work as it was before a rebase moved it.
func FindChange(ctx context.Context, dir, patch string) (Change, bool, error) {
	if patch == "" {
		return Change{}, false, nil
	}
	out, err := Output(ctx, dir, "log", "--walk-reflogs", "--format=%H", fmt.Sprintf("--max-count=%d", reflogDepth), "HEAD")
	if err != nil {
		return Change{}, false, err
	}
	seen := map[string]bool{}
	for _, sha := range strings.Fields(out) {
		if seen[sha] {
			continue
		}
		seen[sha] = true
		c, err := changeOf(ctx, dir, sha)
		if err != nil {
			return Change{}, false, err
		}
		if c.Base == c.Tip {
			continue
		}
		id, err := c.PatchID(ctx, dir)
		if err != nil {
			return Change{}, false, err
		}
		if id == patch {
			return c, true, nil
		}
	}
	return Change{}, false, nil
}

// RangeDiff is `git range-diff` of the commits of was against those of now.
func RangeDiff(ctx context.Context, dir string, was, now Change) ([]byte, error) {
	return Run(ctx, dir, "range-diff", "--no-color", "--creation-factor=100", was.Base+".."+was.Tip, now.Base+".."+now.Tip)
}

// Uncommitted reports whether the checkout at dir has a changed or untracked
// file.
func Uncommitted(ctx context.Context, dir string) (bool, error) {
	status, err := Output(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	return status != "", err
}

// UncommittedFiles are the changed and untracked files of the checkout at
// dir, with a rename's both paths.
func UncommittedFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := Run(ctx, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var files []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		files = append(files, f[3:])
		// A rename or copy is followed by the path it came from.
		if f[0] == 'R' || f[0] == 'C' {
			i++
			if i < len(fields) && fields[i] != "" {
				files = append(files, fields[i])
			}
		}
	}
	return files, nil
}
