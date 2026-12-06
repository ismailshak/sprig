package http

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"uuid"

	"go.opentelemetry.io/otel/trace"

	"github.com/ismailshak/sprig/internal/auth"
)

// RequestIDHeader is the response header a request's id is echoed under.
const RequestIDHeader = "X-Request-Id"

type contextKey int

const (
	requestIDKey contextKey = iota
	principalKey
	principalIDsKey
	patternKey
)

// RequestID generates an id for every request, attaches it to the request's
// context and echoes it on the response, so a client and a log line can be
// matched to the same request. It also puts an empty principalIDs on the
// context for Authenticate and requireToken to fill in.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set(RequestIDHeader, id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		ctx = context.WithValue(ctx, principalIDsKey, &principalIDs{})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// principalIDs holds the user, garden and API token ids added to every log
// line of a request. The context holds a pointer to it because Logging and
// Recover wrap Authenticate and requireToken and never see the context those
// create.
//
// The fields are written once, before the handler that resolved the principal
// calls the next one. Reading them needs no lock, because a goroutine a
// handler starts begins after that write.
type principalIDs struct {
	user     uuid.UUID
	garden   uuid.UUID
	apiToken uuid.UUID
}

// setPrincipalIDs copies principal's ids into the principalIDs on ctx. It does
// nothing when ctx has none. A bearer token's principal has no user. The
// token's creator is not logged in its place, because the creator did not send
// the request.
func setPrincipalIDs(ctx context.Context, principal auth.Principal) {
	ids, _ := ctx.Value(principalIDsKey).(*principalIDs)
	if ids == nil {
		return
	}
	ids.user = principal.User.ID
	ids.garden = principal.Garden.ID
	if principal.APIToken != nil {
		ids.apiToken = principal.APIToken.ID
	}
}

// RequestIDFromContext returns the id RequestID attached to ctx, or "" if
// none was.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

// NewContextHandler wraps h so every record it handles includes the request
// id of whichever request produced it. A record logged during a request with
// a session or an API token also includes user_id, garden_id and api_token_id, each only when
// the request has one. A record logged inside a span also includes the span's
// trace and span ids. Callers log through a *slog.Logger's *Context methods
// and never pass the ids by hand.
func NewContextHandler(h slog.Handler) slog.Handler {
	return contextHandler{h}
}

type contextHandler struct {
	slog.Handler
}

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestIDFromContext(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	if ids, _ := ctx.Value(principalIDsKey).(*principalIDs); ids != nil {
		addID(&r, "user_id", ids.user)
		addID(&r, "garden_id", ids.garden)
		addID(&r, "api_token_id", ids.apiToken)
	}
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		r.AddAttrs(
			slog.String("trace_id", span.TraceID().String()),
			slog.String("span_id", span.SpanID().String()),
		)
	}
	return h.Handler.Handle(ctx, r)
}

// addID adds id to r under key, unless id is the zero UUID.
func addID(r *slog.Record, key string, id uuid.UUID) {
	if id != (uuid.UUID{}) {
		r.AddAttrs(slog.String(key, id.String()))
	}
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
