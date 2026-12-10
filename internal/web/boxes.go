package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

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

// critTimeout outlasts the daemon waiting for crit to load a large diff.
const critTimeout = 3 * time.Minute

// openCrit has the daemon serve the task's review in Crit on the box, and
// forwards a laptop port to it for the page to frame.
func (s *Server) openCrit(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), critTimeout)
	defer cancel()
	id := r.PathValue("id")
	reply, err := s.relay(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(id)+"/crit", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, codeUnavailable, err.Error())
		return
	}
	if reply.Status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.Status)
		_, _ = w.Write(reply.Body)
		return
	}
	var review struct {
		Port int    `json:"port"`
		Card string `json:"card"`
	}
	if err := json.Unmarshal(reply.Body, &review); err != nil || review.Port == 0 {
		writeError(w, http.StatusBadGateway, codeUnavailable, fmt.Sprintf("the daemon's crit review is unreadable: %s", reply.Body))
		return
	}
	local, err := s.boxes.Open(ctx, id, review.Port)
	if err != nil {
		slog.Warn("forward a crit review", "task", id, "box_port", review.Port, "err", err)
		writeError(w, http.StatusBadGateway, codeUnavailable, fmt.Sprintf("hopper could not forward crit's box:%d: %v", review.Port, err))
		return
	}
	writeJSON(w, map[string]string{"url": laptopURL("http://localhost/", local), "card": review.Card})
}
