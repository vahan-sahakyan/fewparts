// Package desired keeps something the way you described it.
// It is the idea behind a Kubernetes operator, without Kubernetes.
package desired

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// System is the thing being managed: DNS records, containers, files, users.
// Set and Remove must be safe to repeat.
type System interface {
	List(ctx context.Context) (map[string]string, error) // name to its settings
	Set(ctx context.Context, name, settings string) error
	Remove(ctx context.Context, name string) error
}

// Once compares the whole picture and fixes every difference.
// One failure does not stop the rest; the next round tries it again.
func Once(ctx context.Context, want map[string]string, s System) error {
	have, err := s.List(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for name, settings := range want {
		if now, ok := have[name]; !ok || now != settings {
			if err := s.Set(ctx, name, settings); err != nil {
				errs = append(errs, fmt.Errorf("set %s: %w", name, err))
			}
		}
	}
	for name := range have {
		if _, ok := want[name]; !ok {
			if err := s.Remove(ctx, name); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// Loop runs Once now and then every so often, until ctx ends.
// If want cannot be read, it changes nothing: an unreadable file must not mean "remove everything".
func Loop(ctx context.Context, every time.Duration, want func() (map[string]string, error), s System) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		w, err := want()
		if err == nil {
			err = Once(ctx, w, s)
		}
		if err != nil {
			log.Print("will try again: ", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
