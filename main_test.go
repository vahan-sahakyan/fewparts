package main

import (
	"context"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

type model struct{}

func (model) Complete(context.Context, string, ...string) (string, error) { return "locked out", nil }

func TestKeepTitled(t *testing.T) {
	keepTitled(t.Context(), core.Core{}, time.Millisecond)() // no model: nothing to stop

	c := core.Core{Memory: &coretest.FakeMemory{}, Model: model{}}
	c.Save(t.Context(), "The spare key is under the flowerpot", false)
	stop := keepTitled(t.Context(), c, time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	stop() // from here on nothing touches the notes
	if got, err := c.Find(t.Context(), "locked"); err != nil || len(got) != 1 {
		t.Errorf("got %v, %v", got, err)
	}
}
