package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// MovedError is a stack that state migrate moved to another backend, read
// in the backend it left.
type MovedError struct {
	Stack string
	To    string
}

func (e *MovedError) Error() string {
	what := "stack " + e.Stack
	if e.Stack == "_global" {
		what = "the global scope"
	}
	return fmt.Sprintf("the state of %s moved to %s with opstruss state migrate", what, e.To)
}

// MovedTo is the location of the backend that state migrate moved the
// stack to, as its _meta said when the store opened, or "".
func (s *Store) MovedTo() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta == nil {
		return ""
	}
	return s.meta.MovedTo
}

// moved reads _meta again for a key that a run makes: state migrate may
// have marked the stack since the run opened it, and copies only the keys
// that it lists after the mark.
func (s *Store) moved() error {
	data, _, err := s.Backend.Get(MetaKey(s.Stack))
	if errors.Is(err, ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := DecodeMeta(data)
	if err != nil {
		return err
	}
	if m.MovedTo != "" {
		return &MovedError{Stack: s.Stack, To: m.MovedTo}
	}
	return nil
}

// movedKV says that state migrate moved the value e of kv elsewhere.
func (s *Store) movedKV(e *KVEntry) error {
	if t := e.Tombstone; t != nil && t.Migrated != "" {
		return &MovedError{Stack: s.Stack, To: t.Migrated}
	}
	return nil
}

// Location names the local backend at root as moved_to and a tombstone of
// state migrate name it: each checkout of each host has its own. host is
// the id of the host, which stays when its name changes with its network.
func (l *Local) Location(host string) string {
	root, err := filepath.Abs(l.root)
	if err != nil {
		root = l.root
	}
	return "file://" + host + filepath.ToSlash(root)
}

// Migrated is data, a record or a value of kv as the backend keeps it,
// with a tombstone that says state migrate moved it to location to in run;
// the rest stays as it was, sensitive values sealed.
func Migrated(data []byte, to, run string, now time.Time) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	t, err := json.Marshal(&Tombstone{Migrated: to, Run: run, Time: now.UTC().Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	m["tombstone"] = t
	return encodeJSON(m)
}

// MigratedTo is the location that state migrate moved data, a record or a
// value of kv as the backend keeps it, to, or "".
func MigratedTo(data []byte) string {
	var v struct {
		Tombstone *Tombstone `json:"tombstone"`
	}
	if json.Unmarshal(data, &v) != nil || v.Tombstone == nil {
		return ""
	}
	return v.Tombstone.Migrated
}

// ScopeKeys are the keys of a scope as state migrate sorts them: the
// records and tombstones and the values of kv that it moves, and what it
// leaves: tool/ of a local unit, which it refuses, and _forgotten/.
// Locks and backups are no state of their own.
type ScopeKeys struct {
	Meta      bool
	Records   []string
	KV        []string
	Tools     []string // the addresses whose tool/ holds files
	Forgotten int
}

// SortKeys sorts keys, a listing of scope.
func SortKeys(scope string, keys []string) ScopeKeys {
	var sk ScopeKeys
	for _, k := range keys {
		rest, ok := strings.CutPrefix(k, scope+"/")
		switch {
		case !ok:
		case rest == "_meta":
			sk.Meta = true
		case strings.HasPrefix(rest, "_kv/"):
			if CheckKVName(strings.TrimPrefix(rest, "_kv/")) == nil {
				sk.KV = append(sk.KV, k)
			}
		case strings.HasPrefix(rest, "_forgotten/"):
			sk.Forgotten++
		case strings.HasPrefix(rest, "_"):
		case strings.Contains("/"+rest, "/tool/"):
			addr, _, _ := strings.Cut("/"+rest, "/tool/")
			if addr = scope + addr; !slices.Contains(sk.Tools, addr) {
				sk.Tools = append(sk.Tools, addr)
			}
		case strings.HasSuffix(rest, "/state.json"):
			sk.Records = append(sk.Records, k)
		}
	}
	return sk
}

// Unmoved lists the keys of scope in b that state migrate moves, the
// values of kv when kv is set and the records otherwise, which are not yet
// tombstones that name location to. A backend that scans gives them in one
// operation.
func Unmoved(b Backend, scope, to string, kv bool) ([]string, error) {
	prefix := scope + "/"
	if kv {
		prefix = kvKey(scope, "")
	}
	keys, scanned, err := (&Store{Backend: b, Stack: scope}).scan(prefix)
	if err != nil {
		return nil, err
	}
	sk := SortKeys(scope, keys)
	candidates := sk.Records
	if kv {
		candidates = sk.KV
	}
	var out []string
	for _, k := range candidates {
		data, ok := scanned[k]
		if !ok {
			if data, _, err = b.Get(k); errors.Is(err, ErrNotExist) {
				continue
			} else if err != nil {
				return nil, err
			}
		}
		if MigratedTo(data) != to {
			out = append(out, k)
		}
	}
	return out, nil
}
