package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Store is the state of one stack in a backend. It reads _meta before
// anything else: a newer layout stops the run, and a stack that belongs to
// another project is never written. Units of one run use it at once.
type Store struct {
	Backend Backend
	Stack   string
	Project string

	// Key gives the data key of the stack, which records and kv need for
	// their sensitive values. Without it, as in opstruss state, records are
	// read with those values encrypted, and written as they are.
	Key func() ([]byte, error)
	// Known, when set, says whether a value of a record holds a sensitive
	// value that the run knows, which is then kept encrypted too.
	Known func(part, name string, v any) bool
	// Opened, when set, gets each sensitive value that a record gives up
	// decrypted, so the run hides it in what it writes out, as destroy prints
	// what it kept.
	Opened func(v any)
	// Global, in a run of a stack that reaches global units, is the store
	// of their scope: the records, locks, and tools of addresses in it go
	// there, each with the _meta and data key of that scope.
	Global *Store

	mu   sync.Mutex
	meta *Meta
}

// at is the store that holds address: Global for an address of its scope.
func (s *Store) at(address string) *Store {
	if s.Global != nil && strings.HasPrefix(address, s.Global.Stack+"/") {
		return s.Global
	}
	return s
}

// Key names of a stack.
func MetaKey(stack string) string           { return stack + "/_meta" }
func RecordKey(address string) string       { return address + "/state.json" }
func LockKey(address string) string         { return address + "/state.lock" }
func MetaLockKey(stack string) string       { return stack + "/_meta.lock" }
func kvKey(stack, name string) string       { return stack + "/_kv/" + name }
func KVLockKey(stack string) string         { return stack + "/_kv.lock" }
func DaemonLockKey(stack string) string     { return stack + "/_daemon.lock" }
func forgottenKey(stack, run string) string { return stack + "/_forgotten/" + run }

// IncompleteError is a stack whose records have no _meta.
type IncompleteError struct{ Stack string }

func (e *IncompleteError) Error() string {
	return fmt.Sprintf("stack %s has records but no _meta, so it is incomplete: an opstruss state migrate that stopped finishes when it runs again; otherwise restore _meta from _meta.backup with opstruss state push _meta", e.Stack)
}

// Open reads the stack's _meta. A local stack without records has none
// yet; the first write makes it.
func Open(b Backend, stack, project string) (*Store, error) {
	s := &Store{Backend: b, Stack: stack, Project: project}
	data, _, err := b.Get(MetaKey(stack))
	switch {
	case errors.Is(err, ErrNotExist):
		addrs, err := s.Inventory()
		if err != nil {
			return nil, err
		}
		if len(addrs) > 0 {
			return nil, &IncompleteError{Stack: stack}
		}
		return s, nil
	case err != nil:
		return nil, err
	}
	m, err := DecodeMeta(data)
	if err != nil {
		return nil, err
	}
	s.meta = m
	return s, nil
}

// HasMeta reports whether the stack had _meta when it opened, or has made
// it since.
func (s *Store) HasMeta() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta != nil
}

// Writable reports whether runs may write this stack: not when its _meta
// names another project.
func (s *Store) Writable() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writable()
}

func (s *Store) writable() error {
	if s.meta != nil && s.meta.Project != s.Project {
		return fmt.Errorf("stack %s belongs to project %s, not %s; a renamed project updates it with opstruss state pull _meta and push", s.Stack, s.meta.Project, s.Project)
	}
	return nil
}

// EnsureMeta writes _meta before the stack's first record, and checks
// that the stack may be written.
func (s *Store) EnsureMeta() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta != nil {
		return s.writable()
	}
	m := &Meta{Version: MetaVersion, Project: s.Project}
	data, err := encodeJSON(m)
	if err != nil {
		return err
	}
	_, err = s.Backend.Put(MetaKey(s.Stack), data, "")
	if errors.Is(err, ErrConflict) {
		// Another run made it first; read and check what it wrote.
		data, _, err = s.Backend.Get(MetaKey(s.Stack))
		if err != nil {
			return err
		}
		if m, err = DecodeMeta(data); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	s.meta = m
	return s.writable()
}

func (s *Store) checkAddress(address string) error {
	if !strings.HasPrefix(address, s.Stack+"/") {
		return fmt.Errorf("address %s is not in stack %s", address, s.Stack)
	}
	return nil
}

// Get returns the record at address and its etag, or nil when there is
// none.
func (s *Store) Get(address string) (*Record, string, error) {
	if g := s.at(address); g != s {
		return g.Get(address)
	}
	if err := s.checkAddress(address); err != nil {
		return nil, "", err
	}
	data, etag, err := s.Backend.Get(RecordKey(address))
	if errors.Is(err, ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	r, err := s.decode(data, address)
	if err != nil {
		return nil, "", err
	}
	return r, etag, nil
}

// decode reads the record at address as the backend keeps it, with the
// sensitive values that the run can open opened.
func (s *Store) decode(data []byte, address string) (*Record, error) {
	r, err := DecodeRecord(data, address)
	if err != nil {
		return nil, err
	}
	if err := s.openRecord(r); err != nil {
		return nil, fmt.Errorf("%s: %w", address, err)
	}
	r.Sum = ETag(data)
	return r, nil
}

// Put writes the record at address when it still has etag, or, with an
// empty etag, when there is no record yet. A record it makes is taken back
// when the stack moved meanwhile, as state migrate copies only the records
// that its listing finds.
func (s *Store) Put(address string, r *Record, etag string) (string, error) {
	if g := s.at(address); g != s {
		return g.Put(address, r, etag)
	}
	if err := s.checkAddress(address); err != nil {
		return "", err
	}
	if err := s.EnsureMeta(); err != nil {
		return "", err
	}
	r.Address = address
	data, err := s.Encode(r)
	if err != nil {
		return "", err
	}
	made, err := s.Backend.Put(RecordKey(address), data, etag)
	if err != nil || etag != "" {
		return made, err
	}
	if err := s.moved(); err != nil {
		if derr := s.Backend.Delete(RecordKey(address), made); derr != nil && !errors.Is(derr, ErrNotExist) {
			return "", fmt.Errorf("%w; the record made at %s stays: %v", err, address, derr)
		}
		return "", err
	}
	return made, nil
}

// Encode is a record as Put writes it: its sensitive values encrypted.
func (s *Store) Encode(r *Record) ([]byte, error) {
	if g := s.at(r.Address); g != s {
		return g.Encode(r)
	}
	sealed, err := s.sealRecord(r)
	if err != nil {
		return nil, err
	}
	return EncodeRecord(sealed)
}

// MetaData returns _meta as the backend keeps it, with its etag, or nil
// when the stack has none yet.
func (s *Store) MetaData() ([]byte, string, error) {
	data, etag, err := s.Backend.Get(MetaKey(s.Stack))
	if errors.Is(err, ErrNotExist) {
		return nil, "", nil
	}
	return data, etag, err
}

// LockMeta takes the lock of _meta without waiting, for a write of it.
func (s *Store) LockMeta(h Holder) (string, error) { return s.Backend.Lock(MetaLockKey(s.Stack), h) }

// UnlockMeta releases the lock of _meta.
func (s *Store) UnlockMeta(token string) error { return s.Backend.Unlock(MetaLockKey(s.Stack), token) }

// ReplaceMeta writes _meta, with the data key in its envelopes, when it
// still has etag, or makes it when etag is empty and there is none; the
// caller holds its lock. It keeps the version and the project it guards.
func (s *Store) ReplaceMeta(data []byte, etag string) (string, error) {
	m, err := DecodeMeta(data)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.Project != s.Project {
		return "", fmt.Errorf("_meta names project %s, not %s", m.Project, s.Project)
	}
	etag, err = s.Backend.Put(MetaKey(s.Stack), data, etag)
	if err != nil {
		return "", err
	}
	s.meta = m
	return etag, nil
}

// Delete removes the record at address when it still has etag.
func (s *Store) Delete(address, etag string) error {
	if g := s.at(address); g != s {
		return g.Delete(address, etag)
	}
	if err := s.checkAddress(address); err != nil {
		return err
	}
	if err := s.Writable(); err != nil {
		return err
	}
	return s.Backend.Delete(RecordKey(address), etag)
}

// Lock takes the lock of an address without waiting.
func (s *Store) Lock(address string, h Holder) (string, error) {
	if g := s.at(address); g != s {
		return g.Lock(address, h)
	}
	if err := s.checkAddress(address); err != nil {
		return "", err
	}
	return s.Backend.Lock(LockKey(address), h)
}

// Held reports whether another holder has the lock of an address, and who,
// for a plan that only looks. A plugin backend has no look without taking
// the lock, so h takes it for a moment, and names who would hold it if
// the program dies before it lets go.
func (s *Store) Held(address string, h Holder) (Holder, bool, error) {
	if l, ok := s.at(address).Backend.(*Local); ok {
		return l.Held(LockKey(address))
	}
	token, err := s.Lock(address, h)
	var le *LockedError
	switch {
	case err == nil:
		return Holder{}, false, s.Unlock(address, token)
	case errors.As(err, &le):
		return le.Holder, true, nil
	}
	return Holder{}, false, err
}

// Unlock releases the lock of an address, in the store that Lock took it.
func (s *Store) Unlock(address, token string) error {
	return s.at(address).Backend.Unlock(LockKey(address), token)
}

// Inventory returns every address in the stack that has a record,
// tombstones included, read from the backend rather than from the files,
// so a new checkout finds units that left them.
func (s *Store) Inventory() ([]string, error) {
	keys, err := s.Backend.List(s.Stack + "/")
	if err != nil {
		return nil, err
	}
	return inventory(s.Stack, keys), nil
}

// inventory is the addresses of stack whose records are among keys.
func inventory(stack string, keys []string) []string {
	var addrs []string
	for _, k := range keys {
		rest := strings.TrimPrefix(k, stack+"/")
		// tool/ holds the tool's own files, whatever their names; no unit
		// is named tool.
		if strings.HasPrefix(rest, "_") || !strings.HasSuffix(k, "/state.json") || strings.Contains("/"+rest, "/tool/") {
			continue
		}
		addrs = append(addrs, strings.TrimSuffix(k, "/state.json"))
	}
	return addrs
}

// List reads the scope of the store, without its Global store, for what
// shows each record once, as state list does: each gets the record of
// each address, tombstones included, opened as Get opens it, and the kv
// names come back after. A backend that scans gives them in one operation;
// from one that lists, each record is got in its turn and not kept, so a
// long list holds one at a time.
func (s *Store) List(each func(address string, r *Record) error) ([]KVInfo, error) {
	keys, scanned, err := s.scan(s.Stack + "/")
	if err != nil {
		return nil, err
	}
	for _, address := range inventory(s.Stack, keys) {
		var r *Record
		if data, ok := scanned[RecordKey(address)]; ok {
			r, err = s.decode(data, address)
		} else {
			r, _, err = s.Get(address)
		}
		if err != nil {
			return nil, err
		}
		if r == nil {
			// Gone since the listing, as destroy removes a record.
			continue
		}
		if err := each(address, r); err != nil {
			return nil, err
		}
	}
	return s.kvInfos(keys, scanned)
}

// Forget leaves a tombstone at address instead of its record, without
// destroying anything, and moves the tool's state of a local unit to
// <stack>/_forgotten/<run>/. On a tombstone it removes the tombstone, so
// the name can be used again.
func (s *Store) Forget(address, run string) (string, error) {
	if g := s.at(address); g != s {
		return g.Forget(address, run)
	}
	r, etag, err := s.Get(address)
	if err != nil {
		return "", err
	}
	if r == nil {
		return "", fmt.Errorf("there is no record at %s", address)
	}
	if r.Tombstone != nil {
		if err := s.Delete(address, etag); err != nil {
			return "", err
		}
		return "removed the tombstone", nil
	}
	if err := s.ForgetTool(address, run); err != nil {
		return "", err
	}
	tomb := &Record{ID: r.ID, Tombstone: &Tombstone{Forgotten: true, Run: run, Time: time.Now().UTC().Format(time.RFC3339)}}
	if _, err := s.Put(address, tomb, etag); err != nil {
		return "", err
	}
	return "forgotten; a tombstone stays", nil
}

// ForgetTool moves tool/, the tool's own state of a local unit, to
// <stack>/_forgotten/<run>/<unit>/tool, where no new unit takes it.
func (s *Store) ForgetTool(address, run string) error {
	if g := s.at(address); g != s {
		return g.ForgetTool(address, run)
	}
	l, ok := s.Backend.(*Local)
	if !ok {
		return nil
	}
	from := filepath.Join(l.root, filepath.FromSlash(address), "tool")
	if _, err := os.Stat(from); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	to := filepath.Join(l.root, filepath.FromSlash(forgottenKey(s.Stack, run)), filepath.FromSlash(strings.TrimPrefix(address, s.Stack+"/")), "tool")
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// MoveTool moves tool/, the tool's own state of a local unit, with its
// record from one address to another. A tool/ that moved already is left
// as it is, so a move that was interrupted can be repeated.
func (s *Store) MoveTool(from, to string) error {
	l, ok := s.at(from).Backend.(*Local)
	if !ok {
		return nil
	}
	src := filepath.Join(l.root, filepath.FromSlash(from), "tool")
	dst := filepath.Join(l.root, filepath.FromSlash(to), "tool")
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("both %s and %s have the state of a tool", from, to)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// ToolDir is tool/ of address, the directory where a plugin with state:
// tool keeps the tool's own state; only the local backend has one.
func (s *Store) ToolDir(address string) (string, bool) {
	l, ok := s.at(address).Backend.(*Local)
	if !ok {
		return "", false
	}
	return filepath.Join(l.root, filepath.FromSlash(address), "tool"), true
}

// RemoveTool removes tool/ of address, once destroy took the unit away.
func (s *Store) RemoveTool(address string) error {
	dir, ok := s.ToolDir(address)
	if !ok {
		return nil
	}
	return os.RemoveAll(dir)
}

// KeyOf names the backend key and lock of a key given to opstruss state:
// an address without its stack, _meta, or _kv/<name>.
func (s *Store) KeyOf(key string) (data, lock string, address string) {
	switch {
	case key == "_meta":
		return MetaKey(s.Stack), MetaLockKey(s.Stack), ""
	case strings.HasPrefix(key, "_kv/"):
		return kvKey(s.Stack, strings.TrimPrefix(key, "_kv/")), KVLockKey(s.Stack), ""
	}
	address = s.Stack + "/" + key
	return RecordKey(address), LockKey(address), address
}
