package journal

import (
	"context"
	"testing"

	"agent-eval/internal/model"
)

func TestExperimentalKeysCannotPoisonReplay(t *testing.T) {
	s := testStore(t)
	t.Setenv("REPLAY_BODY", `{"seq":1,"event":{"source":"jev.native","name":"experimental.jev.loop","id":"x","schema":"1.0.0","version":"v3","data":{"judged":true,"blocked":false,"progress":true,"result":42}}}
{"seq":2,"event":{"source":"intercom.native","name":"experimental.intercom.task","id":"y","schema":"1.0.0","data":{"model":2,"state":true}}}
{"seq":3,"event":{"source":"omp","name":"run.finished","id":"z","schema":"1.0.0","data":{"status":"ended"}}}
`)
	ctx := context.Background()
	head, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []model.Event
	if err = s.Walk(ctx, 0, head, func(r model.Row) { got = append(got, r.Event) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Version != "v3" || got[0].Data.Progress == nil || !*got[0].Data.Progress || got[0].Data.Blocked == nil || *got[0].Data.Blocked || got[1].Data != (model.Data{}) || got[2].Data.Status != "ended" {
		t.Fatalf("bad projection: %+v", got)
	}
}
