package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

const tenLines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"

// branchChange commits body as f.txt on a branch off origin's main in the
// clone, and returns the change and its patch ID.
func branchChange(t *testing.T, o *gitorigin.Origin, body string) (Change, string) {
	t.Helper()
	ctx := context.Background()
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	o.Git(o.Clone, "checkout", "--quiet", "-B", "work", "origin/main")
	if err := os.WriteFile(filepath.Join(o.Clone, "f.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	approved, err := PatchID(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	o.Git(o.Clone, "commit", "--quiet", "-am", "work")
	c, err := HeadChange(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.PatchID(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	if id != approved {
		t.Fatalf("the committed change's patch ID %s is not the worktree's %s", id, approved)
	}
	return c, id
}

// rebased rebases the clone's branch onto origin's main and returns its
// change and patch ID.
func rebased(t *testing.T, o *gitorigin.Origin) (Change, string) {
	t.Helper()
	ctx := context.Background()
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	o.Git(o.Clone, "rebase", "--quiet", "origin/main")
	c, err := HeadChange(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.PatchID(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	return c, id
}

// resolve rebases the clone's branch onto origin's main, which must
// conflict, resolves f.txt as body, and returns the change.
func resolve(t *testing.T, o *gitorigin.Origin, body string) Change {
	t.Helper()
	ctx := context.Background()
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	if _, err := Run(ctx, o.Clone, "rebase", "origin/main"); err == nil {
		t.Fatal("the rebase did not conflict")
	}
	if err := os.WriteFile(filepath.Join(o.Clone, "f.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	o.Git(o.Clone, "add", "f.txt")
	o.Git(o.Clone, "-c", "core.editor=true", "rebase", "--continue")
	c, err := HeadChange(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func replays(t *testing.T, o *gitorigin.Origin, was, now Change) bool {
	t.Helper()
	ok, err := Replays(context.Background(), o.Clone, was, now)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestARebaseReplaysTheWorkUnlessAConflictWasResolved(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	o.Commit("main", "ten lines", map[string]string{"f.txt": tenLines})

	t.Run("a change elsewhere keeps the patch ID", func(t *testing.T) {
		was, id := branchChange(t, o, strings.Replace(tenLines, "2\n", "two\n", 1))
		o.Commit("main", "elsewhere", map[string]string{"other.txt": "o\n"})
		now, id2 := rebased(t, o)
		if now == was || id2 != id || !replays(t, o, was, now) {
			t.Errorf("rebased %s: %s, want %s's %s, replayed", now, id2, was, id)
		}
	})

	t.Run("a change beside the work moves the patch ID but replays", func(t *testing.T) {
		was, id := branchChange(t, o, strings.Replace(tenLines, "5\n", "five\n", 1))
		o.Commit("main", "beside", map[string]string{"f.txt": strings.Replace(tenLines, "7\n", "seven\n", 1)})
		now, id2 := rebased(t, o)
		if id2 == id || !replays(t, o, was, now) {
			t.Errorf("rebased beside: %s → %s, replays %v; want a new patch ID that replays", id, id2, replays(t, o, was, now))
		}
		o.Commit("main", "back", map[string]string{"f.txt": tenLines})
	})

	t.Run("a resolved conflict does not replay, and the reflog has the work as it was", func(t *testing.T) {
		was, id := branchChange(t, o, strings.Replace(tenLines, "9\n", "nine\n", 1))
		o.Commit("main", "conflict", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
		now := resolve(t, o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))
		if replays(t, o, was, now) {
			t.Error("a resolved conflict replays")
		}
		found, ok, err := FindChange(ctx, o.Clone, id)
		if err != nil || !ok || found != was {
			t.Fatalf("FindChange = %s, %v, %v; want %s", found, ok, err, was)
		}
		rd, err := RangeDiff(ctx, o.Clone, found, now)
		if err != nil || !strings.Contains(string(rd), "nine and NINE") {
			t.Errorf("range-diff = %s, %v; want the resolution in it", rd, err)
		}
		if _, ok, err := FindChange(ctx, o.Clone, "0000"); ok || err != nil {
			t.Errorf("FindChange of an unknown patch = %v, %v", ok, err)
		}
		o.Commit("main", "back", map[string]string{"f.txt": tenLines})
	})

	t.Run("a resolution that moves the edit to a section like it does not replay", func(t *testing.T) {
		sections := "[a]\ntimeout: 30\n\n[b]\ntimeout: 30\n"
		o.Commit("main", "sections", map[string]string{"f.txt": sections})
		was, _ := branchChange(t, o, strings.Replace(sections, "timeout: 30", "timeout: 60", 1))
		o.Commit("main", "a is 45", map[string]string{"f.txt": strings.Replace(sections, "timeout: 30", "timeout: 45", 1)})
		now := resolve(t, o, "[a]\ntimeout: 45\n\n[b]\ntimeout: 60\n")
		if replays(t, o, was, now) {
			t.Error("the edit moved to section b replays")
		}
	})
}

func TestCommitChange(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	sha := o.Commit("main", "add", map[string]string{"a.txt": "a\n"})
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	c, err := CommitChange(ctx, o.Clone, sha)
	if err != nil || c.Tip != sha || c.Base != o.Head(o.Clone, sha+"^") {
		t.Fatalf("CommitChange = %+v, %v", c, err)
	}
	exact, err := c.PatchID(ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	if want, err := CommitPatchID(ctx, o.Clone, sha); err != nil || exact != want {
		t.Errorf("patch ID = %s, want CommitPatchID's %s (%v)", exact, want, err)
	}
}
