package workflow

import (
	"context"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

const (
	LinkLabelLimit = 60
	linkURLLimit   = 2000
)

// SetLink adds a link to the session's task, or relabels it when the task
// has the URL already.
func (s *Service) SetLink(ctx context.Context, sessionID, raw, label string) (task.Link, error) {
	label = strings.TrimSpace(label)
	u, err := s.linkURL(ctx, raw)
	if err != nil {
		return task.Link{}, err
	}
	if err := validate.OptionalText("label", label, LinkLabelLimit); err != nil {
		return task.Link{}, err
	}
	if strings.ContainsAny(label, "\r\n") {
		return task.Link{}, validate.Errorf("the label is one line")
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return task.Link{}, err
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		events, err := tx.LinkEvents(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		have := false
		for _, l := range task.FoldLinks(linkChanges(events)) {
			if l.URL == u && l.Text == task.LinkText(u, label) {
				have = true
			}
		}
		if !have {
			if err := tx.SetLink(ctx, sess.TaskID, store.LinkChange{URL: u, Label: label, SessionID: sess.ID}); err != nil {
				return err
			}
		}
		// Linking the PR again adopts one linked before adoption existed.
		_, err = s.adoptPR(ctx, tx, sess.TaskID, u)
		return err
	})
	if err != nil {
		return task.Link{}, err
	}
	slog.Info("link set", "task", sess.TaskID, "session", sess.ID, "url", u)
	return task.AgentLink(u, label), nil
}

// RemoveLink removes a link from the session's task.
func (s *Service) RemoveLink(ctx context.Context, sessionID, raw string) error {
	u, err := normalLinkURL(raw)
	if err != nil {
		return err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return err
	}
	return s.removeLink(ctx, sess.TaskID, sess.ID, u)
}

// RemoveTaskLink is Ben removing a link from the page. The task's PR is not
// one of its agents' links, so it stays.
func (s *Service) RemoveTaskLink(ctx context.Context, taskID, raw string) error {
	u, err := normalLinkURL(raw)
	if err != nil {
		return err
	}
	if _, err := s.store.GetTask(ctx, taskID); err != nil {
		return err
	}
	return s.removeLink(ctx, taskID, "", u)
}

func (s *Service) removeLink(ctx context.Context, taskID, sessionID, u string) error {
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		events, err := tx.LinkEvents(ctx, taskID)
		if err != nil {
			return err
		}
		for _, l := range task.FoldLinks(linkChanges(events)) {
			if l.URL == u {
				return tx.RemoveLink(ctx, taskID, store.LinkChange{URL: u, SessionID: sessionID})
			}
		}
		return validate.Errorf("task %s has no link %s", taskID, u)
	})
	if err != nil {
		return err
	}
	slog.Info("link removed", "task", taskID, "session", sessionID, "url", u)
	return nil
}

// Links is the task's PR, once it has one, then the links its agents added.
func (s *Service) Links(ctx context.Context, t store.Task) ([]task.Link, error) {
	events, err := s.store.LinkEvents(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	links := []task.Link{}
	if t.PRURL != "" {
		links = append(links, task.Link{URL: t.PRURL, Text: prText(t.PRURL), Source: "pr"})
	}
	for _, l := range task.FoldLinks(linkChanges(events)) {
		if l.URL != t.PRURL {
			links = append(links, l)
		}
	}
	return links, nil
}

func linkChanges(events []store.LinkEvent) []task.LinkChange {
	changes := make([]task.LinkChange, 0, len(events))
	for _, e := range events {
		changes = append(changes, task.LinkChange{Set: e.Type == store.EventLinkSet, URL: e.Change.URL, Label: e.Change.Label})
	}
	return changes
}

// linkURL is raw checked and in its normal form: an http or https URL that
// is not the daemon's own API on this machine, by any of its names.
func (s *Service) linkURL(ctx context.Context, raw string) (string, error) {
	u, err := normalLinkURL(raw)
	if err != nil {
		return "", err
	}
	parsed, _ := url.Parse(u)
	if s.httpPort != 0 && parsed.Port() == strconv.Itoa(s.httpPort) && s.isThisMachine(ctx, parsed.Hostname()) {
		return "", validate.Errorf("%s is hopper's own port; link what you started instead", u)
	}
	return u, nil
}

// isThisMachine reports whether host is loopback or resolves to one of this
// machine's addresses, such as its tailnet name or IP. A host that does not
// resolve is not this machine.
func (s *Service) isThisMachine(ctx context.Context, host string) bool {
	if task.IsLoopback(host) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := s.lookupIP(ctx, host)
	if err != nil {
		slog.Warn("resolve a link's host", "host", host, "err", err)
		return false
	}
	addrs, err := s.localAddrs()
	if err != nil {
		slog.Warn("list this machine's addresses", "err", err)
		return false
	}
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsUnspecified() {
			return true
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip.IP) {
				return true
			}
		}
	}
	return false
}

func normalLinkURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", validate.Errorf("url is required")
	}
	if len(raw) > linkURLLimit {
		return "", validate.Errorf("the url is %d characters; the limit is %d", len(raw), linkURLLimit)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", validate.Errorf("%q is not a URL: %v", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", validate.Errorf("%q is not an http or https URL", raw)
	}
	if u.Hostname() == "" {
		return "", validate.Errorf("%q has no host", raw)
	}
	if u.User != nil {
		return "", validate.Errorf("%q carries a user or password; link it without them", raw)
	}
	return u.String(), nil
}

func prText(pr string) string {
	if _, n, ok := strings.Cut(pr, "/pull/"); ok {
		n, _, _ = strings.Cut(n, "/")
		return "PR #" + n
	}
	return "Pull request"
}

// CheckBoxPort is nil when the laptop may reach port on this machine for the
// task: one of its agents linked a localhost URL on that port and the link is
// still there, or it is the task's open Crit review, and the task is open.
// hopper's own port never is.
func (s *Service) CheckBoxPort(ctx context.Context, taskID string, port int) error {
	if port < 1 || port > 65535 {
		return validate.Errorf("port %d is not a TCP port", port)
	}
	if s.httpPort != 0 && port == s.httpPort {
		return validate.Errorf("port %d is hopper's own", port)
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.Stage == store.StageClosed || !t.ClosedAt.IsZero() {
		return validate.Errorf("task %s is closed", t.ID)
	}
	if s.CritPort(t.ID) == port {
		return nil
	}
	events, err := s.store.LinkEvents(ctx, t.ID)
	if err != nil {
		return err
	}
	for _, l := range task.FoldLinks(linkChanges(events)) {
		if l.BoxPort == port {
			return nil
		}
	}
	return validate.Errorf("task %s has no link to box:%d", t.ID, port)
}
