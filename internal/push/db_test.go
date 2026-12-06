package push

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"uuid"

	"github.com/ismailshak/sprig/db"
	"github.com/ismailshak/sprig/internal/pgtest"
	"github.com/ismailshak/sprig/internal/store"
)

func TestMain(m *testing.M) {
	pgtest.Main(m)
}

func migrateSchema(ctx context.Context, databaseURL string) error {
	pool, err := store.Open(ctx, databaseURL, nil)
	if err != nil {
		return err
	}
	// CREATE DATABASE refuses a template another session is connected to.
	defer pool.Close()

	return store.Migrate(ctx, pool, db.Migrations, slog.New(slog.DiscardHandler))
}

// checkLoggedIDs fails the test unless the first JSON line in buf with msg
// message and user handle has user_id userID and garden_id gardenID.
func checkLoggedIDs(t *testing.T, buf *bytes.Buffer, message, handle string, userID, gardenID uuid.UUID) {
	t.Helper()

	for logged := range strings.Lines(buf.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(logged), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", logged, err)
		}
		if entry["msg"] != message || entry["user"] != handle {
			continue
		}
		if entry["user_id"] != userID.String() || entry["garden_id"] != gardenID.String() {
			t.Errorf("user_id = %v and garden_id = %v, want %s and %s", entry["user_id"], entry["garden_id"], userID, gardenID)
		}
		return
	}
	t.Fatalf("no %q line for %s: %s", message, handle, buf.String())
}
