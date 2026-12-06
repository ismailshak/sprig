package http

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"uuid"

	"github.com/ismailshak/sprig/internal/pgtest"
	"github.com/ismailshak/sprig/internal/store"
)

func TestNew_HealthzOK(t *testing.T) {
	deps := testDependencies(t)
	handler := New(deps)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var body healthzResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body was not JSON: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want %q", body.Status, "ok")
	}
	if body.GoVersion == "" {
		t.Error("body carried no go_version")
	}
	if rec.Header().Get(RequestIDHeader) == "" {
		t.Error("response carried no request id header")
	}
}

// The id reaches the log line only because New puts RequestID outermost and the
// caller wrapped its handler with NewContextHandler. Neither is visible from
// the other's package, so nothing else fails if one of them is undone.
func TestNew_TheRequestLogLineIncludesTheRequestID(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(NewContextHandler(slog.NewJSONHandler(&buf, nil)))
	deps := testDependencies(t)
	deps.Logger = logger
	handler := New(deps)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, offlinePath, nil))

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d log lines, want 1: %v", len(lines), lines)
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("log line was not JSON: %v", err)
	}

	header := rec.Header().Get(RequestIDHeader)
	if header == "" {
		t.Fatal("response carried no request id header")
	}
	if entry["request_id"] != header {
		t.Errorf("logged request_id = %v, want the header's %q", entry["request_id"], header)
	}
	if entry["pattern"] != "GET "+offlinePath {
		t.Errorf("pattern = %v, want %q", entry["pattern"], "GET "+offlinePath)
	}
}

// A stranger cannot tell a path that exists from one that does not.
func TestNew_UnknownRouteIsSignInForAStrangerAndNotFoundForAMember(t *testing.T) {
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(sitterPrincipal())
	handler := New(deps)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != signInPath {
		t.Errorf("without a cookie: status = %d to %q, want %d to %q", rec.Code, rec.Header().Get("Location"), http.StatusSeeOther, signInPath)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/nope", nil)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("with a session: status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// GET is not checked because no GET route changes state.
func TestNew_RefusesAnUnsafeMethodFromAnotherOrigin(t *testing.T) {
	deps := testDependencies(t)
	handler := New(deps)

	// The requests have no cookie, so an accepted one reaches the session
	// check and is redirected to sign in. A refused one is a 403 before that.
	cases := []struct {
		name   string
		method string
		host   string
		origin string
		site   string
		want   int
	}{
		{"a form post from elsewhere", http.MethodPost, "sprig.test", "https://evil.example", "", http.StatusForbidden},
		{"a browser that says cross-site", http.MethodPost, "sprig.test", "", "cross-site", http.StatusForbidden},
		{"a form post from this origin", http.MethodPost, "sprig.test", "http://sprig.test", "", http.StatusSeeOther},
		{"a browser that says same-origin", http.MethodPost, "sprig.test", "", "same-origin", http.StatusSeeOther},
		{"a post over plain http on a laptop", http.MethodPost, "localhost:8080", "http://localhost:8080", "same-origin", http.StatusSeeOther},
		{"a client that is not a browser", http.MethodDelete, "sprig.test", "", "", http.StatusSeeOther},
		{"a read from elsewhere", http.MethodGet, "sprig.test", "https://evil.example", "cross-site", http.StatusSeeOther},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), c.method, "/plants", nil)
			req.Host = c.host
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			if c.site != "" {
				req.Header.Set("Sec-Fetch-Site", c.site)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d", rec.Code, c.want)
			}
		})
	}
}

// A route flagged bearer that credentialsFor left on the session cookie would
// be an endpoint no device could reach.
func TestCredentialsFor_ABearerRouteTakesTheAPITokenAndEveryOtherRouteTheSessionCookie(t *testing.T) {
	table := []route{
		{pattern: "GET /healthz"},
		{pattern: "GET /api/chores", bearer: true},
		{pattern: "GET /plants"},
	}

	credentials := credentialsFor(table)

	if got := credentials["GET /healthz"]; got != noCredential {
		t.Errorf("the route in publicRoutes takes credential %d, want noCredential", got)
	}
	if got := credentials["GET /api/chores"]; got != apiToken {
		t.Errorf("the route flagged bearer takes credential %d, want apiToken", got)
	}
	if got := credentials["GET /plants"]; got != sessionCookie {
		t.Errorf("the route flagged neither takes credential %d, want the session cookie", got)
	}
}

// Queries is nil, so only the resolver passed to New can accept the cookie.
func TestNew_SetUpYourGardenRedirectsASignedInBrowserToTheSignedInForm(t *testing.T) {
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(noGardenPrincipal())
	deps.SignupEnabled = true
	rec := httptest.NewRecorder()
	New(deps).ServeHTTP(rec, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, setupPath, nil)))

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != setupSignedInPath {
		t.Errorf("got %d to %q, want %d to %s", rec.Code, rec.Header().Get("Location"), http.StatusSeeOther, setupSignedInPath)
	}
}

// loggedRequest returns every line logged while New(deps) serves r.
func loggedRequest(t *testing.T, deps Dependencies, r *http.Request) []map[string]any {
	t.Helper()

	var buf bytes.Buffer
	deps.Logger = slog.New(NewContextHandler(slog.NewJSONHandler(&buf, nil)))
	New(deps).ServeHTTP(httptest.NewRecorder(), r)
	return logLines(t, &buf)
}

// logLines decodes each line a JSON slog handler wrote to buf.
func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for line := range strings.Lines(strings.TrimSpace(buf.String())) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		lines = append(lines, entry)
	}
	return lines
}

// lineWithMessage returns the first of lines whose msg is message.
func lineWithMessage(t *testing.T, lines []map[string]any, message string) map[string]any {
	t.Helper()

	for _, line := range lines {
		if line["msg"] == message {
			return line
		}
	}
	t.Fatalf("no line has msg %q: %v", message, lines)
	return nil
}

// checkIDs fails the test unless line holds exactly the ids in want, keyed
// user_id, garden_id and api_token_id.
func checkIDs(t *testing.T, line map[string]any, want map[string]string) {
	t.Helper()

	for _, key := range []string{"user_id", "garden_id", "api_token_id"} {
		got, logged := line[key]
		wanted, ok := want[key]
		switch {
		case ok && got != wanted:
			t.Errorf("%s = %v, want %s", key, got, wanted)
		case !ok && logged:
			t.Errorf("%s = %v, want it absent", key, got)
		}
	}
}

func TestNew_ARequestWithASessionInAGardenLogsTheUserAndGardenIDs(t *testing.T) {
	principal := sitterPrincipal()
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(principal)
	deps.Queries = routeQueries(t)

	lines := loggedRequest(t, deps, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, todayPath, nil)))

	line := lineWithMessage(t, lines, "request")
	if line["status"] != float64(http.StatusOK) {
		t.Fatalf("status = %v, want %d", line["status"], http.StatusOK)
	}
	checkIDs(t, line, map[string]string{"user_id": principal.User.ID.String(), "garden_id": principal.Garden.ID.String()})
}

func TestNew_ARequestWithASessionInNoGardenLogsTheUserIDAndNoGardenID(t *testing.T) {
	principal := noGardenPrincipal()
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(principal)

	lines := loggedRequest(t, deps, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, todayPath, nil)))

	checkIDs(t, lineWithMessage(t, lines, "request"), map[string]string{"user_id": principal.User.ID.String()})
}

// The token's CreatedBy is set, to check it is not logged as user_id.
func TestNew_ARequestWithAnAPITokenLogsTheGardenAndTokenIDsAndNoUserID(t *testing.T) {
	principal := tokenPrincipal()
	principal.APIToken.ID = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	deps := testDependencies(t)
	deps.Tokens = acceptEveryToken(principal)
	deps.Queries = routeQueries(t)

	lines := loggedRequest(t, deps, withToken(httptest.NewRequestWithContext(t.Context(), http.MethodGet, choresPath, nil)))

	line := lineWithMessage(t, lines, "request")
	if line["status"] != float64(http.StatusOK) {
		t.Fatalf("status = %v, want %d", line["status"], http.StatusOK)
	}
	checkIDs(t, line, map[string]string{"garden_id": principal.Garden.ID.String(), "api_token_id": principal.APIToken.ID.String()})
}

// The setup page resolves the session cookie to redirect a signed-in browser.
// Its log line still holds no ids, because the route is public.
func TestNew_ARequestToAPublicRouteLogsNoUserGardenOrTokenID(t *testing.T) {
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(sitterPrincipal())
	deps.SignupEnabled = true

	lines := loggedRequest(t, deps, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, setupPath, nil)))

	line := lineWithMessage(t, lines, "request")
	if line["status"] != float64(http.StatusSeeOther) {
		t.Fatalf("status = %v, want %d", line["status"], http.StatusSeeOther)
	}
	checkIDs(t, line, nil)
}

// The queries run on a rolled-back transaction, so the first query Today runs
// fails.
func TestNew_AHandlerErrorDuringASessionInAGardenLogsTheUserAndGardenIDs(t *testing.T) {
	tx := pgtest.Tx(t, migrateSchema)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	principal := sitterPrincipal()
	deps := testDependencies(t)
	deps.Resolver = acceptEveryToken(principal)
	deps.Queries = store.New(tx)

	lines := loggedRequest(t, deps, signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodGet, todayPath, nil)))

	var errors []map[string]any
	for _, line := range lines {
		if line["level"] == slog.LevelError.String() {
			errors = append(errors, line)
		}
	}
	if len(errors) != 1 {
		t.Fatalf("got %d error lines, want 1: %v", len(errors), lines)
	}
	checkIDs(t, errors[0], map[string]string{"user_id": principal.User.ID.String(), "garden_id": principal.Garden.ID.String()})
}
