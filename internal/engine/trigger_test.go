package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opstruss/opstruss/internal/record"
	"github.com/opstruss/opstruss/internal/state"
)

func TestFireReportsRunBeforePrune(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := writeProject(t, map[string]string{"opstruss.yaml": `name: shop
daemon: {listen: "127.0.0.1:0"}
tasks:
  deploy:
    run: ["true"]
    on:
      webhook: {path: /deploy, secret: test-hook, signature: bearer}
`})
	root := filepath.Join(dir, ".opstruss")
	old, err := record.Create(root, state.NewRunID, &record.Record{Project: "shop", Stack: "default", Command: "up"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	old.Close() // A crash leaves the record running without its lock.

	var started string
	opts := Options{Dir: dir, Environ: os.Environ(), LookupEnv: os.LookupEnv}
	opts.Started = func(id string) {
		started = id
		if rec, err := record.Read(filepath.Join(root, "runs", "default", id)); err != nil || rec.Status != record.Running {
			t.Errorf("new run at acceptance: %+v, %v", rec, err)
		}
		if rec, err := record.Read(old.Dir); err != nil || rec.Status != record.Running {
			t.Errorf("old run at acceptance: %+v, %v", rec, err)
		}
	}
	res, err := Fire(t.Context(), opts, &Trigger{Kind: "webhook", Task: "deploy"})
	if err != nil || res == nil || res.ExitCode != 0 || started != res.Run {
		t.Fatalf("Fire: %+v, %v, started %q", res, err, started)
	}
	if rec, err := record.Read(old.Dir); err != nil || rec.Reason != "interrupted" {
		t.Errorf("old run after Fire: %+v, %v", rec, err)
	}
}
