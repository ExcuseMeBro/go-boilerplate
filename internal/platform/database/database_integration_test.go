package database_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database/dbtest"
)

func TestMigrateIsIdempotentConcurrentAndDetectsEdits(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	files := fstest.MapFS{
		"0001_items.sql": {Data: []byte(`CREATE TABLE items (id INT PRIMARY KEY);`)},
		"0002_seed.sql":  {Data: []byte(`INSERT INTO items VALUES (1);`)},
	}

	var wg sync.WaitGroup
	results := make([][]string, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = database.Migrate(ctx, pool, "test", files)
		}()
	}
	wg.Wait()
	total := 0
	for i := range 4 {
		if errs[i] != nil {
			t.Fatalf("replica %d: %v", i, errs[i])
		}
		total += len(results[i])
	}
	if total != 2 {
		t.Fatalf("migrations applied %d times across replicas, want exactly 2", total)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM items`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("seed ran %d times (err %v)", n, err)
	}

	files["0002_seed.sql"] = &fstest.MapFile{Data: []byte(`INSERT INTO items VALUES (2);`)}
	if _, err := database.Migrate(ctx, pool, "test", files); !errors.Is(err, database.ErrChecksumMismatch) {
		t.Fatalf("edited migration: got %v", err)
	}
}

func TestFailedMigrationKeepsEarlierFiles(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	files := fstest.MapFS{
		"0001_ok.sql":  {Data: []byte(`CREATE TABLE ok (id INT);`)},
		"0002_bad.sql": {Data: []byte(`CREATE TABLE bad (id INT); SELECT nope_function();`)},
	}
	applied, err := database.Migrate(ctx, pool, "test", files)
	if err == nil || len(applied) != 1 {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	var exists bool
	_ = pool.QueryRow(ctx, `SELECT to_regclass('bad') IS NOT NULL`).Scan(&exists)
	if exists {
		t.Fatal("failed migration was partially applied")
	}
}
