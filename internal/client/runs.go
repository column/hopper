package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func (d *Daemon) UnfinishedRuns(ctx context.Context) ([]workflow.RunView, error) {
	ctx, cancel := context.WithTimeout(ctx, d.snapshotTimeout)
	defer cancel()
	reply, err := d.Relay(ctx, http.MethodGet, "/v1/runs/unfinished", nil)
	if err != nil {
		return nil, err
	}
	if err := reply.err(); err != nil {
		return nil, fmt.Errorf("get unfinished runs: %w", err)
	}
	var runs []workflow.RunView
	if err := json.Unmarshal(reply.Body, &runs); err != nil {
		return nil, fmt.Errorf("decode unfinished runs: %w", err)
	}
	return runs, nil
}

// ReportStep posts a step's approval, its output while it runs, or its
// result once it has ended.
func (d *Daemon) ReportStep(
	ctx context.Context,
	runID string,
	rep workflow.StepReport,
) error {
	ctx, cancel := context.WithTimeout(ctx, d.snapshotTimeout)
	defer cancel()
	kind := "result"
	switch rep.State {
	case store.RunApproved:
		kind = "approval"
	case store.RunRunning:
		kind = "output"
	}
	body, err := json.Marshal(rep)
	if err != nil {
		return fmt.Errorf("encode %s of %s: %w", kind, runID, err)
	}
	path := "/v1/runs/" + url.PathEscape(runID) + "/" + kind
	reply, err := d.Relay(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	if err := reply.err(); err != nil {
		return fmt.Errorf("post %s: %w", path, err)
	}
	return nil
}

// SetAsks reports everything the laptop's runs wait on Ben for, replacing
// what it reported before.
func (d *Daemon) SetAsks(ctx context.Context, asks []workflow.Ask) error {
	ctx, cancel := context.WithTimeout(ctx, d.snapshotTimeout)
	defer cancel()
	body, err := json.Marshal(map[string][]workflow.Ask{"asks": asks})
	if err != nil {
		return fmt.Errorf("encode asks: %w", err)
	}
	reply, err := d.Relay(ctx, http.MethodPut, "/v1/asks", body)
	if err != nil {
		return err
	}
	if err := reply.err(); err != nil {
		return fmt.Errorf("put /v1/asks: %w", err)
	}
	return nil
}

// runFileTimeout bounds sending or fetching a plan file, which can be tens
// of megabytes.
const runFileTimeout = 2 * time.Minute

// SaveRunFile sends a step's full output, or a terraform plan's sealed plan file,
// for the devbox to keep.
func (d *Daemon) SaveRunFile(
	ctx context.Context,
	runID string,
	kind workflow.RunFileKind,
	data []byte,
) error {
	ctx, cancel := context.WithTimeout(ctx, runFileTimeout)
	defer cancel()
	path := "/v1/runs/" + url.PathEscape(runID) + "/files/" + url.PathEscape(string(kind))
	reply, err := d.Relay(ctx, http.MethodPut, path, data)
	if err != nil {
		return err
	}
	if err := reply.err(); err != nil {
		return fmt.Errorf("put %s: %w", path, err)
	}
	return nil
}

// PlanFile fetches a terraform plan step's sealed plan file from the devbox.
func (d *Daemon) PlanFile(
	ctx context.Context,
	requestID string,
	step int,
) ([]byte, error) {
	return d.runFile(ctx, requestID, step, workflow.RunFilePlan)
}

// RunOutput fetches the full output the devbox keeps of a step.
func (d *Daemon) RunOutput(
	ctx context.Context,
	requestID string,
	step int,
) ([]byte, error) {
	return d.runFile(ctx, requestID, step, workflow.RunFileOutput)
}

func (d *Daemon) runFile(
	ctx context.Context,
	requestID string,
	step int,
	kind workflow.RunFileKind,
) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, runFileTimeout)
	defer cancel()
	name := "output"
	if kind == workflow.RunFilePlan {
		name = "plan"
	}
	limit := workflow.RunFileLimit(kind)
	path := fmt.Sprintf("/v1/runs/%s/steps/%d/%s", url.PathEscape(requestID), step, name)
	resp, err := d.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if err := (Reply{Status: resp.StatusCode, Body: data}).err(); err != nil {
		return nil, fmt.Errorf("get %s: %w", path, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("get %s: the file is over %d bytes", path, limit)
	}
	return data, nil
}
