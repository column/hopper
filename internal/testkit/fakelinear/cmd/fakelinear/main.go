// Command fakelinear serves the fake Linear over a state file, for a scratch
// daemon, and stands in for someone working in Linear by driving its control
// API. See package fakelinear.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/column/hopper/internal/testkit/fakelinear"
)

const usage = `fakelinear: a fake Linear for a scratch daemon

  fakelinear serve --state <file> --listen 127.0.0.1:<port>
      serve the GraphQL API at /graphql and the control API at /fake/,
      saving every change to the state file

The rest drive a running fake at $FAKELINEAR_URL (or --url):

  fakelinear info       its state file and PID, one per line

  fakelinear issue ls
  fakelinear issue show <ENG-n>
  fakelinear issue add --title "..." [--parent ENG-n | --project <slug>] [--state Todo]
                       [--label repo:x]... [--blocked-by ENG-n]... [--description "..."] [--id ENG-n]
  fakelinear issue state <ENG-n> <state>
  fakelinear issue block <ENG-n> --by <ENG-m>
  fakelinear issue comment <ENG-n> "<body>" [--author "Name"] [--mine | --bot]
  fakelinear project add --slug <slug> --name "<name>"
  fakelinear project ls
  fakelinear label add <name>

States: %s
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fakelinear:", err)
		os.Exit(1)
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintf(out, usage, strings.Join(fakelinear.States(), ", "))
		return errors.New("name a command")
	}
	c := client{url: strings.TrimSuffix(os.Getenv("FAKELINEAR_URL"), "/"), out: out}
	switch noun, rest := args[0], args[1:]; noun {
	case "serve":
		return serve(rest)
	case "info":
		var info fakelinear.Info
		if err := c.call(http.MethodGet, "/fake/info", nil, &info); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\n%d\n", info.State, info.PID)
		return nil
	case "issue", "project", "label":
		if len(rest) == 0 {
			return fmt.Errorf("%s what? run fakelinear with no arguments for help", noun)
		}
		fs := flag.NewFlagSet(noun+" "+rest[0], flag.ContinueOnError)
		fs.StringVar(&c.url, "url", c.url, "the fake's URL (default $FAKELINEAR_URL)")
		return c.dispatch(noun, rest[0], fs, rest[1:])
	case "help", "-h", "--help":
		fmt.Fprintf(out, usage, strings.Join(fakelinear.States(), ", "))
		return nil
	}
	return fmt.Errorf("unknown command %q; run fakelinear with no arguments for help", args[0])
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	state := fs.String("state", "", "the JSON state file (made when missing)")
	listen := fs.String("listen", "127.0.0.1:0", "host:port to serve on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("serve needs --state")
	}
	s, err := fakelinear.Open(*state)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			slog.Error("fakelinear shutdown", "err", err)
		}
	}()
	slog.Info("fakelinear serving", "addr", ln.Addr().String(), "state", *state)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

type client struct {
	url string
	out io.Writer
}

func (c client) dispatch(noun, verb string, fs *flag.FlagSet, args []string) error {
	switch noun + " " + verb {
	case "issue ls":
		if err := fs.Parse(args); err != nil {
			return err
		}
		var issues []fakelinear.Issue
		if err := c.call(http.MethodGet, "/fake/issues", nil, &issues); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ISSUE\tSTATE\tUNDER\tBLOCKED BY\tLABELS\tCOMMENTS\tTITLE")
		for _, i := range issues {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", i.Identifier, i.State, dash(cmp.Or(i.Parent, i.Project)),
				dash(strings.Join(i.BlockedBy, ",")), dash(strings.Join(i.Labels, ",")), len(i.Comments), i.Title)
		}
		return tw.Flush()
	case "issue show":
		id, err := oneArg(fs, args, "issue show <ENG-n>")
		if err != nil {
			return err
		}
		var issues []fakelinear.Issue
		if err := c.call(http.MethodGet, "/fake/issues", nil, &issues); err != nil {
			return err
		}
		for _, i := range issues {
			if strings.EqualFold(i.Identifier, id) {
				return printJSON(c.out, i)
			}
		}
		return fmt.Errorf("no issue %s", id)
	case "issue add":
		var in fakelinear.Issue
		var labels, blockers multi
		fs.StringVar(&in.Identifier, "id", "", "its identifier (default: the next ENG-n)")
		fs.StringVar(&in.Title, "title", "", "its title")
		fs.StringVar(&in.Description, "description", "", "its description")
		fs.StringVar(&in.State, "state", "Todo", "its state")
		fs.StringVar(&in.Parent, "parent", "", "its parent issue")
		fs.StringVar(&in.Project, "project", "", "its project, by slug or ID")
		fs.Var(&labels, "label", "a label (repeatable)")
		fs.Var(&blockers, "blocked-by", "an issue that blocks it (repeatable)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if in.Title == "" {
			return errors.New("issue add needs --title")
		}
		in.Labels, in.BlockedBy = labels, blockers
		var made fakelinear.Issue
		if err := c.call(http.MethodPost, "/fake/issues", in, &made); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "Added %s (%s): %s\n", made.Identifier, made.State, made.Title)
		return nil
	case "issue state":
		pos, err := parse(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 2 {
			return errors.New("usage: issue state <ENG-n> <state>")
		}
		return c.edit(pos[0], fakelinear.IssueEdit{State: pos[1]})
	case "issue block":
		by := fs.String("by", "", "the issue that blocks it")
		id, err := oneArg(fs, args, "issue block <ENG-n> --by <ENG-m>")
		if err != nil {
			return err
		}
		if *by == "" {
			return errors.New("issue block needs --by")
		}
		return c.edit(id, fakelinear.IssueEdit{BlockedBy: []string{*by}})
	case "issue comment":
		var in fakelinear.Comment
		fs.StringVar(&in.Author, "author", "Linear User", "who wrote it")
		fs.BoolVar(&in.Mine, "mine", false, "written by the API key's own user, as hopper's comments are")
		fs.BoolVar(&in.Bot, "bot", false, "written by an integration named --author, such as a deploy bot")
		pos, err := parse(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 2 {
			return errors.New(`usage: issue comment <ENG-n> "<body>" [--author "Name"] [--mine | --bot]`)
		}
		in.Body = pos[1]
		var made fakelinear.Comment
		if err := c.call(http.MethodPost, "/fake/issues/"+pos[0]+"/comments", in, &made); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "Commented on %s as %s (%s)\n", strings.ToUpper(pos[0]), made.Author, made.ID)
		return nil
	case "project add":
		var in fakelinear.Project
		fs.StringVar(&in.SlugID, "slug", "", "its slug ID, which hopper parent track takes")
		fs.StringVar(&in.Name, "name", "", "its name")
		fs.StringVar(&in.ID, "id", "", "its ID (default: project-<slug>)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if in.ID == "" && in.SlugID != "" {
			in.ID = "project-" + in.SlugID
		}
		var made fakelinear.Project
		if err := c.call(http.MethodPost, "/fake/projects", in, &made); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "Added project %s (%s, slug %s)\n", made.Name, made.ID, made.SlugID)
		return nil
	case "project ls":
		if err := fs.Parse(args); err != nil {
			return err
		}
		var projects []fakelinear.Project
		if err := c.call(http.MethodGet, "/fake/projects", nil, &projects); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SLUG\tID\tNAME")
		for _, p := range projects {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", p.SlugID, p.ID, p.Name)
		}
		return tw.Flush()
	case "label add":
		name, err := oneArg(fs, args, "label add <name>")
		if err != nil {
			return err
		}
		var labels []string
		if err := c.call(http.MethodPost, "/fake/labels", map[string]string{"name": name}, &labels); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "Labels: %s\n", strings.Join(labels, ", "))
		return nil
	}
	return fmt.Errorf("unknown command %q; run fakelinear with no arguments for help", noun+" "+verb)
}

func (c client) edit(id string, in fakelinear.IssueEdit) error {
	var i fakelinear.Issue
	if err := c.call(http.MethodPost, "/fake/issues/"+id, in, &i); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%s (%s): %s", i.Identifier, i.State, i.Title)
	if len(i.BlockedBy) > 0 {
		fmt.Fprintf(c.out, "; blocked by %s", strings.Join(i.BlockedBy, ", "))
	}
	fmt.Fprintln(c.out)
	return nil
}

func (c client) call(method, path string, in, out any) error {
	if c.url == "" {
		return errors.New("no fake to talk to: set FAKELINEAR_URL (eval \"$(scripts/scratch.sh env <dir>)\") or pass --url")
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("call the fake: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read the fake's reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New(strings.TrimPrefix(strings.TrimSpace(string(b)), "fakelinear: "))
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("decode the fake's reply: %w", err)
	}
	return nil
}

// parse parses flags wherever they come among the arguments, as in
// "issue block ENG-2 --by ENG-1", and returns the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func oneArg(fs *flag.FlagSet, args []string, use string) (string, error) {
	pos, err := parse(fs, args)
	if err != nil {
		return "", err
	}
	if len(pos) != 1 {
		return "", errors.New("usage: " + use)
	}
	return pos[0], nil
}

func dash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
