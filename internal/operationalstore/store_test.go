// SPDX-License-Identifier: Apache-2.0

package operationalstore

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/yugabytedb"
)

func TestMemoryStoreSeparatesModesAndCopiesValues(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	defer store.Close()
	if err := store.Put(ctx, "checkpoint", "source", false, []byte("live")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "checkpoint", "source", true, []byte("demo")); err != nil {
		t.Fatal(err)
	}
	live, found, err := store.Get(ctx, "checkpoint", "source", false)
	if err != nil || !found || string(live) != "live" {
		t.Fatalf("live read = %q, %t, %v", live, found, err)
	}
	demo, found, err := store.Get(ctx, "checkpoint", "source", true)
	if err != nil || !found || string(demo) != "demo" {
		t.Fatalf("demo read = %q, %t, %v", demo, found, err)
	}
	demo[0] = 'D'
	again, _, err := store.Get(ctx, "checkpoint", "source", true)
	if err != nil || string(again) != "demo" {
		t.Fatalf("store leaked a mutable value: %q, %v", again, err)
	}
}

func TestMemoryStoreDeleteIsModeScoped(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	defer store.Close()
	for _, mode := range []bool{false, true} {
		if err := store.Put(ctx, "report-link", "report-1", mode, []byte("value")); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Delete(ctx, "report-link", "report-1", true); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get(ctx, "report-link", "report-1", true); err != nil || found {
		t.Fatalf("demo record remains: found=%t err=%v", found, err)
	}
	if _, found, err := store.Get(ctx, "report-link", "report-1", false); err != nil || !found {
		t.Fatalf("live record was deleted: found=%t err=%v", found, err)
	}
}

func TestMemoryStorePersistsEventCheckpoint(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	defer store.Close()
	block, txID, err := store.LoadCheckpoint(ctx, "destination")
	if err != nil || block != 0 || txID != "" {
		t.Fatalf("initial checkpoint = %d, %q, %v", block, txID, err)
	}
	if err := store.SaveCheckpoint(ctx, "destination", 12, "tx-12"); err != nil {
		t.Fatal(err)
	}
	block, txID, err = store.LoadCheckpoint(ctx, "destination")
	if err != nil || block != 12 || txID != "tx-12" {
		t.Fatalf("saved checkpoint = %d, %q, %v", block, txID, err)
	}
}

func TestYSQLStoreModeIsolation(t *testing.T) {
	if os.Getenv("YUGABYTE_TEST_ENABLED") == "" {
		t.Skip("YugabyteDB integration test is not enabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	container, err := yugabytedb.Run(ctx, "yugabytedb/yugabyte:2.20.7.1-b10")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			t.Errorf("terminate YugabyteDB container: %v", err)
		}
	})
	dbURL, err := container.YSQLConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	pingCtx, pingCancel := context.WithTimeout(ctx, 90*time.Second)
	defer pingCancel()
	var pool *pgxpool.Pool
	for {
		pool, err = pgxpool.New(pingCtx, dbURL)
		if err == nil {
			err = pool.Ping(pingCtx)
			if err == nil {
				break
			}
			pool.Close()
		}
		if pingCtx.Err() != nil {
			logs, logErr := container.Logs(ctx)
			if logErr == nil {
				b, _ := io.ReadAll(io.LimitReader(logs, 1<<20))
				logs.Close()
				t.Fatalf("YSQL did not become ready: %v\nYugabyteDB logs:\n%s", err, b)
			}
			t.Fatalf("YSQL did not become ready: %v (read container logs: %v)", err, logErr)
		}
		time.Sleep(time.Second)
	}
	pool.Close()

	t.Setenv("DB_URL", dbURL)
	t.Setenv("DB_USERNAME", "yugabyte")
	t.Setenv("DB_PASSWORD", "yugabyte")
	store, err := Open(ctx, "demo")
	if err != nil {
		logs, logErr := container.Logs(ctx)
		if logErr == nil {
			b, _ := io.ReadAll(io.LimitReader(logs, 1<<20))
			logs.Close()
			t.Fatalf("open YSQL store: %v\nYugabyteDB logs:\n%s", err, b)
		}
		t.Fatalf("open YSQL store: %v (read container logs: %v)", err, logErr)
	}
	defer store.Close()
	key := t.Name()
	for _, mode := range []bool{false, true} {
		if err := store.Put(ctx, "report-link", key, mode, []byte(map[bool]string{false: "live", true: "demo"}[mode])); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		demo bool
		want string
	}{{false, "live"}, {true, "demo"}} {
		got, found, err := store.Get(ctx, "report-link", key, tc.demo)
		if err != nil || !found || string(got) != tc.want {
			t.Fatalf("read demo=%t: got %q, found=%t, err=%v", tc.demo, got, found, err)
		}
	}
	if err := store.SaveCheckpoint(ctx, "integration", 17, "tx-17"); err != nil {
		t.Fatal(err)
	}
	block, txID, err := store.LoadCheckpoint(ctx, "integration")
	if err != nil || block != 17 || txID != "tx-17" {
		t.Fatalf("checkpoint = %d, %q, %v", block, txID, err)
	}
}
