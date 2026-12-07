package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
)

func (e *Engine) runSteps(ctx context.Context, st *runState) error {
	total := 0
	for _, s := range st.def.Steps {
		total += max(1, len(s.Parallel))
	}
	done := 0
	invalid := 0
	for _, s := range st.def.Steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if st.opts.Progress != nil {
			st.opts.Progress(float64(done)/float64(total), "step "+s.label())
		}
		if c := s.OnlyIf; c != nil && !st.opts.DryRun {
			st.mu.Lock()
			out := st.byID[c.Step]
			st.mu.Unlock()
			if !fieldEquals(out, c.Field, c.Equals) {
				st.append(StepResult{ID: s.ID, Action: s.Action, Status: "skipped"})
				done += max(1, len(s.Parallel))
				continue
			}
		}
		if len(s.Parallel) > 0 {
			var wg sync.WaitGroup
			results := make([]StepResult, len(s.Parallel))
			for i, sub := range s.Parallel {
				wg.Go(func() {
					results[i] = e.execStep(ctx, st, sub.asStep())
				})
			}
			wg.Wait()
			var firstErr error
			for i, r := range results {
				st.append(r)
				if r.Error != nil && !s.Parallel[i].ContinueOnError && firstErr == nil && r.Status != "ok" {
					firstErr = fmt.Errorf("parallel step %s failed: %w", r.Action, r.Error)
				}
			}
			done += len(s.Parallel)
			if st.opts.DryRun {
				for _, r := range results {
					if r.Error != nil {
						invalid++
					}
				}
				continue
			}
			if firstErr != nil && !s.ContinueOnError {
				return firstErr
			}
			continue
		}
		r := e.execStep(ctx, st, s)
		st.append(r)
		done++
		if st.opts.DryRun {
			// Dry-run checks every step and reports all problems.
			if r.Error != nil {
				invalid++
			}
			continue
		}
		if r.Error != nil && !s.ContinueOnError {
			return fmt.Errorf("step %s failed: %w", s.label(), r.Error)
		}
	}
	if invalid > 0 {
		var probs []string
		st.mu.Lock()
		for _, r := range st.rec.Steps {
			if r.Error != nil {
				probs = append(probs, r.Action+": "+r.Error.Message)
			}
		}
		st.mu.Unlock()
		return protocol.Errorf(protocol.CodeInvalidInput, "dry-run found %d invalid step(s): %s", invalid, strings.Join(probs, "; "))
	}
	if st.opts.Progress != nil {
		st.opts.Progress(1, "done")
	}
	return nil
}

func (st *runState) append(r StepResult) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.rec.Steps = append(st.rec.Steps, r)
	if r.ID != "" && r.output != nil {
		st.byID[r.ID] = r.output
	}
}

func retryable(code string) bool {
	switch code {
	case protocol.CodeTimeout, protocol.CodeExternalFailure, protocol.CodeBusy, protocol.CodeInternal, protocol.CodeCapabilityUnavailable:
		return true
	}
	return false
}

func (e *Engine) execStep(ctx context.Context, st *runState, s Step) StepResult {
	start := time.Now()
	res := StepResult{ID: s.ID, Action: s.Action}
	finish := func() StepResult { res.DurationMS = time.Since(start).Milliseconds(); return res }

	inputAny, err := substitute(s.Input, st.vars)
	if err != nil {
		res.Status, res.Error = RunFailed, protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
		return finish()
	}
	input, _ := json.Marshal(inputAny)

	if s.Action == RunAction {
		return e.execNested(ctx, st, s, input, start)
	}

	if st.opts.DryRun {
		res.Status = "ok"
		if err := e.dryCheck(ctx, st.ident, s.Action, input); err != nil {
			res.Status, res.Error = "invalid", protocol.AsError(err)
		}
		return finish()
	}

	var timeout time.Duration
	if s.Timeout != "" {
		timeout, _ = time.ParseDuration(s.Timeout)
	}
	approvalID := ""
	for attempt := 0; attempt <= s.Retries; attempt++ {
		res.Attempts = attempt + 1
		sctx, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			sctx, cancel = context.WithTimeout(ctx, timeout)
		}
		out, perr := e.execOnce(sctx, st, s, input, &res, &approvalID)
		cancel()
		if perr == nil {
			res.Status, res.Error, res.output = RunCompleted, nil, out
			return finish()
		}
		res.Error = perr
		if res.Status != "approval_pending" {
			res.Status = RunFailed
		}
		if ctx.Err() != nil || !retryable(perr.Code) || attempt == s.Retries {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(1<<attempt) * e.PollInterval):
		}
	}
	return finish()
}

// execOnce executes through the dispatcher, handling approvals and tasks.
func (e *Engine) execOnce(ctx context.Context, st *runState, s Step, input json.RawMessage, res *StepResult, approvalID *string) (json.RawMessage, *protocol.Error) {
	req := protocol.ExecuteRequest{Input: input, ApprovalID: *approvalID}
	resp := e.Exec.Execute(ctx, st.ident, approvals.NewID("req"), s.Action, req)
	res.ExecutionID = resp.ExecutionID
	if resp.Status == protocol.ExecApprovalRequired && resp.Approval != nil {
		res.ApprovalID = resp.Approval.ID
		if st.policy != OnApprovalWait {
			res.Status = "approval_pending"
			return nil, protocol.Errorf(protocol.CodeApprovalRequired, "step %s requires approval %s (policy: fail)", s.label(), resp.Approval.ID).WithDetail("approval_id", resp.Approval.ID)
		}
		e.setStatus(ctx, st, RunWaiting)
		if st.opts.Progress != nil {
			st.opts.Progress(-1, "waiting for approval "+resp.Approval.ID)
		}
		if err := e.waitApproval(ctx, resp.Approval.ID); err != nil {
			return nil, protocol.AsError(err)
		}
		e.setStatus(ctx, st, RunRunning)
		*approvalID = resp.Approval.ID
		req.ApprovalID = resp.Approval.ID
		resp = e.Exec.Execute(ctx, st.ident, approvals.NewID("req"), s.Action, req)
		res.ExecutionID = resp.ExecutionID
		*approvalID = "" // consumed
	}
	switch resp.Status {
	case protocol.ExecCompleted:
		return resp.Output, nil
	case protocol.ExecAccepted:
		res.TaskID = resp.TaskID
		return e.waitTask(ctx, resp.TaskID)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return nil, protocol.Errorf(protocol.CodeInternal, "unexpected execution status %q", resp.Status)
}

func (e *Engine) waitApproval(ctx context.Context, id string) error {
	t := time.NewTicker(e.PollInterval)
	defer t.Stop()
	for {
		a, err := e.Approvals.Get(ctx, id)
		if err != nil {
			return err
		}
		switch a.Status {
		case protocol.ApprovalApproved:
			return nil
		case protocol.ApprovalRejected:
			return protocol.Errorf(protocol.CodeApprovalRejected, "approval %s was rejected", id)
		case protocol.ApprovalExpired, protocol.ApprovalConsumed:
			return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s is %s", id, a.Status)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (e *Engine) waitTask(ctx context.Context, id string) (json.RawMessage, *protocol.Error) {
	t := time.NewTicker(e.PollInterval)
	defer t.Stop()
	for {
		task, err := e.Tasks.Get(ctx, id)
		if err != nil {
			return nil, protocol.AsError(err)
		}
		switch task.Status {
		case protocol.TaskCompleted:
			return task.Result, nil
		case protocol.TaskFailed, protocol.TaskCancelled, protocol.TaskInterrupted:
			if task.Error != nil {
				return nil, task.Error
			}
			return nil, protocol.Errorf(protocol.CodeExternalFailure, "task %s %s", id, task.Status)
		}
		select {
		case <-ctx.Done():
			return nil, protocol.Errorf(protocol.CodeCancelled, "stopped waiting for task %s (it keeps running)", id)
		case <-t.C:
		}
	}
}

// dryCheck validates an invocation without executing it.
func (e *Engine) dryCheck(ctx context.Context, ident security.Identity, actionID string, input json.RawMessage) error {
	a, ok := e.Registry.Get(actionID)
	if !ok {
		return protocol.Errorf(protocol.CodeActionNotFound, "unknown action %q", actionID)
	}
	if err := e.Auth.Check(ctx, ident, a.Def.Permissions); err != nil {
		return err
	}
	if err := a.Validate(input); err != nil {
		return err
	}
	if av := e.Registry.Availability(ctx, a); av.Status == protocol.Unavailable {
		return protocol.ErrUnavailable(a.Def.Capability+" is unavailable", av.Reason)
	}
	return nil
}

// execNested runs automation.run inline (keeping depth/recursion tracking)
// after checking the caller may execute automations.
func (e *Engine) execNested(ctx context.Context, st *runState, s Step, input json.RawMessage, start time.Time) StepResult {
	res := StepResult{ID: s.ID, Action: s.Action, Attempts: 1}
	var in RunInput
	if err := json.Unmarshal(input, &in); err != nil || in.Name == "" {
		res.Status, res.Error = RunFailed, protocol.Errorf(protocol.CodeInvalidInput, "automation.run needs a name")
	} else if err := e.Auth.Check(ctx, st.ident, []string{"automation.execute"}); err != nil {
		res.Status, res.Error = RunFailed, protocol.AsError(err)
	} else {
		o := RunOptions{Trigger: "automation:" + st.def.Name, Variables: in.Variables, DryRun: st.opts.DryRun || in.DryRun}
		rr, err := e.run(ctx, in.Name, o, st.depth+1, st.stack)
		res.ExecutionID = rr.ID
		res.Status = RunCompleted
		if st.opts.DryRun {
			res.Status = "ok"
		}
		if err != nil {
			res.Status, res.Error = RunFailed, protocol.AsError(err)
		} else {
			res.output, _ = json.Marshal(map[string]any{"status": rr.Status, "run_id": rr.ID})
		}
	}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}
