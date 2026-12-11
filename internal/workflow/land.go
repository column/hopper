package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const MessageLand store.MessageKind = "land"

var commitID = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// landRepo is the task's repo when it lands on main rather than through a PR.
// A task with a PR goes through it, whatever its repo.
func (s *Service) landRepo(t store.Task) (config.Repo, bool) {
	repo, ok := s.config().Repo(cmp.Or(t.Repo, s.config().DefaultRepo))
	return repo, ok && repo.Land == config.LandMain && t.PRURL == ""
}

// defaultOptions are Ben's choices on a card for stage when the agent names
// none. Only Ben's review of the diff has defaults: approving it lands the
// work or opens the PR, as the repo is configured.
func (s *Service) defaultOptions(t store.Task, stage request.ReadyStage) []request.Option {
	if stage != request.StageBen {
		return nil
	}
	approve := request.Option{Label: "Approve → open PR", Action: request.DoPR}
	if _, ok := s.landRepo(t); ok {
		approve = request.Option{Label: "Approve → land on main", Action: request.DoLand}
	}
	return []request.Option{approve, {Label: "Send comments", Action: request.DoComments}}
}

// autoApprove is before_pr's act with the checkpoint off: it grants the
// repo's step on the diff and sends the coder to open the PR, or for a repo
// that lands on main, to land the work.
func (s *Service) autoApprove(taskID string, diff *diffSnapshot) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		action := request.DoPR
		if _, ok := s.landRepo(*t); ok {
			action = request.DoLand
		}
		var patch string
		if diff != nil {
			patch = diff.patch
		}
		return then(setApproval(taskID, action, patch), s.approveAs(taskID, action, ""))(ctx, tx)
	}
}

// approveAs sends the coder to land the work or open the PR, as action says,
// with Ben's choice after the message. land on a repo that opens PRs only goes
// back to the coder.
func (s *Service) approveAs(taskID string, action request.OptionAction, chose string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		repo, lands := s.landRepo(*t)
		switch {
		case action == request.DoLand && lands:
			return s.land(taskID, repo, chose)(ctx, tx)
		case action == request.DoPR:
			return s.openPR(taskID, chose)(ctx, tx)
		}
		return s.backToCoder(taskID, MessageBenChose, chose)(ctx, tx)
	}
}

// land moves the task to stage landing and sends the coder to the land skill
// with the repo's commands.
func (s *Service) land(taskID string, repo config.Repo, chose string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		return leaveBenReview(ctx, tx, taskID, store.StageLanding, func() error {
			t, err := tx.GetTask(ctx, taskID)
			if err != nil {
				return err
			}
			body := landMessage(s.ticketFor(ctx, *t), repo)
			if pushedUnapproved(*t) {
				body = landPushedMessage(s.ticketFor(ctx, *t), repo, t.LandedSHA)
			}
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageLand, Body: withChoice(body, chose),
			})
		})
	}
}

// Landed records that the coder landed the task's work on main as commit
// rev, once origin's default branch has it. Without a deploy command that
// ends the work, and Ben's close card is raised; with one, Deployed does,
// and until then a fix landed after is recorded in its place.
func (s *Service) Landed(ctx context.Context, sessionID, rev string) (*store.Task, error) {
	rev = strings.ToLower(strings.TrimSpace(rev))
	if !commitID.MatchString(rev) {
		return nil, validate.Errorf("%q is not a commit ID; give the one the land command printed", rev)
	}
	t, repo, err := s.landingTask(ctx, sessionID, "landed")
	if err != nil {
		return nil, err
	}
	switch {
	case t.Stage == store.StageLanded && strings.HasPrefix(t.LandedSHA, rev):
		return t, nil
	case t.Stage == store.StageClosed || t.Stage == store.StageLanded && !relandable(*t, repo):
		return nil, validate.Errorf("%s is in stage %s; hopper landed is for open work, "+
			"or work landed and not yet deployed", t.ID, t.Stage)
	case t.Worktree == "":
		return nil, validate.Errorf("%s has no worktree to check the commit in", t.ID)
	}
	sha, err := git.OnOriginHead(ctx, t.Worktree, rev)
	if errors.Is(err, git.ErrNotOnOriginHead) {
		return nil, validate.Errorf("%s is not on origin's default branch; land it first", rev)
	}
	if err != nil {
		return nil, fmt.Errorf("check %s is on origin: %w", rev, err)
	}
	if t.Stage == store.StageReview {
		held, err := s.holdLanded(ctx, *t, sha)
		if err != nil {
			return nil, err
		}
		if held {
			return nil, validate.Errorf("%s", landedInReview(sha))
		}
	}
	if !relandable(*t, repo) {
		if t, err = s.approvedToLand(ctx, *t, sha); err != nil {
			return nil, err
		}
	}
	closeCard, err := s.landedCloseCard(ctx, *t, repo, sha, repo.DeployCommand == "")
	if err != nil {
		return nil, err
	}
	var landed *store.Task
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != t.Stage || cur.ApprovalPatch != t.ApprovalPatch {
			return validate.Errorf("%s moved on meanwhile", t.ID)
		}
		if landed, err = tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.Stage = store.StageLanded
			t.LandedSHA = sha
			return nil
		}); err != nil {
			return err
		}
		if repo.DeployCommand != "" {
			return nil
		}
		return closeCard(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("task landed on main", "task", t.ID, "sha", sha, "deploys", repo.DeployCommand != "")
	return landed, nil
}

// relandable is a task that landed and is to be deployed but is not yet,
// whose coder landed a fix: its work is on main already, so the fix needs
// no approval of its own.
func relandable(t store.Task, repo config.Repo) bool {
	return t.Stage == store.StageLanded && repo.DeployCommand != "" && t.DeployedAt.IsZero()
}

// approvedToLand refuses commit unless it is the change approved, and returns
// the task as it is after the check. A commit of a task in stage landing that
// is not goes back to the reviewer as a rebase review: it is on main already,
// but not deployed or recorded until it is approved again.
func (s *Service) approvedToLand(ctx context.Context, t store.Task, commit string) (*store.Task, error) {
	if t.Stage != store.StageLanding {
		return &t, s.checkApproval(ctx, t, request.DoLand, commit)
	}
	c, err := git.CommitChange(ctx, t.Worktree, commit)
	if err != nil {
		return nil, fmt.Errorf("read the change %s carries: %w", commit, err)
	}
	check, err := s.checkLanding(ctx, t, c, commit)
	if err != nil {
		return nil, err
	}
	if !check.Approved {
		return nil, validate.Errorf("%s", check.Message)
	}
	return s.store.GetTask(ctx, t.ID)
}

// checkApproval refuses commit unless Ben's answer on the diff approved want, by
// option or in his own words, for the change commit carries. A task sent to
// land before approvals were recorded has none, and its stage says Ben chose.
func (s *Service) checkApproval(ctx context.Context, t store.Task, want request.OptionAction, commit string) error {
	if t.ApprovalAction == "" && t.Stage == store.StageLanding {
		return nil
	}
	if t.ApprovalAction != string(want) && t.ApprovalAction != string(request.DoAny) {
		return validate.Errorf("Ben has not approved %s for %s; put it in front of him with `hopper ready ben`", want, t.ID)
	}
	id, err := git.CommitPatchID(ctx, t.Worktree, commit)
	if err != nil {
		return fmt.Errorf("read the change %s carries: %w", commit, err)
	}
	if id != t.ApprovalPatch {
		return validate.Errorf("%s is not the change Ben approved: the diff changed after he saw it. "+
			"Put it in front of him again with `hopper ready ben`", commit)
	}
	return nil
}

// Deployed records that the coder ran the repo's deploy command after
// landing, which ends the work: Ben's close card is raised.
func (s *Service) Deployed(ctx context.Context, sessionID string) (*store.Task, error) {
	t, repo, err := s.landingTask(ctx, sessionID, "deployed")
	if err != nil {
		return nil, err
	}
	switch {
	case repo.DeployCommand == "":
		return nil, validate.Errorf("repo %s has no deploy command; hopper landed was the last step", repo.Name)
	case t.Stage != store.StageLanded:
		return nil, validate.Errorf("%s is in stage %s; run hopper landed first", t.ID, t.Stage)
	case !t.DeployedAt.IsZero():
		return t, nil
	}
	closeCard, err := s.landedCloseCard(ctx, *t, repo, t.LandedSHA, true)
	if err != nil {
		return nil, err
	}
	var deployed *store.Task
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != store.StageLanded || !cur.DeployedAt.IsZero() {
			return validate.Errorf("%s moved on meanwhile", t.ID)
		}
		now := s.now()
		if deployed, err = tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.DeployedAt = now
			return nil
		}); err != nil {
			return err
		}
		return closeCard(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("task deployed", "task", t.ID, "sha", t.LandedSHA)
	return deployed, nil
}

// landingTask is the task of the coder session id, whose repo can land on main.
func (s *Service) landingTask(ctx context.Context, sessionID, verb string) (*store.Task, config.Repo, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, config.Repo{}, err
	}
	if sess.Role != store.SessionRoleMain {
		return nil, config.Repo{}, validate.Errorf("only the coder runs hopper %s", verb)
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, config.Repo{}, err
	}
	repo, ok := s.config().Repo(cmp.Or(t.Repo, s.config().DefaultRepo))
	if !ok || repo.LandCommand == "" {
		return nil, config.Repo{}, validate.Errorf("%s's repo has no land_command; it lands through a PR", t.ID)
	}
	return t, repo, nil
}

// landedCloseCard is the close card for work landed as sha, read before the
// transaction that raises it, or holds it for the retro.
func (s *Service) landedCloseCard(ctx context.Context, t store.Task, repo config.Repo, sha string, deployed bool) (checkpointStep, error) {
	b, err := s.briefOrEmpty(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	landed := request.Landed{SHA: sha, Deployed: deployed && repo.DeployCommand != ""}
	if repo.GitHub != "" {
		landed.URL = "https://github.com/" + repo.GitHub + "/commit/" + sha
	}
	card := request.Close{Landed: &landed, Ticket: t.Ticket, Key: "close:landed:" + sha,
		Comment: landedComment(landed, b), CloseState: s.config().Linear.CloseState}
	step, err := s.closeAfterRetro(ctx, t, &card)
	if err != nil {
		return nil, err
	}
	return step.step(), nil
}

func landedComment(l request.Landed, b *store.Brief) string {
	var c strings.Builder
	fmt.Fprintf(&c, "Landed on main in %s.", cmp.Or(l.URL, l.SHA))
	if l.Deployed {
		c.WriteString(" Deployed.")
	}
	if status := strings.TrimSpace(b.Status); status != "" {
		c.WriteString("\n\n" + status)
	}
	if len(b.Done) > 0 {
		c.WriteString("\n\nDone:")
		for _, d := range b.Done {
			c.WriteString("\n- " + d)
		}
	}
	return request.CommentWithin(c.String())
}
