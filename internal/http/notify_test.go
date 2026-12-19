package http

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ismailshak/sprig/internal/pgtest"
	"github.com/ismailshak/sprig/internal/photo"
	"github.com/ismailshak/sprig/internal/push"
	"github.com/ismailshak/sprig/internal/store"
)

// userNotified is one call a handler made to the hook that notifies one
// person.
type userNotified struct {
	user store.AppUser
	n    push.Notification
}

// captureUserNotifications replaces hook with one that records each call in
// the returned slice.
func captureUserNotifications(hook *notifyUser) *[]userNotified {
	var got []userNotified
	*hook = func(_ context.Context, user store.AppUser, n push.Notification) {
		got = append(got, userNotified{user: user, n: n})
	}
	return &got
}

func TestNearlyFullReached_IsTrueFromNinetyPercentOfTheQuotaUp(t *testing.T) {
	if nearlyFullReached(photo.Usage{Used: 899, Quota: 1000}) {
		t.Error("899 of 1000 counts as nearly full")
	}
	if !nearlyFullReached(photo.Usage{Used: 900, Quota: 1000}) {
		t.Error("900 of 1000 does not count as nearly full")
	}
}

func TestStorageKey_ChangesWhenTheQuotaDoes(t *testing.T) {
	before := storageKey(photo.Usage{Quota: 1_000_000_000})
	after := storageKey(photo.Usage{Quota: 4_000_000_000})

	if before == after {
		t.Errorf("the key is %q under both quotas, so a raised quota would never be sent for", before)
	}
}

func TestStorageNotification_IsSentAndClearedAfterTheClientClosesTheConnection(t *testing.T) {
	f := plantFormOn(t)
	got := captureUserNotifications(&f.handler.notify)
	plant, err := store.New(f.tx).GetPlant(t.Context(), rosewoodID, bigFellaID)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, "DELETE FROM photo WHERE garden_id = $1", rosewoodID)
	givePhoto(t, f.tx, bigFellaID, readerID, thursday)
	usage, err := f.handler.photos.Usage(t.Context(), store.New(f.tx), rosewoodID)
	if err != nil {
		t.Fatal(err)
	}
	f.photosWithRoomFor(t, int(usage.Used))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	f.handler.notifyStorage(cancelled, f.principal, plant)
	if len(*got) != 1 {
		t.Fatalf("notified %+v, want Ellie once with the garden full", *got)
	}

	f.exec(t, "DELETE FROM photo WHERE garden_id = $1", rosewoodID)
	f.handler.clearStorageNotification(cancelled, f.principal)
	givePhoto(t, f.tx, bigFellaID, readerID, thursday)
	f.handler.notifyStorage(t.Context(), f.principal, plant)
	if len(*got) != 2 {
		t.Errorf("notified %+v, want Ellie a second time after the garden was emptied and filled again", *got)
	}
}

// The queries run on a rolled-back transaction, so reading the garden's photo
// usage fails.
func TestStorageNotification_AnErrorDuringASignedInRequestLogsIDsAndNoNames(t *testing.T) {
	tx := pgtest.Tx(t, migrateSchema)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	principal := sitterPrincipal()
	var buf bytes.Buffer
	logger := slog.New(NewContextHandler(slog.NewJSONHandler(&buf, nil)))
	h := &plants{logger: logger, queries: store.New(tx), photos: testPhotos(t), now: time.Now}
	upload := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		h.notifyStorage(r.Context(), principal, store.Plant{})
	})
	handler := RequestID(Authenticate(logger, testTemplates(), testSessions(), acceptEveryToken(principal), nil)(upload))

	handler.ServeHTTP(httptest.NewRecorder(), signedIn(httptest.NewRequestWithContext(t.Context(), http.MethodPost, photosPath(bigFellaID), nil)))

	line := lineWithMessage(t, logLines(t, &buf), "storage not checked")
	checkIDs(t, line, map[string]string{"user_id": principal.User.ID.String(), "garden_id": principal.Garden.ID.String()})
	for key, value := range line {
		for _, name := range []string{principal.User.Handle, principal.Garden.Name} {
			if strings.Contains(fmt.Sprint(value), name) {
				t.Errorf("%s = %v, want no %q", key, value, name)
			}
		}
	}
}
