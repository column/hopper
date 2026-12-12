package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

type Handler func(ctx context.Context, params json.RawMessage) (any, error)

type ErrorCode string

const (
	CodeUnknownMethod ErrorCode = "unknown_method"
	CodeInvalidParams ErrorCode = "invalid_params"
	CodeNotFound      ErrorCode = "not_found"
	CodeInternal      ErrorCode = "internal"
)

var errInvalidParams = errors.New("invalid params")

func (srv *Server) registerMethods() map[string]Handler {
	return map[string]Handler{
		"task.create":      srv.taskCreate,
		"task.new":         srv.taskNew,
		"task.list":        srv.taskList,
		"task.promote":     srv.taskPromote,
		"task.plan":        srv.taskPlan,
		"task.say":         srv.taskSay,
		"chat.new":         srv.chatNew,
		"chat.close":       srv.chatClose,
		"task.close":       srv.taskClose,
		"task.agent":       srv.taskAgent,
		"task.restart":     srv.taskRestart,
		"task.landed":      srv.taskLanded,
		"task.land_check":  srv.taskLandCheck,
		"task.deployed":    srv.taskDeployed,
		"task.ready":       srv.taskReady,
		"task.set":         srv.taskSet,
		"session.event":    srv.sessionEvent,
		"session.send":     srv.sessionSend,
		"session.list":     srv.sessionList,
		"event.list":       srv.eventList,
		"request.ask":      srv.requestAsk,
		"request.review":   srv.requestReview,
		"request.answer":   srv.requestAnswer,
		"request.list":     srv.requestList,
		"request.withdraw": srv.requestWithdraw,
		"doc.show":         srv.docShow,
		"doc.hide":         srv.docHide,
		"image.attach":     srv.imageAttach,
		"image.list":       srv.imageList,
		"thread.reply":     srv.threadReply,
		"brief.set":        srv.briefSet,
		"brief.get":        srv.briefGet,
		"todo.add":         srv.todoAdd,
		"todo.start":       srv.todoStart,
		"todo.done":        srv.todoDone,
		"todo.drop":        srv.todoDrop,
		"todo.list":        srv.todoList,
		"task.done":        srv.taskDone,
		"later.file":       srv.laterFile,
		"later.list":       srv.laterList,
		"wait.until":       srv.waitUntil,
		"check.add":        srv.checkAdd,
		"check.report":     srv.checkReport,
		"check.list":       srv.checkList,
		"loop.feedback":    srv.loopFeedback,
		"loop.approve":     srv.loopApprove,
		"loop.ready":       srv.loopReady,
		"link.set":         srv.linkSet,
		"link.remove":      srv.linkRemove,
		"clip.set":         srv.clipSet,
		"clip.remove":      srv.clipRemove,
		"clip.list":        srv.clipList,
		"run.raise":        srv.runRaise,
		"run.wait":         srv.runWait,
		"run.ack":          srv.runAck,
		"run.withdraw":     srv.runWithdraw,
		"run.list":         srv.runList,
		"run.show":         srv.runShow,
		"parent.track":     srv.parentTrack,
		"parent.create":    srv.parentCreate,
		"parent.untrack":   srv.parentUntrack,
		"parent.list":      srv.parentList,
		"parent.set_repo":  srv.parentSetRepo,
		"plan.file":        srv.planFile,
		"plan.create":      srv.planCreate,
		"plan.suggest":     srv.planSuggest,
		"plan.suggestions": srv.planSuggestions,
		"plan.pause":       srv.planPause,
		"plan.resume":      srv.planResume,
		"plan.redirect":    srv.planRedirect,
		"plan.retro":       srv.planRetro,
		"plan.decided":     srv.planDecided,
		"retro.add":        srv.retroAdd,
		"ticket.show":      srv.ticketShow,
		"ticket.state":     srv.ticketState,
		"run_grant.raise":  srv.grantRaise,
		"pairing.create":   srv.pairingCreate,
		"daemon.status":    srv.daemonStatus,
	}
}

func decode(params json.RawMessage, v any) error {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	if err := json.Unmarshal(params, v); err != nil {
		return fmt.Errorf("%w: %w", errInvalidParams, err)
	}
	return nil
}

func required(name, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: missing %s", errInvalidParams, name)
	}
	return nil
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalidParams, fmt.Sprintf(format, args...))
}

func CodeOf(err error) ErrorCode {
	switch {
	case errors.Is(err, errInvalidParams), errors.Is(err, harness.ErrUnknownHook), errors.Is(err, validate.ErrInvalid):
		return CodeInvalidParams
	case errors.Is(err, store.ErrNotFound):
		return CodeNotFound
	default:
		return CodeInternal
	}
}
