package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestInsertAndListFlows(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	base := time.Unix(1700000000, 0)
	if err := st.InsertFlows(ctx, nil); err != nil {
		t.Fatalf("InsertFlows(nil): %v", err)
	}
	err = st.InsertFlows(ctx, []Flow{
		{
			StartedAt: base, EndedAt: base.Add(time.Second), DurationMs: 1000,
			SourceIP: "203.0.113.1", Provider: "main", Label: "a",
			Mode: "plain", Host: "a.example", Port: 80, Method: "GET",
			URL: "http://a.example/", Status: 200, ReqHeaders: "{}", ResHeaders: "{}",
		},
		{
			StartedAt: base.Add(2 * time.Second), EndedAt: base.Add(3 * time.Second), DurationMs: 500,
			SourceIP: "203.0.113.2", Provider: "main", Label: "b",
			Mode: "plain", Host: "b.example", Port: 80, Method: "POST",
			URL: "http://b.example/x", Status: 201, ReqHeaders: `{"X":"1"}`, ResHeaders: "{}",
			ReqBody: []byte("hello"), ReqBytes: 5, ResBytes: 0,
		},
	})
	if err != nil {
		t.Fatalf("InsertFlows: %v", err)
	}

	flows, err := st.Flows(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 2 {
		t.Fatalf("got %d flows, want 2", len(flows))
	}
	if flows[0].Host != "b.example" || flows[1].Host != "a.example" {
		t.Fatalf("order = %q, %q; want newest first", flows[0].Host, flows[1].Host)
	}
	if string(flows[0].ReqBody) != "hello" || flows[0].ReqBytes != 5 || flows[0].Status != 201 {
		t.Fatalf("flow 0 = %+v", flows[0])
	}
	if flows[1].ReqBody != nil || flows[1].ReqTruncated {
		t.Fatalf("flow 1 body = %v trunc = %v", flows[1].ReqBody, flows[1].ReqTruncated)
	}

	limited, err := st.Flows(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || limited[0].Host != "b.example" {
		t.Fatalf("limited = %+v", limited)
	}
}

func TestFlowFilters(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	base := time.Unix(1700000000, 0)
	flow := func(ip, label string, at time.Time) Flow {
		return Flow{StartedAt: at, EndedAt: at, SourceIP: ip, Label: label, Mode: "tunnel", Host: "h", ResBody: []byte("body")}
	}
	if err := st.InsertFlows(ctx, []Flow{
		flow("10.0.0.1", "a", base),
		flow("10.0.0.1", "b", base.Add(time.Hour)),
		flow("10.0.0.2", "a", base),
	}); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		filter FlowFilter
		want   int64
	}{
		"all":               {FlowFilter{}, 3},
		"source":            {FlowFilter{SourceIP: "10.0.0.1"}, 2},
		"label":             {FlowFilter{Label: "a"}, 2},
		"source and label":  {FlowFilter{SourceIP: "10.0.0.1", Label: "a"}, 1},
		"other host":        {FlowFilter{Host: "x"}, 0},
		"source and before": {FlowFilter{SourceIP: "10.0.0.1", StartedBefore: base.Add(time.Minute)}, 1},
	} {
		n, err := st.CountFlows(ctx, c.filter)
		if err != nil {
			t.Fatal(err)
		}
		list, err := st.FlowSummaries(ctx, c.filter, 10)
		if err != nil {
			t.Fatal(err)
		}
		if n != c.want || int64(len(list)) != c.want {
			t.Errorf("%s: count = %d, list = %d, want %d", name, n, len(list), c.want)
		}
	}

	if n, err := st.DeleteFlows(ctx, FlowFilter{SourceIP: "10.0.0.1", StartedBefore: base.Add(time.Minute)}); err != nil || n != 1 {
		t.Fatalf("DeleteFlows = %d, %v", n, err)
	}
	left, err := st.FlowSummaries(ctx, FlowFilter{}, 10)
	if err != nil || len(left) != 2 {
		t.Fatalf("left = %+v, %v", left, err)
	}
	f, err := st.Flow(ctx, left[0].ID)
	if err != nil || f.Label != "b" || string(f.ResBody) != "body" {
		t.Fatalf("Flow = %+v, %v", f, err)
	}
	if _, err := st.Flow(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing flow: err = %v", err)
	}
	if err := st.Compact(ctx); err != nil {
		t.Fatalf("Compact: %v", err)
	}
}
