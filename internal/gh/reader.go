package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// AppReader answers the read-only gh commands hopper's PR code runs over
// GitHub's API with the App's installation token, in place of the gh login:
//
//	api graphql -f query=<query> [-f <var>=<value>]...
//	api <REST path>
//	pr list --repo <owner/name> --head <branch> --state all --json number,url,state --limit <n>
//
// Anything else, a mutation or a write above all, is an error: writes stay
// on the gh login, so they are attributed to Ben.
type AppReader struct {
	App *App
}

func (r AppReader) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if len(args) >= 2 && args[0] == "api" && args[1] == "graphql" {
		return r.graphql(ctx, args)
	}
	if len(args) == 2 && args[0] == "api" && !strings.HasPrefix(args[1], "-") {
		return r.rest(ctx, args)
	}
	if len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
		return r.prList(ctx, args)
	}
	return nil, &Error{Args: args, Err: errors.New("not a read the GitHub App answers")}
}

func (r AppReader) graphql(ctx context.Context, args []string) ([]byte, error) {
	var query string
	vars := map[string]string{}
	rest := args[2:]
	for i := 0; i < len(rest); i += 2 {
		if rest[i] != "-f" || i+1 >= len(rest) {
			return nil, &Error{Args: args, Err: fmt.Errorf("unsupported argument %q", rest[i])}
		}
		k, v, ok := strings.Cut(rest[i+1], "=")
		if !ok {
			return nil, &Error{Args: args, Err: fmt.Errorf("-f %q is not key=value", k)}
		}
		if k == "query" {
			query = v
			continue
		}
		vars[k] = v
	}
	if err := queryOnly(query); err != nil {
		return nil, &Error{Args: args, Err: err}
	}
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return nil, fmt.Errorf("encode graphql request: %w", err)
	}
	out, err := r.App.Do(ctx, http.MethodPost, "/graphql", body)
	return out, cliError(args, err)
}

var (
	graphqlComment = regexp.MustCompile(`#[^\n\r]*`)
	graphqlToken   = regexp.MustCompile(`[_A-Za-z][_0-9A-Za-z]*|\.\.\.|[^\s_A-Za-z0-9]`)
)

// queryOnly refuses a GraphQL document that is not one or more queries: its
// first token, past the BOM, comments, commas and white space GraphQL
// ignores, must open a query, and no name in it may be mutation or
// subscription.
func queryOnly(doc string) error {
	doc = strings.ReplaceAll(doc, "\ufeff", "")
	doc = graphqlComment.ReplaceAllString(doc, " ")
	doc = strings.ReplaceAll(doc, ",", " ")
	tokens := graphqlToken.FindAllString(doc, -1)
	if len(tokens) == 0 || (tokens[0] != "query" && tokens[0] != "{") {
		return errors.New("only a query is a read")
	}
	for _, t := range tokens {
		if strings.EqualFold(t, "mutation") || strings.EqualFold(t, "subscription") {
			return fmt.Errorf("a GraphQL document naming %s is not a read", t)
		}
	}
	return nil
}

func (r AppReader) rest(ctx context.Context, args []string) ([]byte, error) {
	out, err := r.App.Do(ctx, http.MethodGet, "/"+strings.TrimPrefix(args[1], "/"), nil)
	return out, cliError(args, err)
}

// prList is gh pr list for one branch: GitHub's open, merged and closed PRs
// whose head is the branch in the repo, newest first.
func (r AppReader) prList(ctx context.Context, args []string) ([]byte, error) {
	flags := map[string]string{}
	for i := 2; i < len(args); i += 2 {
		name, ok := strings.CutPrefix(args[i], "--")
		if !ok || i+1 >= len(args) {
			return nil, &Error{Args: args, Err: fmt.Errorf("unsupported argument %q", args[i])}
		}
		flags[name] = args[i+1]
	}
	limit, err := strconv.Atoi(flags["limit"])
	owner, _, _ := strings.Cut(flags["repo"], "/")
	if err != nil || limit <= 0 || owner == "" || flags["head"] == "" || flags["state"] != "all" || flags["json"] != "number,url,state" || len(flags) != 5 {
		return nil, &Error{Args: args, Err: errors.New("only pr list --repo --head --state all --json number,url,state --limit is a read the App answers")}
	}
	q := url.Values{"head": {owner + ":" + flags["head"]}, "state": {"all"}, "per_page": {strconv.Itoa(min(limit, 100))}}
	out, err := r.App.Do(ctx, http.MethodGet, "/repos/"+flags["repo"]+"/pulls?"+q.Encode(), nil)
	if err != nil {
		return nil, cliError(args, err)
	}
	var pulls []struct {
		Number   int     `json:"number"`
		HTMLURL  string  `json:"html_url"`
		State    string  `json:"state"`
		MergedAt *string `json:"merged_at"`
	}
	if err := json.Unmarshal(out, &pulls); err != nil {
		return nil, fmt.Errorf("parse the pulls of %s: %w", flags["repo"], err)
	}
	type listed struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		State  string `json:"state"`
	}
	list := make([]listed, 0, len(pulls))
	for _, p := range pulls {
		state := strings.ToUpper(p.State)
		if p.MergedAt != nil {
			state = "MERGED"
		}
		list = append(list, listed{Number: p.Number, URL: p.HTMLURL, State: state})
	}
	return json.Marshal(list)
}

// cliError is err as gh would report it, so callers read rate limits the
// same from either. It carries no reply: a partial GraphQL answer comes with
// HTTP 200, and an error status's body is never one to read data from.
func cliError(args []string, err error) error {
	if err == nil {
		return nil
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		return &Error{Args: args, Err: err}
	}
	return &Error{Args: args, Stderr: fmt.Sprintf("%s (HTTP %d)", httpErr.Message, httpErr.Status), Err: err}
}
