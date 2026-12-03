package ade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Exercise native CRUD on uniquely named, disposable sessions in the demo profile.
var errNoProvider = errors.New("실행 중인 Provider가 없습니다.")

func (s *State) checkNative(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var list []*Provider
	for _, p := range s.providerList() {
		c := s.controls[p.ID]
		if !c.admission.TryRLock() {
			continue
		}
		s.mu.Lock()
		ready := c.lifecycle == "running" && s.providers[p.ID] == p && s.health[p.ID].API
		s.mu.Unlock()
		if !ready {
			c.admission.RUnlock()
			continue
		}
		defer c.admission.RUnlock()
		list = append(list, p)
	}
	if len(list) == 0 {
		return errNoProvider
	}
	for _, p := range list {
		choices := p.choices()
		if len(choices.models) == 0 || len(choices.agents) == 0 {
			return fmt.Errorf("%s: no selectable model or agent", p.ID)
		}
		if err := s.checkProvider(ctx, p, choices, list); err != nil {
			return fmt.Errorf("%s: %w", p.ID, err)
		}
		for _, other := range list {
			if p == other {
				continue
			}
			req, _ := http.NewRequestWithContext(ctx, "GET", p.address+p.path("/session", "/api/session"), nil)
			req.SetBasicAuth("opencode", other.password)
			res, err := p.client.Do(req)
			if err != nil {
				return err
			}
			res.Body.Close()
			if res.StatusCode != 401 && res.StatusCode != 403 {
				return errors.New("provider credential isolation failed")
			}
		}
	}
	return nil
}
func (s *State) checkProvider(ctx context.Context, p *Provider, choices nativeCatalog, providers []*Provider) (err error) {
	title := "ez-code-check-" + token()[:16]
	created, err := p.create(ctx, title, choices.agents[0], choices.models[0])
	if err != nil {
		return err
	}
	id := str(created["id"])
	if id == "" || str(created["title"]) != title {
		return errors.New("unexpected native create response")
	}
	path := p.sessionPath(id)
	defer func() {
		_, cleanup := p.call(ctx, "DELETE", path, nil)
		if cleanup != nil {
			err = errors.Join(err, cleanup)
		}
	}()
	if _, err = p.call(ctx, "PATCH", path, obj{"title": title + "-updated"}); err != nil {
		return err
	}
	result, err := p.call(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	if str(object(p.unwrap(result))["title"]) != title+"-updated" {
		return errors.New("native update not visible")
	}
	if _, err = p.messages(ctx, id); err != nil {
		return err
	}
	for _, other := range providers {
		list, err := other.list(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, item := range list {
			if str(object(item)["title"]) == title+"-updated" {
				found = true
				break
			}
		}
		if found != (other == p) {
			return errors.New("native session list isolation failed")
		}
	}
	return nil
}
