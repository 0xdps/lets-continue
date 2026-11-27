package importer

import (
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

func TestParseRequestsExport(t *testing.T) {
	raw := []byte(`{
	  "requests": [
	    {
	      "message": {"text": "how does sync work"},
	      "response": [{"value": "local first"}]
	    }
	  ]
	}`)
	events, err := Parse(raw, "imported-1", time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Actor != model.ActorUser || events[1].Text != "local first" {
		t.Fatalf("%#v", events)
	}
	if events[0].SourceIDE != model.SourceImport {
		t.Fatal(events[0].SourceIDE)
	}
}
