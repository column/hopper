package site

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
)

const (
	// DefaultProxyURL is internalappsproxy's service listener on the main
	// tailnet, which knows the laptop as Ben.
	DefaultProxyURL = "https://internalappsproxy-service-live.tail3d4e4.ts.net"
	// ResponseLimit bounds how much of a response the laptop keeps.
	ResponseLimit = 4 << 20
	proxyTimeout  = 5 * time.Minute
)

// Proxy makes an http step's call to internalappsproxy from the laptop, with
// the laptop's own tailnet identity, so the proxy acts as Ben.
type Proxy struct {
	base      string
	tailnet   tailnet.Name
	tailscale TailnetReader
	client    *http.Client
	now       func() time.Time
}

func NewProxy(base string, ts TailnetReader) *Proxy {
	name, _ := tailnet.ForServer(base)
	return &Proxy{
		base:      strings.TrimSuffix(base, "/"),
		tailnet:   name,
		tailscale: ts,
		client: &http.Client{
			Timeout: proxyTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}
}

func (p *Proxy) Name() run.Site { return run.SiteProxy }

func (p *Proxy) Tailnet() tailnet.Name { return p.tailnet }

func (p *Proxy) Resolve(
	_ context.Context,
	step run.Step,
	cmd run.Command,
) (run.Resolved, error) {
	if step.Tool != run.ToolHTTP || cmd.HTTP == nil {
		return run.Resolved{}, validate.Errorf("site proxy runs only http steps")
	}
	return run.Resolved{URL: p.url(cmd.HTTP)}, nil
}

func (p *Proxy) url(call *run.HTTPCall) string {
	return p.base + call.ProxyPath()
}

func (p *Proxy) Ready(ctx context.Context) (Status, error) {
	if p.tailnet == "" {
		return Status{Ready: true}, nil
	}
	return tailnetReady(ctx, p.tailscale, run.SiteProxy, p.tailnet), nil
}

func (p *Proxy) Await(context.Context) error { return nil }

func (p *Proxy) Warning([]run.Command) string { return "" }

// Exec makes the call once, never following a redirect. The response body
// goes to stdout, up to ResponseLimit, and the status line to stderr after
// it, so it ends the output the agent is shown. Any status but 2xx exits 1.
func (p *Proxy) Exec(
	ctx context.Context,
	cmd run.Command,
	out run.Output,
) (run.ExecResult, error) {
	if cmd.HTTP == nil {
		return run.ExecResult{}, errors.New("exec: not an http step")
	}
	req, err := p.request(ctx, cmd.HTTP)
	if err != nil {
		return run.ExecResult{}, err
	}
	result := run.ExecResult{StartedAt: p.now()}
	resp, err := p.client.Do(req)
	if err != nil {
		result.EndedAt = p.now()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, fmt.Errorf("%s %s stopped: %w", cmd.HTTP.Method, req.URL, ctxErr)
		}
		return result, fmt.Errorf("%s %s: %w: %w", cmd.HTTP.Method, req.URL, err, run.ErrOutcomeUnknown)
	}
	defer resp.Body.Close()
	end, err := copyBody(out.Stdout, resp.Body)
	result.EndedAt = p.now()
	if err != nil {
		_, _ = io.WriteString(out.Stderr, "\nHTTP "+resp.Status+"\n")
		return result, &responseLost{fmt.Sprintf(
			"%s %s was made and answered HTTP %s, but reading the response failed (%s); check its effect before making it again",
			cmd.HTTP.Method, req.URL, resp.Status, err)}
	}
	if _, err := io.WriteString(out.Stderr, end+"HTTP "+resp.Status+"\n"); err != nil {
		return result, &responseLost{fmt.Sprintf(
			"%s %s was made and answered HTTP %s, but writing its status failed (%s); check its effect before making it again",
			cmd.HTTP.Method, req.URL, resp.Status, err)}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		result.ExitCode = 1
	}
	return result, nil
}

// responseLost is a call that was made and answered, whose response could
// not be read or kept. Its outcome counts as unknown, so it is never run again.
type responseLost struct{ msg string }

func (e *responseLost) Error() string { return e.msg }

func (e *responseLost) Is(target error) bool { return target == run.ErrOutcomeUnknown }

func (p *Proxy) request(ctx context.Context, call *run.HTTPCall) (*http.Request, error) {
	var body io.Reader
	if call.Body != "" {
		body = strings.NewReader(call.Body)
	}
	req, err := http.NewRequestWithContext(ctx, call.Method, p.url(call), body)
	if err != nil {
		return nil, fmt.Errorf("new request %s %s: %w", call.Method, p.url(call), err)
	}
	if call.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "hopper")
	return req, nil
}

// copyBody copies up to ResponseLimit of the body and returns what should
// precede the status line: a newline if the body did not end with one, and
// a note if it was cut.
func copyBody(w io.Writer, body io.Reader) (string, error) {
	var last lastByte
	n, err := io.Copy(io.MultiWriter(w, &last), io.LimitReader(body, ResponseLimit))
	if err != nil {
		return "", err
	}
	end := ""
	if n > 0 && last.b != '\n' {
		end = "\n"
	}
	extra, err := body.Read(make([]byte, 1))
	if extra > 0 {
		end += fmt.Sprintf("hopper: the response was cut at %d bytes\n", ResponseLimit)
	} else if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return end, nil
}

type lastByte struct{ b byte }

func (l *lastByte) Write(p []byte) (int, error) {
	if len(p) > 0 {
		l.b = p[len(p)-1]
	}
	return len(p), nil
}
