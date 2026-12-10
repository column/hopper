package task

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Link is a link on a task, as the page shows it.
type Link struct {
	URL string `json:"url"`
	// Text is the label, or the host and path when there is none.
	Text string `json:"text"`
	// Source is "agent" for a link an agent added, "pr" for the task's PR.
	Source string `json:"source"`
	// BoxPort is the port of a localhost link: a server on the box, which
	// hopper up forwards to the laptop for the page to open.
	BoxPort int `json:"box_port,omitempty"`
}

// LinkChange is one link event: set adds the link or relabels it, and the
// other kind removes it.
type LinkChange struct {
	Set   bool
	URL   string
	Label string
}

// FoldLinks folds the task's link events, oldest first, into its links in
// the order they were first added. A relabel keeps the link's place; a link
// removed and added again goes to the end.
func FoldLinks(changes []LinkChange) []Link {
	var links []Link
	for _, c := range changes {
		i := -1
		for j, l := range links {
			if l.URL == c.URL {
				i = j
				break
			}
		}
		switch {
		case c.Set && i >= 0:
			links[i].Text = LinkText(c.URL, c.Label)
		case c.Set:
			links = append(links, AgentLink(c.URL, c.Label))
		case i >= 0:
			links = append(links[:i], links[i+1:]...)
		}
	}
	return links
}

// AgentLink is the link an agent added with this URL and label.
func AgentLink(raw, label string) Link {
	return Link{URL: raw, Text: LinkText(raw, label), Source: "agent", BoxPort: BoxPort(raw)}
}

// LinkText is the label, or the host and path. A loopback host is the box
// the agent runs on, so it shows as box:<port>.
func LinkText(raw, label string) string {
	if label != "" {
		return label
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	host := u.Host
	if port := BoxPort(raw); port != 0 {
		host = "box:" + strconv.Itoa(port)
	}
	return host + strings.TrimSuffix(u.EscapedPath(), "/")
}

// BoxPort is the port of an http or https URL on a loopback host, the box
// the agent runs on, or 0 for any other URL.
func BoxPort(raw string) int {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !IsLoopback(u.Hostname()) {
		return 0
	}
	if u.Port() == "" {
		if u.Scheme == "https" {
			return 443
		}
		return 80
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return 0
	}
	return port
}

// IsLoopback reports whether host names this machine.
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
