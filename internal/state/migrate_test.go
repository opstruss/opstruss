package state

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSortKeys(t *testing.T) {
	keys := []string{
		"prod/_meta", "prod/_meta.lock", "prod/_kv.lock", "prod/_daemon.lock",
		"prod/_kv/last", "prod/_kv/Bad",
		"prod/_forgotten/20261020T101530Z-4b2e91d0/zone/tool/terraform.tfstate",
		"prod/web/state.json", "prod/web/state.lock",
		"prod/dns/zone/state.json", "prod/dns/zone/tool/terraform.tfstate", "prod/dns/zone/tool/.terraform/x",
		"prodx/web/state.json",
	}
	got := SortKeys("prod", keys)
	want := ScopeKeys{Meta: true, Records: []string{"prod/web/state.json", "prod/dns/zone/state.json"},
		KV: []string{"prod/_kv/last"}, Tools: []string{"prod/dns/zone"}, Forgotten: 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMigrated(t *testing.T) {
	r := &Record{ID: "7f3a9c1e", Address: "prod/web", Kind: "run", Inputs: map[string]any{"port": int64(8080)},
		Sensitive: map[string]map[string]string{"outputs": {"token": "sealed"}}}
	data, err := EncodeRecord(r)
	if err != nil {
		t.Fatal(err)
	}
	if MigratedTo(data) != "" {
		t.Fatal("a record before the move")
	}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	tomb, err := Migrated(data, "s3://b/p/", "20261202T100000Z-4b2e91d0", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := MigratedTo(tomb); got != "s3://b/p/" {
		t.Fatalf("migrated to %q", got)
	}
	got, err := DecodeRecord(tomb, "prod/web")
	if err != nil {
		t.Fatal(err)
	}
	want := &Tombstone{Migrated: "s3://b/p/", Run: "20261202T100000Z-4b2e91d0", Time: "2026-12-02T10:00:00Z"}
	if !reflect.DeepEqual(got.Tombstone, want) || got.ID != r.ID || !reflect.DeepEqual(got.Inputs, r.Inputs) ||
		got.Sensitive["outputs"]["token"] != "sealed" {
		t.Fatalf("the tombstone keeps the record as it was: %+v", got)
	}
}

// A store opened before state migrate marked its stack makes no key there
// after the mark: a record it made is taken back, and a new value of kv is
// refused, as the move copies only what it lists after the mark.
func TestMovedStack(t *testing.T) {
	b := NewLocal(t.TempDir())
	s, err := Open(b, "prod", "platform")
	if err != nil {
		t.Fatal(err)
	}
	etag, err := s.Put("prod/web", &Record{ID: "7f3a9c1e"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.KVPut("last", "hello", false, 0, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	data, metaEtag, err := b.Get(MetaKey("prod"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeMeta(data)
	if err != nil {
		t.Fatal(err)
	}
	m.MovedTo = "s3://b/p/"
	if data, err = EncodeMeta(m); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Put(MetaKey("prod"), data, metaEtag); err != nil {
		t.Fatal(err)
	}

	var me *MovedError
	if _, err := s.Put("prod/db", &Record{ID: "1b2e91d0"}, ""); !errors.As(err, &me) || me.To != "s3://b/p/" {
		t.Fatalf("a new record after the mark: %v", err)
	}
	if _, _, err := b.Get(RecordKey("prod/db")); !errors.Is(err, ErrNotExist) {
		t.Fatalf("the record made after the mark stays: %v", err)
	}
	if err := s.KVPut("next", "x", false, 0, "", time.Now()); !errors.As(err, &me) {
		t.Fatalf("a new value of kv after the mark: %v", err)
	}
	// A record that the run holds goes on, until the move took it.
	if _, err := s.Put("prod/web", &Record{ID: "7f3a9c1e", Run: "20261202T100000Z-4b2e91d0"}, etag); err != nil {
		t.Fatalf("an update of a record that has not moved: %v", err)
	}
	reopened, err := Open(b, "prod", "platform")
	if err != nil || reopened.MovedTo() != "s3://b/p/" {
		t.Fatalf("moved to %q: %v", reopened.MovedTo(), err)
	}

	// A value of kv that moved is no value here.
	kv, kvEtag, err := b.Get("prod/_kv/last")
	if err != nil {
		t.Fatal(err)
	}
	tomb, err := Migrated(kv, "s3://b/p/", "20261202T100000Z-4b2e91d0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Put("prod/_kv/last", tomb, kvEtag); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.KVGet("last", time.Now()); !errors.As(err, &me) {
		t.Fatalf("a value of kv that moved: %v", err)
	}
	if _, _, err := s.KVList("", time.Now()); !errors.As(err, &me) {
		t.Fatalf("a list of kv with a value that moved: %v", err)
	}
	infos, err := s.KVInfos()
	if err != nil || len(infos) != 1 || infos[0].Tombstone == nil || infos[0].Tombstone.Migrated != "s3://b/p/" {
		t.Fatalf("state list shows where the value went: %+v %v", infos, err)
	}
}

func TestUnmoved(t *testing.T) {
	b := NewLocal(t.TempDir())
	s, err := Open(b, "prod", "platform")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"prod/api", "prod/web"} {
		if _, err := s.Put(a, &Record{ID: "7f3a9c1e"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	data, etag, err := b.Get(RecordKey("prod/api"))
	if err != nil {
		t.Fatal(err)
	}
	tomb, err := Migrated(data, "s3://b/p/", "20261202T100000Z-4b2e91d0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Put(RecordKey("prod/api"), tomb, etag); err != nil {
		t.Fatal(err)
	}
	got, err := Unmoved(b, "prod", "s3://b/p/", false)
	if err != nil || strings.Join(got, ",") != "prod/web/state.json" {
		t.Fatalf("unmoved %v: %v", got, err)
	}
	// A tombstone of a move to elsewhere is no copy of this one.
	got, err = Unmoved(b, "prod", "s3://c/p/", false)
	if err != nil || len(got) != 2 {
		t.Fatalf("unmoved to elsewhere %v: %v", got, err)
	}
}

// Version 2 of _meta is only the mark of state migrate, which an older
// OpsTruss refuses as newer.
func TestMetaMovedVersion(t *testing.T) {
	var ne *NewerError
	for _, c := range []struct {
		data string
		ok   bool
	}{
		{`{"version": 1, "project": "platform"}`, true},
		{`{"version": 1, "project": "platform", "moved_to": "s3://b/p/"}`, true},
		{`{"version": 2, "project": "platform", "moved_to": "s3://b/p/"}`, true},
		{`{"version": 2, "project": "platform"}`, false},
		{`{"version": 3, "project": "platform", "moved_to": "s3://b/p/"}`, false},
	} {
		m, err := DecodeMeta([]byte(c.data))
		switch {
		case c.ok && err != nil:
			t.Errorf("%s: %v", c.data, err)
		case !c.ok && !errors.As(err, &ne):
			t.Errorf("%s: %v, %+v", c.data, err, m)
		}
	}
}
