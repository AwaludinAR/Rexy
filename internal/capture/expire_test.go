package capture

import (
	"context"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

func TestExpire(t *testing.T) {
	st := openStore(t)
	now := time.Now()
	var flows []store.Flow
	for range 250 {
		flows = append(flows, store.Flow{StartedAt: now.Add(-49 * time.Hour), Host: "old"})
	}
	flows = append(flows, store.Flow{StartedAt: now.Add(-47 * time.Hour), Host: "new"})
	if err := st.InsertFlows(t.Context(), flows); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Expire(ctx, st, 48*time.Hour, func(err error) { t.Error(err) })
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		n, err := st.CountFlows(t.Context(), store.FlowFilter{Host: "old"})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d old flows are still there", n)
		}
	}
	stop()
	<-done
	if n, _ := st.CountFlows(t.Context(), store.FlowFilter{}); n != 1 {
		t.Errorf("%d flows left, want the new one", n)
	}
}
