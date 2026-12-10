package run

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/validate"
)

const (
	ResourceLimit = 63
	PathLimit     = 2048
	BodyLimit     = 64 << 10
)

// HTTPMethods are the methods an http step may use. A read goes from the
// devbox through internalappsproxy as an agent session and is not a run.
var HTTPMethods = []string{"POST", "PUT", "PATCH", "DELETE"}

var resourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Body is an http step's JSON body, kept as the exact text the agent wrote.
type Body string

func (b *Body) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return validate.Errorf("line %d: body is JSON text in a string; write it as body: '{\"key\": \"value\"}' or as a block after body: |", node.Line)
	}
	*b = Body(node.Value)
	return nil
}

// HTTPCall is a call to internalappsproxy: the method, the resource and the
// path under it, and the body.
type HTTPCall struct {
	Method   string `json:"method"`
	Resource string `json:"resource"`
	Path     string `json:"path"`
	Body     string `json:"body,omitempty"`
}

// ProxyPath is the call's path on internalappsproxy.
func (h HTTPCall) ProxyPath() string {
	return "/resources/" + h.Resource + h.Path
}

func composeHTTP(site Site, s Step) (Command, error) {
	if site != SiteProxy {
		return Command{}, validate.Errorf("http steps run on site proxy, not %s", site)
	}
	if err := s.onlyFields("method", "resource", "path", "body"); err != nil {
		return Command{}, err
	}
	if err := checkMethod(s.Method); err != nil {
		return Command{}, err
	}
	if err := checkResource(s.Resource); err != nil {
		return Command{}, err
	}
	if err := checkProxyPath(s.Path); err != nil {
		return Command{}, err
	}
	body := string(s.Body)
	if err := checkBody(body); err != nil {
		return Command{}, err
	}
	call := &HTTPCall{Method: s.Method, Resource: s.Resource, Path: s.Path, Body: body}
	return Command{
		Tool:   ToolHTTP,
		Argv:   []string{s.Method, call.ProxyPath()},
		HTTP:   call,
		Action: Action{Verb: s.Method, Resource: s.Resource},
	}, nil
}

func checkMethod(method string) error {
	switch {
	case method == "":
		return validate.Errorf("method is required: %s", strings.Join(HTTPMethods, ", "))
	case strings.EqualFold(method, "GET"):
		return validate.Errorf("GET is refused: read through internalappsproxy from the devbox yourself; an http step is for %s", strings.Join(HTTPMethods, ", "))
	case !slices.Contains(HTTPMethods, method):
		return validate.Errorf("method %q is refused; use %s, in capitals", method, strings.Join(HTTPMethods, ", "))
	}
	return nil
}

func checkResource(resource string) error {
	switch {
	case resource == "":
		return validate.Errorf("resource is required: the internalappsproxy resource, such as datadog")
	case len(resource) > ResourceLimit:
		return validate.Errorf("resource is %d bytes; the limit is %d", len(resource), ResourceLimit)
	case !resourcePattern.MatchString(resource):
		return validate.Errorf("resource %q is not a resource name: lower case letters, digits and -", resource)
	}
	return nil
}

// checkProxyPath keeps the call inside its resource: no . or .. segments,
// no encoded / . or \, nothing the proxy could read as another path.
func checkProxyPath(path string) error {
	switch {
	case path == "":
		return validate.Errorf("path is required: the path under the resource, starting with /")
	case len(path) > PathLimit:
		return validate.Errorf("path is %d bytes; the limit is %d", len(path), PathLimit)
	case !strings.HasPrefix(path, "/"):
		return validate.Errorf("path %q must start with /", path)
	case strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r > '~' || r == '\\' || r == '#' }):
		return validate.Errorf("path %q has a space, control character, backslash, # or non-ASCII character; percent-encode it", path)
	case captureRef.MatchString(path):
		return validate.Errorf("path %q uses {{...}}; captured values are not filled into http steps", path)
	}
	p, _, _ := strings.Cut(path, "?")
	lower := strings.ToLower(p)
	for _, encoded := range []string{"%2e", "%2f", "%5c"} {
		if strings.Contains(lower, encoded) {
			return validate.Errorf("path %q encodes . / or \\ as %s, which could reach another resource; write the path plainly", path, encoded)
		}
	}
	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "." || seg == ".." {
			return validate.Errorf("path %q has a %s segment, which could reach another resource", path, seg)
		}
	}
	if strings.Contains(p, "//") {
		return validate.Errorf("path %q has an empty segment (//)", path)
	}
	if _, err := url.ParseRequestURI(path); err != nil {
		return validate.Errorf("path %q is not a URL path: %s", path, err)
	}
	return nil
}

func checkBody(body string) error {
	switch {
	case body == "":
		return nil
	case len(body) > BodyLimit:
		return validate.Errorf("body is %d bytes; the limit is %d", len(body), BodyLimit)
	case !json.Valid([]byte(body)):
		return validate.Errorf("body is not valid JSON")
	case captureRef.MatchString(body):
		return validate.Errorf("body uses {{...}}; captured values are not filled into http steps")
	}
	return nil
}

// HTTPView is an http step as the card shows it: the method, the full URL
// and the body.
type HTTPView struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	Body   string `json:"body,omitempty"`
}

// HTTPView is how the card shows the step if it is an http step, with the
// URL it resolved to.
func (c Command) HTTPView(r Resolved) *HTTPView {
	if c.HTTP == nil {
		return nil
	}
	return &HTTPView{Method: c.HTTP.Method, URL: r.URL, Body: c.HTTP.Body}
}
