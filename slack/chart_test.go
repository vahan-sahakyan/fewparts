package slack

import (
	"encoding/json"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/tools"
)

// Slack draws charts itself. What doesn't fit there comes in words.
func TestChart(t *testing.T) {
	f := newFake(t)
	a := agent(&coretest.FakeMemory{}, nil, &shell{})
	a.Tools = append(a.Tools, tools.Chart{})
	_, stop := f.start(a)
	defer stop()
	got := f.asks(room, "", "/chart folder,size\n/srv/media/photos/2026,2G\nmusic,512M")
	want := `[{"chart":{"axis_config":{"categories":["/srv/medi…hotos/2026","music"],"y_label":"GB"},"series":[{"data":[{"label":"/srv/medi…hotos/2026","value":2},{"label":"music","value":0.5}],"name":"size"}],"type":"bar"},"title":"Chart","type":"data_visualization"}]`
	if b, _ := json.Marshal(got.blocks); string(b) != want || got.text != "Chart" || got.thread == "" {
		t.Errorf("got %+v, %s", got, b)
	}
	if got := f.asks(room, "", "/chart /srv/media/one/photos/2026,2\n/srv/media/two/photos/2026,3"); got.shows() != "Chart\n/srv/media/one/photos/2026: 2\n/srv/media/two/photos/2026: 3" {
		t.Errorf("two names that look the same: %+v", got)
	}
	f.mu.Lock()
	f.simple = true
	f.mu.Unlock()
	if got := f.asks(room, "", "/chart a,1\nb,2"); got.blocks != nil || got.text != "Chart\na: 1\nb: 2" {
		t.Errorf("a workspace without charts: %+v", got)
	}
}
