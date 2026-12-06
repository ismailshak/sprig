package push

import (
	"context"
	"log/slog"
	"time"
	"uuid"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// retryAfter is how long a job waits before looking again after a database
// error.
const retryAfter = time.Minute

// runJob calls look, sleeps until the instant it returns, and calls it again,
// until ctx is done. A wake on the channel ends the sleep early. With a zero
// instant nothing is coming and the job sleeps until a wake. An error from
// look is logged under name and look is called again after retryAfter.
//
// Each call to look is the root span of a new trace, named name. The sleep
// between calls is outside any span.
//
// The timer runs to the next send rather than on a fixed interval, so a send
// is never up to an interval late.
func runJob(ctx context.Context, logger *slog.Logger, tracer trace.Tracer, name string, now func() time.Time, wake <-chan struct{}, look func(context.Context) (time.Time, error)) {
	for {
		next, err := traceLook(ctx, tracer, name, look)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Error(name+" job failed", "err", err)
			next = now().Add(retryAfter)
		}
		if next.IsZero() {
			logger.Debug(name + " job waiting for a change")
		} else {
			logger.Debug(name+" job next runs", "at", next)
		}

		// fire stays nil for a zero next, so the select waits for a wake or
		// for ctx to end.
		var timer *time.Timer
		var fire <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(next.Sub(now()))
			fire = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
			logger.Debug(name + " job woken by a change")
		case <-fire:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func traceLook(ctx context.Context, tracer trace.Tracer, name string, look func(context.Context) (time.Time, error)) (time.Time, error) {
	ctx, span := tracer.Start(ctx, name, trace.WithNewRoot())
	defer span.End()
	next, err := look(ctx)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return next, err
}

// wakeJob sends on wake without blocking. The channel is buffered to one,
// because two changes before the job next looks need only one look.
func wakeJob(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// locationOf loads the timezone on a member's account row. The Account page
// only offers names the zone database knows, so an unknown one means the row
// was written some other way. It is logged and read as UTC, the fallback the
// pages use for the same column.
func locationOf(logger *slog.Logger, userID uuid.UUID, handle, timezone string) *time.Location {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		logger.Warn("timezone unknown", "user", handle, "user_id", userID, "timezone", timezone)
		return time.UTC
	}
	return loc
}
