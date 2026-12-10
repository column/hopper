package web

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/column/hopper/internal/task"
)

// Boxes forwards laptop ports to servers on the box that tasks link.
type Boxes interface {
	Open(ctx context.Context, taskID string, port int) (int, error)
}

// openLink opens a task's localhost link, a server on the box: it forwards a
// laptop port to the box port and sends the browser there. The page links
// here in a new tab, so a failure is a page of text.
func (s *Server) openLink(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	port := task.BoxPort(raw)
	if port == 0 {
		http.Error(w, fmt.Sprintf("%q is not a localhost link on the box.", raw), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), writeTimeout)
	defer cancel()
	local, err := s.boxes.Open(ctx, r.PathValue("id"), port)
	if err != nil {
		slog.Warn("open a box link", "task", r.PathValue("id"), "box_port", port, "err", err)
		http.Error(w, fmt.Sprintf("hopper could not open box:%d: %v", port, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, laptopURL(raw, local), http.StatusSeeOther)
}

// laptopURL is the link with the laptop's port for the box's. A loopback IP
// becomes localhost: the page is served on 127.0.0.1, and cookies ignore the
// port, so an app there would be sent the page's session cookie. A name such
// as app.localhost stays, so the app sees the origin it was built for.
func laptopURL(raw string, port int) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		host = "localhost"
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return u.String()
}
