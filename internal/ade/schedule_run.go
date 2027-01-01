package ade

import (
	"context"
	"errors"
	"net/http"
	"time"

	"ez-code/internal/progress"
	"ez-code/internal/tasks"
)

// A run of a schedule can be work on a task (internal/tasks): its session is
// then given the task, as when the user does that. And its session can work in
// a Worktree that is made for the run, under the run's ID.

// task is the task that a schedule works on.
func (c *scheduler) task(ctx context.Context, sc schedule) (tasks.Task, error) {
	place, err := c.s.tasks.place(ctx, sc.Project)
	if err != nil {
		return tasks.Task{}, err
	}
	return c.s.tasks.store.Task(ctx, place, sc.Task)
}

// checkTask looks up the task a schedule names, for check. One that is gone
// does not keep the user from turning the schedule off.
func (c *scheduler) checkTask(ctx context.Context, sc *schedule, target bool) *requestError {
	var refusal *tasks.Refusal
	task, err := c.task(ctx, *sc)
	if err == nil && sc.Enabled {
		err = task.Assignable()
	}
	if err == nil {
		sc.Task = task.ID
		sc.told, err = task.Prompt(sc.Text, false)
	}
	switch {
	case errors.Is(err, tasks.ErrNotFound) && !sc.Enabled && !target:
		return nil
	case errors.Is(err, tasks.ErrNotFound):
		return refuse(http.StatusBadRequest, "맡길 작업을 찾을 수 없습니다.")
	case errors.As(err, &refusal):
		return refuse(http.StatusConflict, refusal.Text)
	case err != nil:
		return refuse(http.StatusInternalServerError, "작업을 읽지 못했습니다.")
	}
	return nil
}

func passedRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: runPassed, detail: detail}
}

// excused is why a run is not made although it could be. A task that is
// deleted or done needs no more runs. A repeating one leaves out a run while its
// task is on hold, and, with a task or every so many minutes, while the session
// of an earlier run is still at work: they would pile up, and agents would work
// on the same thing side by side. "지금 실행" (due 0) and a run for a certain
// moment are what the user asked for.
func (c *scheduler) excused(ctx context.Context, sc schedule, due int64) *scheduleOutcome {
	if out := c.wentOn(ctx, sc, due); out != nil {
		return out
	}
	repeats := due > 0 && sc.Repeat != repeatOnce
	sessions := []string{sc.ran}
	if sc.Session != "" {
		sessions[0] = storedKey(sc.storageScope, sc.Session)
	}
	if sc.Task != "" {
		task, err := c.task(ctx, sc)
		switch {
		case errors.Is(err, tasks.ErrNotFound):
			return disabledRun("맡길 작업이 삭제되어 예약을 껐습니다.")
		case err != nil:
			return deferredRun("작업을 읽지 못해 다시 시도합니다.")
		case task.Status == tasks.Done && due > 0:
			return &scheduleOutcome{status: runEnded, detail: "작업을 완료해 예약을 마쳤습니다.", disable: true}
		case task.Status == tasks.Done:
			out := refusedRun(task.Assignable(), scheduleOutcome{})
			return &out
		case task.Status == tasks.Held && repeats:
			return passedRun("작업이 보류 중이라 건너뛰었습니다.")
		}
		for _, link := range task.Links {
			if link.Role == tasks.Assigned {
				sessions = append(sessions, link.Target)
			}
		}
	} else if sc.Repeat != repeatInterval {
		return nil
	}
	if !repeats {
		return nil
	}
	return c.s.inTheWay(sessions)
}

// inTheWay is why a run is left out for one of these sessions, and for which,
// or nil when all of them are through. One that waits for an answer comes
// first: nothing goes on there before the user has given it.
func (s *State) inTheWay(stored []string) (out *scheduleOutcome) {
	now := time.Now().UnixMilli()
	for _, session := range stored {
		if run, _, ok := s.runOf(session, now); !(ok && run.Working) && !s.isChecked(session) {
			continue
		}
		s.mu.Lock()
		key, _ := s.activeKey(session)
		r := s.progress[key]
		asks := r != nil && s.summary(s.sessions[key], r, now).State == progress.Reply
		s.mu.Unlock()
		if asks {
			out = passedRun("세션이 응답을 기다리고 있어 건너뛰었습니다.")
			out.session = key
			return out
		}
		if out == nil {
			out = passedRun("세션이 아직 실행 중이라 건너뛰었습니다.")
			out.session = key
		}
	}
	return out
}

// refusedRun is what became of a run that could not be queued.
func refusedRun(err error, retry scheduleOutcome) scheduleOutcome {
	var refused *requestError
	var refusal *tasks.Refusal
	switch {
	case errors.Is(err, tasks.ErrNotFound):
		return *disabledRun("맡길 작업이 삭제되어 예약을 껐습니다.")
	case errors.As(err, &refused):
		return *failedRun(refused.message)
	case errors.As(err, &refusal):
		return *failedRun(refusal.Text)
	}
	return retry
}

// open opens the session of a run.
func (c *scheduler) open(ctx context.Context, sc schedule, id string) (string, error) {
	limit, title, branch := scheduleCallLimit, scheduleSessionTitle(sc), "schedule-"+c.now().In(c.loc).Format("20060102-1504")
	if sc.Task != "" {
		task, err := c.task(ctx, sc)
		if err != nil {
			return "", refuse(http.StatusConflict, "작업을 읽지 못했습니다.")
		}
		branch = taskBranch(task)
		if sc.Title == "" {
			title = taskSessionTitle(task)
		}
	}
	var own *ownWorktree
	if sc.Worktree {
		limit, own = assignTimeLimit, &ownWorktree{id: id, usual: branch}
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	key, _, err := c.s.openSessionIn(ctx, &sc.storageScope, sessionRequest{Provider: sc.Provider, Agent: sc.Agent, Model: sc.Model, Variant: sc.Variant,
		Project: sc.Project, Workspace: sc.Workspace, Title: title, Preset: sc.Preset}, own)
	return key, err
}

// place is where the session of a run works: in the schedule's Workspace, or
// in the Worktree that was made for the run, which its task is then linked to.
// It is "" when there is none yet.
func (c *scheduler) place(ctx context.Context, sc schedule, id string) (workspace string, links []tasks.Link, err error) {
	if !sc.Worktree {
		return sc.Workspace, nil, nil
	}
	tree, found, err := c.s.managedTrees.made(ctx, id)
	if err != nil || !found {
		return "", nil, err
	}
	return tree.Workspace, []tasks.Link{tree.link()}, nil
}
