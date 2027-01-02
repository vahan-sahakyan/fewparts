package slack

import (
	"encoding/json"
	"strings"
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
	want := `[{"chart":{"axis_config":{"categories":["/srv/medi…hotos/2026","music"],"y_label":"GB"},"series":[{"data":[{"label":"/srv/medi…hotos/2026","value":2},{"label":"music","value":0.5}],"name":"size"}],"type":"bar"},"title":"Chart","type":"data_visualization"},{"elements":[{"text":"Highest: /srv/media/photos/2026 (2 GB). Lowest: music (0.5 GB).","type":"plain_text"}],"type":"context"}]`
	if b, _ := json.Marshal(got.blocks); string(b) != want || got.text != "Chart" || got.thread == "" {
		t.Errorf("got %+v, %s", got, b)
	}
	got = f.asks(room, "", "/chart a,5 km\nb,10 miles")
	if b, _ := json.Marshal(got.blocks); !strings.HasSuffix(string(b), `"type":"data_visualization"},{"elements":[{"text":"Highest: b (16.1 km). Lowest: a (5 km).\nConverted from miles: 10 mi = 16.1 km.","type":"plain_text"}],"type":"context"}]`) {
		t.Errorf("without the note: %s", b)
	}
	if got := f.asks(room, "", "/chart /srv/media/one/photos/2026,2\n/srv/media/two/photos/2026,3"); got.shows() != "Chart\n/srv/media/one/photos/2026: 2\n/srv/media/two/photos/2026: 3\nHighest: /srv/media/two/photos/2026 (3). Lowest: /srv/media/one/photos/2026 (2)." {
		t.Errorf("two names that look the same: %+v", got)
	}
	f.mu.Lock()
	f.simple = true
	f.mu.Unlock()
	if got := f.asks(room, "", "/chart a,1\nb,2"); got.blocks != nil || got.text != "Chart\na: 1\nb: 2\nHighest: b (2). Lowest: a (1)." {
		t.Errorf("a workspace without charts: %+v", got)
	}
}
