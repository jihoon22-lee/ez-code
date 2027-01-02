package ade

import (
	"context"
	"errors"
	"fmt"
	"maps"
)

// What a Provider says the sessions of one Workspace are at. refreshScope brings
// up to date what the screens show and makes do with what it can read. This only
// looks, and fails instead: it is asked before something ends for good.

// nativeWork is what one session works on or waits for.
type nativeWork struct {
	title, parent string
	running       bool
	waits         Attention
}

// Why nobody can say what a Provider does in a Workspace.
var (
	errActivityUnknown = errors.New("실행 상태를 확인하지 못했습니다.")
	errUnplacedRequest = errors.New("어느 세션의 것인지 알 수 없는 입력 요청이 남아 있습니다.")
	errUnlinkedSession = errors.New("연결하지 않은 Native 세션이 실행 중입니다.")
)

// sessionsAtWork lists the sessions that run or wait for the user in the
// Workspace p is bound to, by their Native IDs. The answers are from different
// moments: with nothing at work they count only when the stream told nothing in
// between.
func (s *State) sessionsAtWork(ctx context.Context, p *Provider) (map[string]nativeWork, error) {
	news := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.scopeNews[p.ID+"~"+p.workspaceID]
	}
	for range 3 {
		before := news()
		if work, err := s.readWork(ctx, p); err != nil || len(work) > 0 || news() == before {
			return work, err
		}
	}
	return nil, errActivityUnknown
}

func (s *State) readWork(ctx context.Context, p *Provider) (map[string]nativeWork, error) {
	list, err := p.list(ctx)
	if err != nil {
		return nil, err
	}
	active, err := p.activity(ctx)
	if err != nil {
		return nil, err
	}
	requests, err := p.attentionRequests(ctx)
	if err != nil {
		return nil, err // also when only some of them can be read
	}
	listed := make(map[string]obj, len(list))
	var running []string
	hidden := 0
	s.mu.Lock()
	for _, item := range list {
		m := object(item)
		id := str(m["id"])
		listed[id] = m
		switch {
		case !executing(active[id]) || p.sessionDirectory(m) != p.workspace:
		case s.importAllows(p.workspaceID, p.ID, id):
			running = append(running, id)
		default:
			hidden++
		}
	}
	s.placeGlobalRequests(p, requests, running, hidden)
	s.mu.Unlock()

	waits := attentionCounts(requests)
	if _, unplaced := waits[globalSession]; unplaced {
		return nil, errUnplacedRequest
	}
	maps.DeleteFunc(active, func(_, status string) bool { return !executing(status) })
	ids := maps.Clone(waits)
	for id := range active {
		ids[id] = waits[id]
	}
	work := map[string]nativeWork{}
	for id, waiting := range ids {
		m := listed[id]
		if m == nil {
			// The Provider names what works in all its folders, and its list can
			// leave a session out. Only a folder nobody knows yet is asked for.
			s.mu.Lock()
			row, known := s.sessions[p.ID+"~"+id]
			s.mu.Unlock()
			if known && row.Workspace != p.workspaceID {
				continue
			}
			value, err := p.call(ctx, "GET", p.sessionPath(id), nil)
			if err != nil {
				return nil, err
			}
			if m = object(p.unwrap(value)); str(m["id"]) != id {
				return nil, fmt.Errorf("the Provider does not show session %s", id)
			}
		}
		switch p.sessionDirectory(m) {
		case "":
			return nil, fmt.Errorf("the folder of session %s is not known", id)
		case p.workspace:
		default:
			continue
		}
		s.mu.Lock()
		linked := s.importAllows(p.workspaceID, p.ID, id)
		s.mu.Unlock()
		if !linked {
			return nil, errUnlinkedSession
		}
		work[id] = nativeWork{title: str(m["title"]), parent: str(m["parentID"]), running: active[id] != "", waits: waiting}
	}
	return work, nil
}
