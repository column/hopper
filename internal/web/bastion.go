package web

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/site"
)

// Bastion is the bastion site's lifecycle, which the page drives: Ben starts
// it with one PIN and touch, and can stop it or decline to start it.
type Bastion interface {
	Status() site.BastionStatus
	Start() error
	Stop() error
	Decline()
	EnterPIN(pin string) error
}

func (s *Server) bastionStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.bastion.Status())
}

func (s *Server) startBastion(w http.ResponseWriter, _ *http.Request) {
	s.bastionCall(w, s.bastion.Start)
}

func (s *Server) stopBastion(w http.ResponseWriter, _ *http.Request) {
	s.bastionCall(w, s.bastion.Stop)
}

func (s *Server) declineBastion(w http.ResponseWriter, _ *http.Request) {
	s.bastionCall(w, func() error {
		s.bastion.Decline()
		return nil
	})
}

// enterPIN hands ssh the PIN Ben typed. It is never logged.
func (s *Server) enterPIN(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIN string `json:"pin"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.bastionCall(w, func() error { return s.bastion.EnterPIN(body.PIN) })
}

func (s *Server) bastionCall(w http.ResponseWriter, call func() error) {
	if err := call(); err != nil {
		if errors.Is(err, site.ErrBastionBusy) {
			writeError(w, http.StatusConflict, codeConflict, err.Error())
			return
		}
		slog.Error("bastion call failed", "err", err)
		writeError(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	writeJSON(w, s.bastion.Status())
}
