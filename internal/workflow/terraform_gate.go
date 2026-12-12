package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
)

// MessageTerraformPlan tells the coder its terraform change needs a plan of
// HEAD before it goes to review.
const MessageTerraformPlan store.MessageKind = "terraform_plan"

// planTailLimit is how much of a plan's output the reviewer's prompt holds.
const planTailLimit = 4096

// planCheck is what review knows of a task's terraform change: whether its
// diff touches terraform, and the successful plans of HEAD that cover it.
type planCheck struct {
	// Paths are the diff's paths under a terraform/ directory; none means
	// no plan is needed.
	Paths   []string
	Head    string
	Problem string
	// Plans are the newest successful plan of HEAD of each root the diff
	// changes, by root.
	Plans []foundPlan
}

type foundPlan struct {
	Run  string
	Step int
	Root string
	// Dirs are the root and every module directory in the repo it loads,
	// at HEAD: the changes the plan covers.
	Dirs []string
	// Output is the devbox file that holds the plan's full output, if it
	// was kept, and Tail the end of it as the run reported it.
	Output string
	Tail   string
}

func (c planCheck) needed() bool { return len(c.Paths) > 0 }

// checkPlan reads the worktree's diff and finds, among the task's runs, a
// successful terraform plan of HEAD of every root it changes, and of a root
// that loads each module it changes. It runs git and reads the worktree, so
// never in a transaction.
func (s *Service) checkPlan(ctx context.Context, t store.Task) (planCheck, error) {
	var c planCheck
	if t.Worktree == "" {
		return c, nil
	}
	committed, err := git.ChangedFiles(ctx, t.Worktree)
	if err != nil {
		return c, err
	}
	uncommitted, err := git.UncommittedFiles(ctx, t.Worktree)
	if err != nil {
		return c, err
	}
	c.Paths = terraformPaths(append(slices.Clone(committed), uncommitted...))
	if !c.needed() {
		return c, nil
	}
	if dirty := terraformPaths(uncommitted); len(dirty) > 0 {
		c.Problem = fmt.Sprintf("Your terraform changes are not all committed (%s). Commit and push them, plan HEAD on the bastion with a "+
			"terraform run of each root you changed, then ask for review again.", strings.Join(dirty, ", "))
		return c, nil
	}
	if c.Head, err = git.Output(ctx, t.Worktree, "rev-parse", "HEAD"); err != nil {
		return c, err
	}
	views, err := s.ListRuns(ctx, t.ID, time.Time{})
	if err != nil {
		return c, err
	}
	plans := s.plansOfHead(views, c.Head)
	for i := range plans {
		plans[i].Dirs = loadedDirs(t.Worktree, plans[i].Root)
	}
	var uncovered []string
	for _, p := range c.Paths {
		if !coveredBy(p, plans) {
			uncovered = append(uncovered, p)
		}
	}
	for _, p := range plans {
		if slices.ContainsFunc(c.Paths, p.covers) {
			c.Plans = append(c.Plans, p)
		}
	}
	if len(uncovered) > 0 {
		c.Problem = fmt.Sprintf("Your diff changes terraform, and no successful terraform plan of HEAD %s covers %s. Push HEAD, plan each "+
			"root they are in on the bastion with a terraform run (target.ref %s; for a module, a root that loads it), then ask for "+
			"review again.", shortSHA(c.Head), strings.Join(uncovered, ", "), c.Head)
	}
	return c, nil
}

// plansOfHead are the newest succeeded terraform plan of head of each root,
// in root order.
func (s *Service) plansOfHead(views []RunView, head string) []foundPlan {
	byRoot := map[string]foundPlan{}
	for _, v := range views {
		for i, step := range v.Run.Steps {
			if step.TerraformMode() != run.TerraformPlan || step.Target.Ref != head || i >= len(v.Steps) {
				continue
			}
			st := v.Steps[i]
			if st.State != store.RunSucceeded {
				continue
			}
			p := foundPlan{Run: v.ID, Step: st.Step, Root: step.Target.Root, Tail: st.Summary}
			if s.runsDir != "" {
				path := s.runFilePath(v.ID, st.Step, RunFileOutput)
				if _, err := os.Stat(path); err == nil {
					p.Output = path
				}
			}
			byRoot[p.Root] = p
		}
	}
	plans := slices.Collect(maps.Values(byRoot))
	slices.SortFunc(plans, func(a, b foundPlan) int { return strings.Compare(a.Root, b.Root) })
	return plans
}

// coveredBy is whether a plan of HEAD covers a changed path.
func coveredBy(path string, plans []foundPlan) bool {
	return slices.ContainsFunc(plans, func(p foundPlan) bool { return p.covers(path) })
}

// covers is whether the plan read path: it is in the root, or in a module
// the root loads.
func (p foundPlan) covers(path string) bool {
	return slices.ContainsFunc(p.Dirs, func(dir string) bool { return inDir(path, dir) })
}

func inDir(path, dir string) bool { return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/") }

// loadedDirs are root and the module directories in the repo it loads, by
// the local source paths of its module blocks, at any depth, as the
// worktree has them.
func loadedDirs(worktree, root string) []string {
	seen := map[string]bool{}
	queue := []string{path.Clean(root)}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		if seen[dir] || dir == ".." || strings.HasPrefix(dir, "../") {
			continue
		}
		seen[dir] = true
		entries, err := os.ReadDir(filepath.Join(worktree, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(dir), e.Name()))
			if err != nil {
				continue
			}
			for _, src := range moduleSources(string(data)) {
				if strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") {
					queue = append(queue, path.Join(dir, src))
				}
			}
		}
	}
	dirs := slices.Collect(maps.Keys(seen))
	slices.Sort(dirs)
	return dirs
}

// terraformPaths are the paths in a terraform directory.
func terraformPaths(paths []string) []string {
	var tf []string
	for _, p := range paths {
		if strings.HasPrefix(p, "terraform/") || strings.Contains(p, "/terraform/") {
			tf = append(tf, p)
		}
	}
	slices.Sort(tf)
	return slices.Compact(tf)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// roots are the roots c's plans planned.
func (c planCheck) roots() string {
	roots := make([]string, len(c.Plans))
	for i, p := range c.Plans {
		roots[i] = p.Root
	}
	return strings.Join(roots, ", ")
}

// forReviewer is what the reviewer's prompt says of the plans.
func (c planCheck) forReviewer() string {
	if !c.needed() {
		return ""
	}
	if c.Problem != "" {
		return "\n\nThe diff changes terraform, and the successful terraform plans of its HEAD do not cover it. Say so in your verdict."
	}
	text := fmt.Sprintf("\n\nThe diff changes terraform. These plans of HEAD %s ran on the bastion; check they do what the diff means "+
		"and nothing else.", shortSHA(c.Head))
	tail := planTailLimit / len(c.Plans)
	for _, p := range c.Plans {
		text += fmt.Sprintf("\n\nRun %s planned %s.", p.Run, p.Root)
		if p.Output != "" {
			text += " Its full output is in " + p.Output + "."
		}
		if end := run.Tail(p.Tail, tail); end != "" {
			text += " The end of it:\n\n" + indent(end)
		}
	}
	return text
}

// planMarkdown is the plans as a doc on Ben's review card.
func (c planCheck) planMarkdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Terraform plan of %s\n\nThe plans of `%s` on the bastion.\n", c.roots(), c.Head)
	for _, p := range c.Plans {
		fmt.Fprintf(&b, "\n## %s\n\nRun %s.\n\n", p.Root, p.Run)
		output := p.Tail
		if p.Output != "" {
			if data, err := os.ReadFile(p.Output); err == nil {
				output = string(data)
			}
		}
		b.WriteString("```\n" + strings.ReplaceAll(output, "```", "` ` `") + "\n```\n")
	}
	return b.String()
}

// holdForPlan keeps a terraform change out of review until plans of HEAD
// cover it, and reports whether it did. The coder hears the problem once;
// if its turn ends again with the same problem, Ben gets a question.
func (s *Service) holdForPlan(
	ctx context.Context,
	t store.Task,
	c planCheck,
) (bool, error) {
	if c.Problem == "" {
		return false, nil
	}
	s.mu.Lock()
	told := s.planNudges[t.ID] == c.Problem
	s.planNudges[t.ID] = c.Problem
	s.mu.Unlock()
	tk := s.ticketFor(ctx, t)
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		if told {
			_, err := raiseOnce(ctx, tx, t.ID, request.Question{
				Text: request.QuestionWithin(fmt.Sprintf("The terraform change of %s has no plan of HEAD %s covering it, "+
					"so hopper holds it out of review. The coder was told and ended its turn again.", tk.name(), shortSHA(c.Head))),
				Options: []string{"Plan it on the bastion", "Tell me why you cannot"},
				Context: request.ContextWithin(c.Problem),
			})
			return err
		}
		return s.Queue(ctx, tx, store.Message{
			TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageTerraformPlan,
			Body: "hopper did not send your work to review. " + c.Problem +
				" It stays out of review until then; if you cannot plan it, ask Ben with hopper ask.",
		})
	})
	if err != nil {
		return false, err
	}
	slog.Info("held a terraform change from review until plans of HEAD cover it", "task", t.ID, "head", c.Head, "asked_ben", told)
	return true, nil
}

// taskPlan is checkPlan of the task by its ID.
func (s *Service) taskPlan(ctx context.Context, taskID string) (planCheck, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return planCheck{}, err
	}
	return s.checkPlan(ctx, *t)
}
