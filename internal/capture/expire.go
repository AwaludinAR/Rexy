package capture

import (
	"context"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

const expireEvery = time.Hour

// Expire deletes flows older than keep, now and every hour, until ctx ends.
func Expire(ctx context.Context, st *store.Store, keep time.Duration, onError func(error)) {
	ticker := time.NewTicker(expireEvery)
	defer ticker.Stop()
	for {
		if err := st.DeleteFlowsBefore(ctx, time.Now().Add(-keep)); err != nil && ctx.Err() == nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
