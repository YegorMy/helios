package index

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func (o *Observation) Run(ctx context.Context, interval func() time.Duration, deliver func(ObservationResult) error) (err error) {
	defer func() {
		stop := o.Stop(context.WithoutCancel(ctx), time.Now())
		for _, e := range stop.Group.Errors {
			err = errors.Join(err, fmt.Errorf("%s %s: %w", e.Operation, e.Root, e.Err))
		}
		err = errors.Join(err, stop.CloseErr)
	}()
	for ctx.Err() == nil {
		result := o.Step(ctx, time.Now())
		if ctx.Err() != nil && result.EmbeddingTokens == 0 {
			break
		}
		if err = deliver(result); err != nil || result.Group.Remaining == 0 {
			return err
		}
		if ctx.Err() != nil {
			break
		}
		timer := time.NewTimer(interval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}
