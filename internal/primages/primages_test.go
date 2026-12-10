package primages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

func TestPublishPushesTheImagesToTheirOwnRefAndKeepsEarlierCommits(t *testing.T) {
	o := gitorigin.New(t)
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ref := Ref("t-1")
	images := []Image{{Title: "Before", Path: write("d-1.png", "one")}, {Title: "After: the list", Path: write("d-2.png", "two")}}

	first, names, err := Publish(ctx, o.Clone, ref, "images for t-1", images)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if strings.Join(names, " ") != "1-before.png 2-after-the-list.png" {
		t.Errorf("names = %v", names)
	}
	if got := o.Head(o.Bare, ref); got != first {
		t.Errorf("origin's %s = %s, want %s", ref, got, first)
	}
	if got := o.Git(o.Bare, "show", first+":2-after-the-list.png"); got != "two" {
		t.Errorf("after = %q", got)
	}
	if branches := o.Git(o.Bare, "branch", "--contains", first); branches != "" {
		t.Errorf("branches holding the images = %q, want none", branches)
	}
	if status := o.Git(o.Clone, "status", "--porcelain"); status != "" {
		t.Errorf("worktree changed: %q", status)
	}

	again, _, err := Publish(ctx, o.Clone, ref, "images for t-1", images)
	if err != nil || again != first {
		t.Errorf("same images again = %s, %v; want %s and no push", again, err, first)
	}

	images = append(images, Image{Title: "Error state", Path: write("d-3.png", "three")})
	second, _, err := Publish(ctx, o.Clone, ref, "images for t-1", images)
	if err != nil {
		t.Fatalf("publish again: %v", err)
	}
	if parent := o.Git(o.Bare, "rev-parse", second+"^"); parent != first {
		t.Errorf("parent = %s, want the first commit %s so its links keep working", parent, first)
	}
}

func TestPublishNeedsImages(t *testing.T) {
	if _, _, err := Publish(context.Background(), t.TempDir(), Ref("t-1"), "m", nil); err == nil {
		t.Error("published nothing without an error")
	}
}

func TestRepoURL(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/column/column.git":       "https://github.com/column/column",
		"https://x-access-token:abc@github.com/a/b":  "https://github.com/a/b",
		"git@github.com:column/hopper.git":           "https://github.com/column/hopper",
		"ssh://git@github.com/column/hopper.git":     "https://github.com/column/hopper",
		"github.com:column/hopper":                   "https://github.com/column/hopper",
		"https://gitlab.com/column/column.git":       "",
		"/tmp/origin.git":                            "",
		"https://github.com/column":                  "",
		"https://github.com/column/column/extra.git": "",
	} {
		got, err := RepoURL(remote)
		if want == "" {
			if err == nil {
				t.Errorf("RepoURL(%q) = %q, want an error", remote, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("RepoURL(%q) = %q, %v; want %q", remote, got, err, want)
		}
	}
}

func TestMarkdownLoadsEachImageFromTheCommit(t *testing.T) {
	images := []Image{{Title: "Before [old]", Path: "/d/1.png"}, {Title: "After", Path: "/d/2.png"}}
	got := Markdown("https://github.com/column/column", "abc", images, []string{"1-before-old.png", "2-after.png"})
	want := "![Before \\[old\\]](https://github.com/column/column/blob/abc/1-before-old.png?raw=true)\n\n" +
		"![After](https://github.com/column/column/blob/abc/2-after.png?raw=true)\n"
	if got != want {
		t.Errorf("markdown =\n%s\nwant\n%s", got, want)
	}
}

func TestNameIsAShortSlug(t *testing.T) {
	for title, want := range map[string]string{
		"":                        "3-image.jpg",
		"!!!":                     "3-image.jpg",
		"Queue — empty state":     "3-queue-empty-state.jpg",
		strings.Repeat("ab ", 30): "3-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-a.jpg",
	} {
		if got := Name(2, Image{Title: title, Path: "/d/x.JPG"}); got != want {
			t.Errorf("Name(%q) = %q, want %q", title, got, want)
		}
	}
}
