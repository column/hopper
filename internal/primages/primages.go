// Package primages pushes a task's images to origin so a PR's description
// can show them. They go to a ref of their own, never the PR's branch: a
// default clone does not fetch it, and pushing it starts no CI.
package primages

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/column/hopper/internal/git"
)

// Image is one image to publish: what the PR shows it as, and its file.
type Image struct {
	Title string
	Path  string
}

// Ref is where the task's images are pushed.
func Ref(taskID string) string { return "refs/hopper/images/" + taskID }

// Publish commits the images into a tree of their own, on top of what the
// ref holds on origin so earlier PR descriptions keep working, and pushes
// it. It returns the commit and each image's name in its tree. When origin
// has the same images already, nothing is pushed.
func Publish(ctx context.Context, dir, ref, message string, images []Image) (string, []string, error) {
	if len(images) == 0 {
		return "", nil, fmt.Errorf("no images to publish")
	}
	tip, err := remoteTip(ctx, dir, ref)
	if err != nil {
		return "", nil, err
	}
	if tip != "" {
		if _, err := git.Run(ctx, dir, "fetch", "--quiet", "--no-tags", "origin", "+"+ref+":"+ref); err != nil {
			return "", nil, err
		}
	}
	tree, names, err := writeTree(ctx, dir, images)
	if err != nil {
		return "", nil, err
	}
	if tip != "" {
		had, err := git.Output(ctx, dir, "rev-parse", tip+"^{tree}")
		if err != nil {
			return "", nil, err
		}
		if had == tree {
			return tip, names, nil
		}
	}
	args := []string{"commit-tree", tree, "-m", message}
	if tip != "" {
		args = append(args, "-p", tip)
	}
	commit, err := git.Output(ctx, dir, args...)
	if err != nil {
		return "", nil, err
	}
	if _, err := git.Run(ctx, dir, "push", "--quiet", "origin", commit+":"+ref); err != nil {
		return "", nil, err
	}
	return commit, names, nil
}

func remoteTip(ctx context.Context, dir, ref string) (string, error) {
	out, err := git.Output(ctx, dir, "ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return sha, nil
		}
	}
	return "", nil
}

// writeTree writes the images into a tree through an index of its own, so
// the worktree's index and files are untouched.
func writeTree(ctx context.Context, dir string, images []Image) (string, []string, error) {
	tmp, err := os.MkdirTemp("", "hopper-images-")
	if err != nil {
		return "", nil, fmt.Errorf("make a temp index: %w", err)
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	names := make([]string, 0, len(images))
	for i, img := range images {
		blob, err := git.Output(ctx, dir, "hash-object", "-w", "--", img.Path)
		if err != nil {
			return "", nil, err
		}
		name := Name(i, img)
		if _, err := git.RunEnv(ctx, dir, env, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name); err != nil {
			return "", nil, err
		}
		names = append(names, name)
	}
	out, err := git.RunEnv(ctx, dir, env, "write-tree")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(string(out)), names, nil
}

// Name is the image's file name in the tree: its place, then its title as a
// slug, then its file's extension.
func Name(i int, img Image) string {
	ext := filepath.Ext(img.Path)
	title := img.Title
	if strings.EqualFold(filepath.Ext(title), ext) {
		title = strings.TrimSuffix(title, filepath.Ext(title))
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "image"
	}
	return fmt.Sprintf("%d-%s%s", i+1, slug, strings.ToLower(ext))
}

// RepoURL is the GitHub web URL of the repository remote names.
func RepoURL(remote string) (string, error) {
	remote = strings.TrimSpace(remote)
	var host, path string
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if userHost, p, ok := strings.Cut(remote, ":"); ok && !strings.Contains(userHost, "/") {
		_, host, _ = strings.Cut(userHost, "@")
		if host == "" {
			host = userHost
		}
		path = p
	}
	if !strings.EqualFold(host, "github.com") {
		return "", fmt.Errorf("origin %q is not on GitHub", remote)
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if owner, repo, ok := strings.Cut(path, "/"); !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", fmt.Errorf("origin %q names no GitHub repository", remote)
	}
	return "https://github.com/" + path, nil
}

// Markdown is the images as the PR description shows them, one after
// another, each loaded from the commit by the reader's own GitHub login.
func Markdown(repoURL, commit string, images []Image, names []string) string {
	var b strings.Builder
	for i, img := range images {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "![%s](%s/blob/%s/%s?raw=true)\n", alt(img.Title), repoURL, commit, url.PathEscape(names[i]))
	}
	return b.String()
}

func alt(title string) string {
	r := strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "\n", " ", "\r", " ")
	return r.Replace(strings.TrimSpace(title))
}
