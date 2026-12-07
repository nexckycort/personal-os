package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/audit"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
	"github.com/nexckycort/personal-os/internal/tasks"
)

// Dispatcher is the single entry point that executes actions. CLI, dashboard,
// MCP and automations all go through Execute, so validation, authorization,
// approvals, auditing and events are applied uniformly.
type Dispatcher struct {
	Registry         *actions.Registry
	Permissions      *permissions.Engine
	Approvals        *approvals.Store
	Audit            *audit.Log
	Bus              *events.Bus
	Tasks            *tasks.Manager
	Log              *slog.Logger
	RequireApprovals bool
}

// Execute runs an action on behalf of id.
func (d *Dispatcher) Execute(ctx context.Context, id security.Identity, requestID, actionID string, req protocol.ExecuteRequest) protocol.ExecuteResponse {
	start := time.Now()
	resp := protocol.ExecuteResponse{ExecutionID: approvals.NewID("exec"), ActionID: actionID, DryRun: req.DryRun}
	entry := protocol.AuditEntry{
		Time: start, RequestID: requestID, ExecutionID: resp.ExecutionID, ClientID: id.ID,
		ClientKind: id.Kind, ActionID: actionID, DryRun: req.DryRun,
	}
	fail := func(err error) protocol.ExecuteResponse {
		pe := protocol.AsError(err)
		resp.Status = protocol.ExecFailed
		resp.Error = pe
		resp.DurationMS = time.Since(start).Milliseconds()
		entry.Status = protocol.ExecFailed
		entry.ErrorCode = pe.Code
		entry.DurationMS = resp.DurationMS
		d.record(ctx, entry)
		return resp
	}

	a, ok := d.Registry.Get(actionID)
	if !ok {
		return fail(protocol.Errorf(protocol.CodeActionNotFound, "unknown action %q", actionID))
	}
	entry.Risk = a.Def.Risk

	input, err := actions.NormalizeInput(req.Input)
	if err != nil {
		return fail(protocol.Errorf(protocol.CodeInvalidInput, "input is not valid JSON: %v", err))
	}
	entry.InputHash = approvals.HashInput(actionID, input)

	// Authorization first: unauthorized clients learn nothing else.
	if err := d.Permissions.Check(ctx, id, a.Def.Permissions); err != nil {
		return fail(err)
	}
	if err := a.Validate(input); err != nil {
		return fail(err)
	}
	if req.DryRun && !a.Def.DryRun {
		return fail(protocol.Errorf(protocol.CodeDryRunUnsupported, "action %s does not support dry-run", actionID))
	}
	if av := d.Registry.Availability(ctx, a); av.Status == protocol.Unavailable {
		e := protocol.ErrUnavailable(a.Def.Capability+" is unavailable", av.Reason)
		for k, v := range av.Details {
			e = e.WithDetail(k, v)
		}
		return fail(e)
	}

	needsApproval := !req.DryRun && (a.Def.RequiresConfirmation || (a.Def.Risk == protocol.RiskDangerous && d.RequireApprovals))
	if needsApproval {
		if req.ApprovalID == "" {
			summary := actionID
			if a.Def.Summarize != nil {
				summary = a.Def.Summarize(input)
			}
			apr, err := d.Approvals.Create(ctx, approvals.Request{
				ActionID: actionID, Input: input, RequestedBy: id.ID, RequesterKind: id.Kind,
				ExecutionID: resp.ExecutionID, Risk: a.Def.Risk, Summary: summary,
			})
			if err != nil {
				return fail(err)
			}
			d.Bus.Publish("approval.requested", apr)
			resp.Status = protocol.ExecApprovalRequired
			resp.Approval = &apr
			resp.Error = protocol.Errorf(protocol.CodeApprovalRequired, "action %s requires approval", actionID).WithDetail("approval_id", apr.ID)
			resp.DurationMS = time.Since(start).Milliseconds()
			entry.Status = protocol.ExecApprovalRequired
			entry.DurationMS = resp.DurationMS
			d.record(ctx, entry)
			return resp
		}
		if err := d.Approvals.Consume(ctx, req.ApprovalID, actionID, input, id.ID); err != nil {
			return fail(err)
		}
	}

	x := &actions.Exec{ExecutionID: resp.ExecutionID, ClientID: id.ID, ClientKind: id.Kind, DryRun: req.DryRun}
	d.Bus.Publish("action.started", map[string]string{"execution_id": resp.ExecutionID, "action_id": actionID, "client_id": id.ID})

	if a.Def.Mode == protocol.ModeTask || req.Background {
		taskID, err := d.Tasks.Start(ctx, tasks.Spec{
			ActionID: actionID, ExecutionID: resp.ExecutionID, ClientID: id.ID, Timeout: a.Def.Timeout,
			Run: func(tctx context.Context, progress func(float64, string)) (any, error) {
				x.Progress = progress
				return a.Run(tctx, input, x)
			},
			OnDone: func(status string, err error, dur time.Duration) {
				e := entry
				e.Time = time.Now()
				e.Status = status
				e.DurationMS = dur.Milliseconds()
				if err != nil {
					e.ErrorCode = protocol.AsError(err).Code
				}
				d.record(ctx, e)
				d.publishResult(actionID, resp.ExecutionID, err)
			},
		})
		if err != nil {
			return fail(err)
		}
		resp.Status = protocol.ExecAccepted
		resp.TaskID = taskID
		resp.DurationMS = time.Since(start).Milliseconds()
		return resp
	}

	rctx, cancel := context.WithTimeout(ctx, a.Def.Timeout)
	defer cancel()
	out, err := safeRun(rctx, a, input, x)
	switch {
	case errors.Is(rctx.Err(), context.DeadlineExceeded):
		// A handler that ignores its context and returns late still timed out.
		err = protocol.Errorf(protocol.CodeTimeout, "action %s timed out after %s", actionID, a.Def.Timeout)
	case err != nil && errors.Is(err, context.Canceled):
		err = protocol.Errorf(protocol.CodeCancelled, "action %s cancelled", actionID)
	}
	if err != nil {
		d.publishResult(actionID, resp.ExecutionID, err)
		return fail(err)
	}
	b, merr := json.Marshal(out)
	if merr != nil {
		return fail(merr)
	}
	resp.Status = protocol.ExecCompleted
	resp.Output = b
	resp.DurationMS = time.Since(start).Milliseconds()
	entry.Status = protocol.ExecCompleted
	entry.DurationMS = resp.DurationMS
	d.record(ctx, entry)
	d.publishResult(actionID, resp.ExecutionID, nil)
	return resp
}

func safeRun(ctx context.Context, a *actions.Action, input json.RawMessage, x *actions.Exec) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = protocol.Errorf(protocol.CodeInternal, "action panicked: %v", r)
		}
	}()
	return a.Run(ctx, input, x)
}

func (d *Dispatcher) publishResult(actionID, execID string, err error) {
	if err != nil {
		d.Bus.Publish("action.failed", map[string]any{"execution_id": execID, "action_id": actionID, "error": protocol.AsError(err)})
		return
	}
	d.Bus.Publish("action.completed", map[string]string{"execution_id": execID, "action_id": actionID})
}

// record writes the audit entry. It must persist even when the request was
// cancelled (or, for tasks, long finished), so the context keeps its values
// but drops cancellation.
func (d *Dispatcher) record(ctx context.Context, e protocol.AuditEntry) {
	if err := d.Audit.Record(context.WithoutCancel(ctx), e); err != nil {
		d.Log.Error("audit write failed", "err", err, "execution_id", e.ExecutionID)
	}
	d.Log.Info("action", "request_id", e.RequestID, "execution_id", e.ExecutionID, "action_id", e.ActionID,
		"client_id", e.ClientID, "status", e.Status, "error_code", e.ErrorCode, "duration_ms", e.DurationMS)
}
