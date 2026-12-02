package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/opstruss/opstruss/internal/failpoint"
	"github.com/opstruss/opstruss/internal/model"
	"github.com/opstruss/opstruss/internal/state"
)

// Migration is what state migrate did with the state of a scope.
type Migration struct {
	Scope string `json:"scope"`
	// From and To are the locations of the backends, as moved_to and a
	// tombstone name them; FromName and ToName name them in messages.
	From     string `json:"from"`
	To       string `json:"to"`
	FromName string `json:"-"`
	ToName   string `json:"-"`
	// Done is moved; or recorded, when the state was in To already and
	// this checkout keeps it there now; or nothing, when From is To.
	Done    string `json:"done"`
	Records int    `json:"records"`
	KV      int    `json:"kv"`
	// Left counts the records that stay unused in the local backend of
	// this checkout, as another checkout moved the state already.
	Left int `json:"left"`
	// Unapproved says that the move needs an approval that nothing could
	// give, without a terminal to ask.
	Unapproved bool `json:"-"`
}

// Migrate moves the state of the scope that opts names from the backend
// that this checkout keeps it in, as backend.json says, to the backend
// that the project names now.
func Migrate(ctx context.Context, opts Options) (*Migration, error) {
	opts.stateOnly, opts.migrating = true, true
	e, err := loadContext(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer e.releaseSources()
	return e.migrate(ctx)
}

func (e *engine) migrate(ctx context.Context) (*Migration, error) {
	scope := e.p.StackName
	what := scopeText(scope)
	root := filepath.Join(e.root, "state")
	was, err := state.ReadBackendFile(root, scope)
	if err != nil {
		return nil, err
	}
	dst, dpb, err := e.backendOf(e.p)
	if err != nil {
		return nil, err
	}
	to := e.locationOf(dst)
	m := &Migration{Scope: scope, To: to, ToName: backendID(dst)}
	if was == nil && dpb == nil || was != nil && dpb != nil && identitySource(was.Uses) == dpb.source && was.Location == dpb.where() {
		m.From, m.FromName, m.Done = m.To, m.ToName, "nothing"
		// What a migrate that stopped, or another checkout, left here.
		if meta, err := e.metaIn(dst, scope, m.ToName); err != nil {
			return nil, err
		} else if meta != nil && meta.MovedTo != "" {
			return nil, fmt.Errorf("%w; name that backend in the project files, then run opstruss state migrate %s again",
				&state.MovedError{Stack: scope, To: meta.MovedTo}, scopeFlag(scope))
		}
		return m, nil
	}
	var src state.Backend = e.localBackend()
	if was != nil {
		if src, err = e.recordedBackend(scope, was); err != nil {
			return nil, err
		}
	}
	m.From, m.FromName = e.locationOf(src), backendID(src)
	if m.From == m.To {
		// Another plugin reaches the same place: nothing moves, and a mark
		// would stop the state that stays.
		meta, err := e.metaIn(dst, scope, m.ToName)
		switch {
		case err != nil:
			return nil, err
		case meta == nil:
			return nil, fmt.Errorf("%s has no state in %s; start it there with %s", what, m.ToName, initCommand(scope))
		case meta.MovedTo != "":
			return nil, fmt.Errorf("%w; name that backend in the project files", &state.MovedError{Stack: scope, To: meta.MovedTo})
		}
		m.Done = "recorded"
		return m, e.recordBackend(scope, dpb)
	}
	keys, err := src.List(scope + "/")
	if err != nil {
		return nil, err
	}
	sk := state.SortKeys(scope, keys)
	if len(sk.Tools) > 0 {
		return nil, e.toolsStay(sk.Tools)
	}
	from, err := e.metaIn(src, scope, m.FromName)
	if err != nil {
		return nil, err
	}
	into, err := e.metaIn(dst, scope, m.ToName)
	if err != nil {
		return nil, err
	}
	switch {
	case from != nil && from.MovedTo != "" && from.MovedTo != to:
		return nil, fmt.Errorf("the state of %s in %s moved to %s with opstruss state migrate already; name that backend in the project files", what, m.FromName, from.MovedTo)
	case from == nil && len(sk.Records)+len(sk.KV) > 0:
		return nil, &state.IncompleteError{Stack: scope}
	case into == nil || into.MovedTo != "":
		if from == nil {
			return nil, fmt.Errorf("%s has no state in %s, so nothing moves; start it in %s with %s", what, m.FromName, m.ToName, initCommand(scope))
		}
		return m, e.copyScope(ctx, m, src, dst, dpb, sk, to)
	case from == nil || from.MovedTo == to:
		m.Done = "recorded"
		return m, e.recordBackend(scope, dpb)
	case was != nil:
		return nil, fmt.Errorf("both %s and %s have the state of %s, and migrate moves no state over another; to keep the one in %s, remove %s, which names the other",
			m.FromName, m.ToName, what, m.ToName, filepath.Join(".opstruss", "state", scope, state.BackendFileName))
	}
	// Another checkout moved the state already, which this one has in its
	// local backend too: the state there is newer, so these records stay,
	// and the mark keeps any run from using them again.
	summary := fmt.Sprintf("%s has the state already, which another checkout moved there; this checkout keeps it there now", m.ToName)
	if n := len(sk.Records); n > 0 {
		summary += fmt.Sprintf(", and %s keeps %s of it, unused", m.FromName, counted(n, "a record", "records"))
	}
	if ok, err := e.approveMigration(ctx, m, summary); !ok {
		return m, err
	}
	h := state.NewHolder(state.NewRunID(), e.host)
	if err := e.markMoved(ctx, src, scope, to, h); err != nil {
		return nil, err
	}
	m.Done, m.Left = "recorded", len(sk.Records)
	return m, e.recordBackend(scope, dpb)
}

// copyScope copies the state of the scope from src to dst, the backend
// that the project names, at location to. It marks src first, so a run
// that starts there stops, and one that runs there makes no key that a
// listing after the mark misses; it writes _meta of dst last, which makes
// the state there, under its lock, which init takes too.
func (e *engine) copyScope(ctx context.Context, m *Migration, src, dst state.Backend, dpb *pluginBackend, sk state.ScopeKeys, to string) error {
	scope := m.Scope
	h := state.NewHolder(state.NewRunID(), e.host)
	if dpb != nil {
		if err := state.Probe(dpb, h); err != nil {
			return fmt.Errorf("backend %s at %s does not keep the contract that the state needs, %w", dpb.name, dpb.where(), err)
		}
	}
	summary := fmt.Sprintf("from %s to %s, %s and %s", m.FromName, m.ToName, counted(len(sk.Records), "a record", "records"), counted(len(sk.KV), "a kv key", "kv keys"))
	if sk.Forgotten > 0 {
		summary += fmt.Sprintf("; %s in _forgotten stay", counted(sk.Forgotten, "a file", "files"))
	}
	if ok, err := e.approveMigration(ctx, m, summary); !ok {
		return err
	}
	return e.withLock(ctx, dst, state.MetaLockKey(scope), "_meta of "+scopeText(scope)+" in "+m.ToName, h, func() error {
		return e.copyUnder(ctx, m, src, dst, dpb, to, h)
	})
}

// copyUnder is copyScope under the lock of _meta of the scope in dst.
func (e *engine) copyUnder(ctx context.Context, m *Migration, src, dst state.Backend, dpb *pluginBackend, to string, h state.Holder) error {
	scope := m.Scope
	// The state may have reached dst since it was read, before the lock.
	into, err := e.metaIn(dst, scope, m.ToName)
	switch {
	case err != nil:
		return err
	case into != nil && into.MovedTo == "":
		return fmt.Errorf("%s has the state of %s now; run opstruss state migrate %s again", m.ToName, scopeText(scope), scopeFlag(scope))
	case into == nil:
		// What a stopped attempt copied is in src too, as a tombstone.
		left, err := leftIn(src, dst, scope)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return fmt.Errorf("%s has %s of %s without its _meta, such as %s, which %s does not have, so they are no copy of this state; remove them from that storage, or keep the state in another place",
				m.ToName, counted(len(left), "a key", "keys"), scopeText(scope), left[0], m.FromName)
		}
	}
	if err := e.markMoved(ctx, src, scope, to, h); err != nil {
		return err
	}
	failpoint.Hit("migrate-after-mark")
	for {
		keys, err := state.Unmoved(src, scope, to, false)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			break
		}
		for _, k := range keys {
			addr := strings.TrimSuffix(k, "/state.json")
			err := e.withLock(ctx, src, state.LockKey(addr), addr, h, func() error {
				ok, err := moveKey(src, dst, k, to, h.Run)
				if ok {
					m.Records++
				}
				return err
			})
			if err != nil {
				return err
			}
		}
	}
	// One lock holds every value of kv, and a run reads _meta under it
	// before it makes a value, so the listing under it finds every value
	// that a run made before the mark.
	err = e.withLock(ctx, src, state.KVLockKey(scope), "kv of "+scopeText(scope), h, func() error {
		for {
			keys, err := state.Unmoved(src, scope, to, true)
			if err != nil || len(keys) == 0 {
				return err
			}
			for _, k := range keys {
				ok, err := moveKey(src, dst, k, to, h.Run)
				if err != nil {
					return err
				}
				if ok {
					m.KV++
				}
			}
		}
	})
	if err != nil {
		return err
	}
	if into != nil {
		if err := clearLeft(src, dst, scope); err != nil {
			return err
		}
	}
	data, _, err := src.Get(state.MetaKey(scope))
	if err != nil {
		return err
	}
	meta, err := state.DecodeMeta(data)
	if err != nil {
		return err
	}
	meta.MovedTo, meta.Version = "", state.MetaVersion
	if data, err = state.EncodeMeta(meta); err != nil {
		return err
	}
	_, etag, err := dst.Get(state.MetaKey(scope))
	if err != nil && !errors.Is(err, state.ErrNotExist) {
		return err
	}
	if _, err := dst.Put(state.MetaKey(scope), data, etag); err != nil {
		return err
	}
	failpoint.Hit("migrate-after-meta")
	m.Done = "moved"
	return e.recordBackend(scope, dpb)
}

// withLock runs fn under the lock key of be, which what names in messages.
func (e *engine) withLock(ctx context.Context, be state.Backend, key, what string, h state.Holder, fn func() error) (err error) {
	token, err := e.waitKey(ctx, be, key, what, h)
	if err != nil {
		return err
	}
	defer func() {
		if uerr := be.Unlock(key, token); err == nil {
			err = uerr
		}
	}()
	return fn()
}

// moveKey copies key from src to dst as it is, sensitive values sealed with
// the data key that _meta of dst gets too, and leaves a tombstone in src
// that keeps it; the caller holds the lock of key. A copy that a stopped
// attempt left in dst is kept when it is the same, and replaced when not,
// as no run writes dst before its _meta is there.
func moveKey(src, dst state.Backend, key, to, run string) (bool, error) {
	data, etag, err := src.Get(key)
	if errors.Is(err, state.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch at := state.MigratedTo(data); {
	case at == to:
		return false, nil
	case at != "":
		return false, fmt.Errorf("%s moved to %s with opstruss state migrate already", key, at)
	}
	cur, curEtag, err := dst.Get(key)
	switch {
	case errors.Is(err, state.ErrNotExist):
		_, err = dst.Put(key, data, "")
	case err == nil && !bytes.Equal(cur, data):
		_, err = dst.Put(key, data, curEtag)
	}
	if err != nil {
		return false, err
	}
	failpoint.Hit("migrate-after-put")
	tomb, err := state.Migrated(data, to, run, time.Now())
	if err != nil {
		return false, fmt.Errorf("%s: %w", key, err)
	}
	if _, err := src.Put(key, tomb, etag); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return false, fmt.Errorf("%s changed while it moved; run opstruss state migrate again", key)
		}
		return false, err
	}
	failpoint.Hit("migrate-after-tombstone")
	return true, nil
}

// leftIn lists the records and values of kv of the scope in dst that src
// does not have.
func leftIn(src, dst state.Backend, scope string) ([]string, error) {
	keys, err := src.List(scope + "/")
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	sk := state.SortKeys(scope, keys)
	for _, k := range append(sk.Records, sk.KV...) {
		have[k] = true
	}
	if keys, err = dst.List(scope + "/"); err != nil {
		return nil, err
	}
	var left []string
	sk = state.SortKeys(scope, keys)
	for _, k := range append(sk.Records, sk.KV...) {
		if !have[k] {
			left = append(left, k)
		}
	}
	return left, nil
}

// clearLeft removes from dst, a backend that the scope left once, the
// records and values of kv that src does not have, whose tombstones would
// stop the units that come back.
func clearLeft(src, dst state.Backend, scope string) error {
	left, err := leftIn(src, dst, scope)
	if err != nil {
		return err
	}
	for _, k := range left {
		_, etag, err := dst.Get(k)
		if errors.Is(err, state.ErrNotExist) {
			continue
		}
		if err == nil {
			err = dst.Delete(k, etag)
		}
		if err != nil && !errors.Is(err, state.ErrNotExist) {
			return err
		}
	}
	return nil
}

// markMoved writes location to as moved_to of _meta of scope in be, under
// the lock of _meta, so no run uses that state again.
func (e *engine) markMoved(ctx context.Context, be state.Backend, scope, to string, h state.Holder) error {
	return e.withLock(ctx, be, state.MetaLockKey(scope), "_meta of "+scopeText(scope), h, func() error {
		return markMeta(be, scope, to)
	})
}

// markMeta writes location to as moved_to of _meta of scope in be; the
// caller holds the lock of _meta.
func markMeta(be state.Backend, scope, to string) error {
	data, etag, err := be.Get(state.MetaKey(scope))
	if errors.Is(err, state.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := state.DecodeMeta(data)
	if err != nil {
		return err
	}
	switch m.MovedTo {
	case to:
		return nil
	case "":
	default:
		return fmt.Errorf("the state of %s moved to %s with opstruss state migrate meanwhile", scopeText(scope), m.MovedTo)
	}
	m.MovedTo, m.Version = to, state.MetaMovedVersion
	if data, err = state.EncodeMeta(m); err != nil {
		return err
	}
	_, err = be.Put(state.MetaKey(scope), data, etag)
	return err
}

// metaIn reads _meta of scope in be, which where names, or nil when there
// is none; one of another project is refused.
func (e *engine) metaIn(be state.Backend, scope, where string) (*state.Meta, error) {
	data, _, err := be.Get(state.MetaKey(scope))
	if errors.Is(err, state.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := state.DecodeMeta(data)
	if err != nil {
		return nil, err
	}
	if m.Project != e.p.Name {
		return nil, fmt.Errorf("%s keeps %s of project %s, not %s; give each project a place of its own", where, scopeText(scope), m.Project, e.p.Name)
	}
	return m, nil
}

// waitKey takes the lock key of be, waiting while another holds it, as a
// run waits for the lock of a unit; what names the lock in messages.
func (e *engine) waitKey(ctx context.Context, be state.Backend, key, what string, h state.Holder) (string, error) {
	var last string
	for delay := 20 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		token, err := be.Lock(key, h)
		var le *state.LockedError
		if !errors.As(err, &le) {
			return token, err
		}
		if who := le.Holder.Run; who != "" && who != last {
			e.notice(Event{Type: "diagnostic", Level: "info", Message: fmt.Sprintf("waiting for the lock of %s held by %s", what, le.Holder)})
			last = who
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for the lock of %s: %w", what, context.Cause(ctx))
		case <-time.After(delay):
		}
	}
}

// approveMigration asks whether to move the state as summary says, unless
// --yes approved it; without a terminal to ask, nothing moves.
func (e *engine) approveMigration(ctx context.Context, m *Migration, summary string) (bool, error) {
	if e.opts.Yes {
		return true, nil
	}
	if e.opts.Approve == nil {
		m.Unapproved = true
		return false, nil
	}
	ok, err := e.opts.Approve(ctx, Question{Op: "migrate", Address: scopeText(m.Scope), Summary: summary})
	if err == nil && !ok {
		err = fmt.Errorf("the state of %s stays in %s", scopeText(m.Scope), m.FromName)
	}
	return ok, err
}

// recordBackend keeps in backend.json the backend that the state of scope
// is in now, pb, or no file for the local backend.
func (e *engine) recordBackend(scope string, pb *pluginBackend) error {
	root := filepath.Join(e.root, "state")
	if pb == nil {
		return state.RemoveBackendFile(root, scope)
	}
	was, err := state.ReadBackendFile(root, scope)
	if err != nil {
		return err
	}
	return e.keepOrigin(scope, pb, was)
}

// toolsStay says why the state of the scope cannot move while units keep
// the state of their tool in tool/ of the local backend: no other backend
// has a tool/, and the tool moves its own state.
func (e *engine) toolsStay(addrs []string) error {
	var units []string
	for _, a := range addrs {
		units = append(units, e.short(a))
	}
	who, unit := "units "+strings.Join(units, ", ")+" keep the state of their tool", "<unit>"
	if len(units) == 1 {
		who, unit = "unit "+units[0]+" keeps the state of its tool", units[0]
	}
	return fmt.Errorf("%s in tool/ of the local backend, which opstruss state migrate does not move: with the local backend still in the project files, give the unit a backend of its tool, move its state there with opstruss exec %s -- <the tool's own migration>, such as tofu init -migrate-state, and run opstruss state rm %s --tool before you migrate",
		who, unit, unit)
}

// locationOf names be as moved_to and a tombstone of state migrate do.
func (e *engine) locationOf(be state.Backend) string {
	if pb, ok := be.(*pluginBackend); ok {
		return pb.where()
	}
	return be.(*state.Local).Location(e.host)
}

// initCommand is the command that starts the state of scope.
func initCommand(scope string) string {
	if scope == model.GlobalScope {
		return "opstruss init"
	}
	return "opstruss init --stack " + scope
}

// counted is one when n is 1, and n with many otherwise.
func counted(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", n, many)
}
