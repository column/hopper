package run

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func httpRequest(s Step) Request {
	return Request{Site: SiteProxy, Summary: "Mute the monitor", Steps: []Step{s}}
}

var muteMonitor = Step{
	Tool:     ToolHTTP,
	Method:   "POST",
	Resource: "datadog",
	Path:     "/api/v1/monitor/123/mute?scope=env%3Astaging",
	Body:     `{"end": 1765400000}`,
}

func TestParseAndComposeAnHTTPStep(t *testing.T) {
	r, err := Parse([]byte(`site: proxy
summary: Mute the monitor
steps:
  - tool: http
    method: POST
    resource: datadog
    path: /api/v1/monitor/123/mute?scope=env%3Astaging
    body: |
      {"end": 1765400000}
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cmds, err := r.Compose()
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	c := cmds[0]
	if !slices.Equal(c.Argv, []string{"POST", "/resources/datadog/api/v1/monitor/123/mute?scope=env%3Astaging"}) {
		t.Errorf("argv = %s", FormatArgv(c.Argv))
	}
	if c.HTTP.Body != "{\"end\": 1765400000}\n" {
		t.Errorf("body = %q; want it exactly as written", c.HTTP.Body)
	}
	if c.Action.String() != "POST datadog" {
		t.Errorf("action = %q", c.Action)
	}
	v := c.HTTPView(Resolved{URL: "https://proxy" + c.HTTP.ProxyPath()})
	if v.Method != "POST" || v.URL != "https://proxy/resources/datadog/api/v1/monitor/123/mute?scope=env%3Astaging" || v.Body != c.HTTP.Body {
		t.Errorf("view = %+v", v)
	}
	if !(Step{Tool: ToolHTTP}).Grantable() {
		t.Error("an http step is never grantable; only scripts are")
	}
}

func TestParseRefusesABodyThatIsNotAString(t *testing.T) {
	_, err := Parse([]byte("site: proxy\nsummary: r\nsteps:\n  - tool: http\n    method: POST\n    resource: x\n    path: /y\n    body: {a: 1}\n"))
	if err == nil || !strings.Contains(err.Error(), "body is JSON text in a string") {
		t.Errorf("err = %v", err)
	}
}

func TestComposeHTTPAcceptsEachWriteMethod(t *testing.T) {
	for _, method := range HTTPMethods {
		s := muteMonitor
		s.Method, s.Body = method, ""
		r := httpRequest(s)
		if _, err := r.Compose(); err != nil {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestComposeHTTPRefuses(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Request)
		want   string
	}{
		{"GET", func(r *Request) { r.Steps[0].Method = "GET" }, "GET is refused"},
		{"get", func(r *Request) { r.Steps[0].Method = "get" }, "GET is refused"},
		{"HEAD", func(r *Request) { r.Steps[0].Method = "HEAD" }, `method "HEAD" is refused`},
		{"a lower case method", func(r *Request) { r.Steps[0].Method = "post" }, `method "post" is refused; use POST, PUT, PATCH, DELETE, in capitals`},
		{"no method", func(r *Request) { r.Steps[0].Method = "" }, "method is required"},
		{"site laptop", func(r *Request) { r.Site = SiteLaptop }, "http steps run on site proxy, not laptop"},
		{"no resource", func(r *Request) { r.Steps[0].Resource = "" }, "resource is required"},
		{"a resource with a slash", func(r *Request) { r.Steps[0].Resource = "datadog/../internalapi" }, "is not a resource name"},
		{"no path", func(r *Request) { r.Steps[0].Path = "" }, "path is required"},
		{"a path without a slash", func(r *Request) { r.Steps[0].Path = "api/v1" }, "must start with /"},
		{"a .. segment", func(r *Request) { r.Steps[0].Path = "/../internalapi/db/query" }, "has a .. segment"},
		{"a . segment", func(r *Request) { r.Steps[0].Path = "/api/./v1" }, "has a . segment"},
		{"an encoded ..", func(r *Request) { r.Steps[0].Path = "/%2E%2e/internalapi" }, "encodes . / or \\"},
		{"an encoded slash", func(r *Request) { r.Steps[0].Path = "/a%2fb" }, "encodes . / or \\"},
		{"an empty segment", func(r *Request) { r.Steps[0].Path = "/a//b" }, "has an empty segment"},
		{"a space", func(r *Request) { r.Steps[0].Path = "/a b" }, "percent-encode it"},
		{"a fragment", func(r *Request) { r.Steps[0].Path = "/a#b" }, "percent-encode it"},
		{"a backslash", func(r *Request) { r.Steps[0].Path = `/a\..\b` }, "percent-encode it"},
		{"a long path", func(r *Request) { r.Steps[0].Path = "/" + strings.Repeat("a", PathLimit) }, "path is 2049 bytes; the limit is 2048"},
		{"a capture in the path", func(r *Request) { r.Steps[0].Path = "/monitor/{{id}}" }, "captured values are not filled into http steps"},
		{"a body that is not JSON", func(r *Request) { r.Steps[0].Body = "end=1" }, "body is not valid JSON"},
		{"a long body", func(r *Request) { r.Steps[0].Body = Body(`"` + strings.Repeat("x", BodyLimit) + `"`) }, "body is 65538 bytes; the limit is 65536"},
		{"arguments", func(r *Request) { r.Steps[0].Args = Args{"x"} }, "args does not apply to http steps"},
		{"a target", func(r *Request) { r.Steps[0].Target = staging }, "target does not apply to http steps"},
		{"a file", func(r *Request) { r.Steps[0].File = "x.sh" }, "file does not apply to http steps"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httpRequest(muteMonitor)
			tt.change(&r)
			_, err := r.Compose()
			if err == nil {
				t.Fatal("valid; want an error")
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q\nwant it to contain %q", err, tt.want)
			}
		})
	}
}
