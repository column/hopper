package task

import (
	"net"
	"net/url"
	"strings"
)

// Link is a link on a task, as the page shows it.
type Link struct {
	URL string `json:"url"`
	// Text is the label, or the host and path when there is none.
	Text string `json:"text"`
	// Source is "agent" for a link an agent added, "pr" for the task's PR.
	Source string `json:"source"`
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
			links = append(links, Link{URL: c.URL, Text: LinkText(c.URL, c.Label), Source: "agent"})
		case i >= 0:
			links = append(links[:i], links[i+1:]...)
		}
	}
	return links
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
	if IsLoopback(u.Hostname()) {
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443"}[u.Scheme]
			if port == "" {
				port = "80"
			}
		}
		host = "box:" + port
	}
	return host + strings.TrimSuffix(u.EscapedPath(), "/")
}

// IsLoopback reports whether host names this machine.
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
