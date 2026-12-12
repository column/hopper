package pr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/git"
)

// ReviewbotLogin is the account that runs a reviewbot review when it is
// requested as a reviewer. It approves, requests changes, or comments
// "Deferring…" to hand the PR to a person.
const ReviewbotLogin = "column-reviewbot"

// codeownersPaths are where GitHub looks, in its order.
var codeownersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// Suggest is who CODEOWNERS in the checkout at dir names for the files its
// commits change, leaving out the logins in except. A team is "org/team".
func Suggest(ctx context.Context, dir string, except ...string) ([]string, error) {
	rules, err := readCodeowners(dir)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	files, err := git.ChangedFiles(ctx, dir)
	if err != nil {
		return nil, err
	}
	return Owners(rules, files, except...), nil
}

func readCodeowners(dir string) ([]Rule, error) {
	for _, p := range codeownersPaths {
		data, err := os.ReadFile(filepath.Join(dir, p))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return ParseCodeowners(string(data)), nil
	}
	return nil, nil
}

// Rule is one CODEOWNERS line: a path pattern and its owners, without "@".
type Rule struct {
	Pattern string
	Owners  []string
	re      *regexp.Regexp
}

// ParseCodeowners reads a CODEOWNERS file. A line it cannot read is skipped,
// as GitHub skips it.
func ParseCodeowners(text string) []Rule {
	var rules []Rule
	for line := range strings.SplitSeq(text, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		re, ok := patternRegexp(fields[0])
		if !ok {
			continue
		}
		r := Rule{Pattern: fields[0], re: re}
		for _, o := range fields[1:] {
			if login, ok := strings.CutPrefix(o, "@"); ok && login != "" {
				r.Owners = append(r.Owners, login)
			}
		}
		rules = append(rules, r)
	}
	return rules
}

// Owners is the owners of files under rules: for each file the last rule
// that matches it, as GitHub reads the file. They come in the order first
// seen, without duplicates or the logins in except.
func Owners(rules []Rule, files []string, except ...string) []string {
	var out []string
	for _, f := range files {
		for i := len(rules) - 1; i >= 0; i-- {
			if !rules[i].re.MatchString(f) {
				continue
			}
			for _, o := range rules[i].Owners {
				if !slices.Contains(out, o) && !slices.ContainsFunc(except, func(e string) bool { return strings.EqualFold(e, o) }) {
					out = append(out, o)
				}
			}
			break
		}
	}
	return out
}

// patternRegexp turns a CODEOWNERS pattern, gitignore's syntax less "!" and
// "[ ]", into a regexp over a slash-separated path. A pattern matches a file
// or any directory above it, except that "dir/*" matches only the files
// directly in dir, as GitHub documents.
func patternRegexp(p string) (*regexp.Regexp, bool) {
	if strings.HasPrefix(p, "!") || strings.ContainsAny(p, "[]\\") {
		return nil, false
	}
	dirOnly := strings.HasSuffix(p, "/")
	p = strings.TrimSuffix(p, "/")
	anchored := strings.HasPrefix(p, "/") || strings.Contains(strings.TrimPrefix(p, "/"), "/")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return nil, false
	}
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		last := i == len(segs)-1
		if seg == "**" {
			if last {
				b.WriteString(".*")
			} else {
				b.WriteString("(?:.*/)?")
			}
			continue
		}
		for _, r := range seg {
			switch r {
			case '*':
				b.WriteString("[^/]*")
			case '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		if !last {
			b.WriteString("/")
		}
	}
	switch {
	case len(segs) > 1 && segs[len(segs)-1] == "*":
		b.WriteString("$")
	case dirOnly:
		b.WriteString("/.*$")
	default:
		b.WriteString("(?:/.*)?$")
	}
	re, err := regexp.Compile(b.String())
	return re, err == nil
}

// TeamMembers are the logins of team ("org/slug") on GitHub, the first 100.
func TeamMembers(ctx context.Context, g gh.Runner, team string) ([]string, error) {
	org, slug, ok := strings.Cut(team, "/")
	if !ok {
		return nil, fmt.Errorf("team %q is not org/slug", team)
	}
	out, err := g.Run(ctx, "", "api", "orgs/"+org+"/teams/"+slug+"/members?per_page=100")
	if err != nil {
		return nil, err
	}
	var members []struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(out, &members); err != nil {
		return nil, fmt.Errorf("parse members of %s: %w", team, err)
	}
	logins := make([]string, 0, len(members))
	for _, m := range members {
		logins = append(logins, m.Login)
	}
	return logins, nil
}

// TeamChoices is the reviewers card's list from a team: reviewbot first when
// the repo has it, then the members by login, leaving out the PR's author.
func TeamChoices(members []string, author string, reviewbot bool) []string {
	var out []string
	if reviewbot {
		out = append(out, ReviewbotLogin)
	}
	var rest []string
	for _, m := range members {
		if m == "" || strings.EqualFold(m, author) || strings.EqualFold(m, ReviewbotLogin) ||
			slices.ContainsFunc(rest, func(r string) bool { return strings.EqualFold(r, m) }) {
			continue
		}
		rest = append(rest, m)
	}
	slices.SortFunc(rest, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return append(out, rest...)
}

// PeopleOnly is whether a reviewers card for why lists people only, without
// reviewbot: on a plan's ticket, reviewbot is the only automatic reviewer, and
// the cards Ben gets are the times it cannot settle the PR.
func PeopleOnly(why Why, inPlan bool) bool {
	return inPlan && ForBen(why)
}
