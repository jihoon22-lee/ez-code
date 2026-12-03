package ade

import (
	"context"
	"errors"
	"fmt"
)

// Exercise native CRUD on uniquely named, disposable sessions in the demo profile.
func (s *State) checkNative(ctx context.Context) (err error) {
	for _, p := range s.providers {
		if err = s.checkProvider(ctx, p); err != nil {
			return fmt.Errorf("%s: %w", p.ID, err)
		}
	}
	return nil
}
func (s *State) checkProvider(ctx context.Context, p *Provider) (err error) {
	title := "ez-code-check-" + token()[:16]
	created, err := p.create(ctx, title, p.agents[0], p.models[0])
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
	for _, other := range s.providers {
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
