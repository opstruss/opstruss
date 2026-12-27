package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/opstruss/opstruss/internal/expr"
	"github.com/opstruss/opstruss/internal/failpoint"
	"github.com/opstruss/opstruss/internal/model"
	"github.com/opstruss/opstruss/internal/plugin"
	"github.com/opstruss/opstruss/internal/record"
	"github.com/opstruss/opstruss/internal/secret"
	"github.com/opstruss/opstruss/internal/state"
)

// MaxRecord is the most a record takes; a pending record must have room
// for the largest outputs before its program runs.
const MaxRecord = 2 << 20

// Plan previews the selected units: what up would run, and why.
func Plan(opts Options) (*Result, error) { return PlanContext(context.Background(), opts) }

// PlanContext previews units with cancellable dependency preparation.
func PlanContext(ctx context.Context, opts Options) (*Result, error) {
	return runCommand(ctx, opts, "plan")
}

// Up runs the turn of each selected unit in graph order, units that do not
// depend on each other in parallel, then destroys what left the files.
func Up(ctx context.Context, opts Options) (*Result, error) { return runCommand(ctx, opts, "up") }

// Destroy destroys the selected units, units that depend on others first,
// each with the destroy contract in its record.
func Destroy(ctx context.Context, opts Options) (*Result, error) {
	return runCommand(ctx, opts, "destroy")
}

func runCommand(ctx context.Context, opts Options, op string) (*Result, error) {
	e, err := open(ctx, opts, op, "")
	if err != nil {
		return nil, err
	}
	defer e.releaseSources()
	ctx = e.ctx
	if op != "destroy" {
		for _, msg := range e.undeclaredStacks() {
			e.warn("", "%s", msg)
		}
	}
	if err := e.syncKeys(); err != nil {
		e.fail("", err)
	} else if _, _, err := e.unitPass(ctx, op, pass{units: opts.Units, yes: opts.Yes, force: opts.Force, noDeps: opts.NoDeps, source: "--yes"}); err != nil {
		e.fail("", err)
	}
	// An up in the daemon installs the triggers again, also when a unit
	// waits for approval, and says so when it cannot.
	if op == "up" && opts.Install != nil {
		var lease *LeaseError
		if err := opts.Install(opts.Inputs); errors.As(err, &lease) {
			e.warn("", "%v", err)
		} else if err != nil {
			e.failWith(Event{Type: "trigger", Level: "error", Message: err.Error()})
		} else if e.unitsHint != "" {
			e.say("run", "", "%s", e.unitsHint)
		}
	}
	outcome := map[int]string{0: success, 1: failure, 2: skipped}[e.exit]
	e.close(outcome, nil, nil)
	return e.result(), nil
}

// previewAll expands and plans every unit, so a unit knows whether this
// run changes the units it reads before it is planned: a unit waits for
// the units it depends on, and the plans of units that do not read each
// other run at once, at most OPSTRUSS_PARALLEL, as their turns do. The
// plan lines come in graph order.
func (e *engine) previewAll(ctx context.Context) {
	done := make(map[string]chan struct{}, len(e.p.Order))
	for _, path := range e.p.Order {
		done[path] = make(chan struct{})
	}
	found := make([][]*instance, len(e.p.Order))
	slots := make(chan struct{}, e.parallel)
	for i, path := range e.p.Order {
		go func() {
			defer close(done[path])
			for _, d := range e.p.Deps[path] {
				<-done[d]
			}
			insts, err := e.expand(path)
			if err != nil {
				insts = []*instance{e.broken(path, err)}
			}
			var wg sync.WaitGroup
			for _, inst := range insts {
				e.mu.Lock()
				for _, d := range e.p.Deps[path] {
					inst.deps = append(inst.deps, e.depsOf(inst, d)...)
				}
				e.mu.Unlock()
				if err != nil {
					continue
				}
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					e.preview(ctx, inst)
				})
			}
			wg.Wait()
			e.mu.Lock()
			e.byUnit[path] = insts
			e.mu.Unlock()
			found[i] = insts
		}()
	}
	for i, path := range e.p.Order {
		<-done[path]
		for _, inst := range found[i] {
			if e.sel.has(inst) {
				e.sayPlan(inst)
			}
		}
		e.insts = append(e.insts, found[i]...)
	}
	e.expandComponents()
	// Two units that keep the tool's state in one backend overwrite each
	// other's.
	first := map[string]*instance{}
	for _, inst := range e.insts {
		if inst.backend == "" {
			continue
		}
		if other := first[inst.backend]; other != nil {
			err := fmt.Errorf("%s and %s have the same input backend; each unit keeps its own state", other.address, inst.address)
			other.plan, inst.plan = plan{err: err}, plan{err: err}
			for _, i := range []*instance{other, inst} {
				if e.sel.has(i) {
					e.sayPlan(i)
				}
			}
			continue
		}
		first[inst.backend] = inst
	}
}

// sayPlan writes the plan line of inst, with its plan as units.<n>.plan has
// it, for readers of --json.
func (e *engine) sayPlan(inst *instance) {
	e.emit(Event{Type: "plan", Level: "info", Address: inst.address, Task: "plan", Message: inst.plan.summary(),
		Status: record.Finished, Outcome: inst.plan.outcome(), Plan: inst.plan.view(inst.plan.exact())})
}

// broken stands for the instances of the unit at path, which could not be
// found, at its address without keys.
func (e *engine) broken(path string, err error) *instance {
	n := e.p.Nodes[path]
	f := e.top
	if root := e.p.Nodes[strings.Split(path, "/")[0]]; root != nil {
		if frames, ferr := e.parentFrames(root); ferr == nil && len(frames) == 1 {
			f = frames[0]
		}
	}
	return &instance{unit: path, keys: make([]string, strings.Count(path, "/")+1), address: f.address + "/" + path, node: n,
		frame: f, def: n.Def(), dir: n.Dir(), done: make(chan struct{}), plan: plan{err: err}}
}

func (e *engine) preview(ctx context.Context, inst *instance) {
	rec, err := e.snap.Get(inst.address)
	e.movesMu.Lock()
	moved, moveErr := e.moveFrom[inst.address], e.moveFailed[inst.address]
	e.movesMu.Unlock()
	if err == nil {
		err = moveErr
	}
	if err != nil {
		inst.plan.err = err
		return
	}
	if moved != nil {
		rec = moved
	}
	e.setRecord(inst, rec)
	if !e.sel.has(inst) {
		return
	}
	for _, p := range unreachedPass(inst.def) {
		e.warn(inst.address, "pass: %s does not reach plugin %s, which does not ask for it", p, inst.def.Target.Package.Name)
	}
	if err := tombstoned(rec, e.short(inst.address)); err != nil {
		inst.plan.err = err
		return
	}
	// A unit after one that cannot be planned is not planned either, as up
	// skips it, rather than read outputs that are not there.
	for _, d := range inst.deps {
		if e.sel.has(d) && (d.plan.err != nil || d.plan.blocked != "") {
			inst.plan.blocked = cmp.Or(d.plan.blocked, d.address)
			return
		}
	}
	if h, held, err := e.snap.Held(inst.address, e.holder); err != nil {
		inst.plan.err = err
		return
	} else if held {
		inst.plan.locked = h.String()
		return
	}
	r, err := e.resolve(inst, true)
	switch {
	case err != nil:
		inst.plan.err = err
		return
	case len(r.waitFor) > 0:
		// What is known without the outputs it waits for is said now.
		inst.plan.waitFor, inst.plan.reads = r.waitFor, r.reads
		inst.plan.auto = e.approvalOf(inst.def) == "auto"
		switch {
		case rec == nil:
			inst.plan.cause, inst.plan.reason = "new", "new"
		case rec.Pending != nil:
			inst.plan.cause, inst.plan.reason = "pending", pendingReason(rec.Pending)
		case e.forced(inst):
			inst.plan.cause, inst.plan.reason = "forced", "forced"
		}
		return
	}
	if r.plugin != nil && r.plugin.tool != "" {
		if b := r.plugin.inputs["backend"]; b != nil && b != "" {
			inst.backend = expr.JSON(b)
		}
	}
	if err := e.missing(inst, r); err != nil {
		// A unit that runs first in this run may install the program.
		if ups := e.runsBefore(inst); len(ups) > 0 {
			inst.plan.waitFor = ups
			inst.plan.auto = e.approvalOf(inst.def) == "auto"
			e.warn(inst.address, "%v; planned at its turn, after %s", err, unitsText(ups))
			return
		}
		inst.plan.err = err
		return
	}
	if r.plugin != nil && r.plugin.plan != nil {
		// The plan of a plugin reads and may prepare the work directory,
		// so it runs under the lock, which another run may hold.
		token, err := e.store.Lock(inst.address, e.holder)
		var le *state.LockedError
		switch {
		case errors.As(err, &le):
			inst.plan.locked = le.Holder.String()
			return
		case err != nil:
			inst.plan.err = err
			return
		}
		defer func() { _ = e.store.Unlock(inst.address, token) }()
		// The plan line of the unit ends what the plan of its plugin starts.
		e.begin("unit", inst.address, "plan", "", "plan: started")
	}
	inst.plan = e.decide(ctx, inst, r, rec, nil)
	inst.plan.auto = e.approvalOf(inst.def) == "auto"
	// A pattern that matches nothing never runs the unit again; it may also
	// name what a unit before it makes, so it is a warning.
	for _, pattern := range inst.plan.emptySources {
		rel, _ := filepath.Rel(e.p.Dir, inst.dir)
		e.warn(inst.address, "sources: %s matches no file in %s", pattern, filepath.ToSlash(rel)+"/")
	}
}

// credentialHint says how to give a variable of names that redaction takes
// for a credential, such as AWS_SESSION_TOKEN, which changes each session:
// pass: is for what names the target, which a record keeps.
func credentialHint(names []string) string {
	creds := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !secret.HiddenName(n) })
	switch len(creds) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("; if %s is a credential that changes, give it with secrets: (from_env: %s) and env:, not pass:", creds[0], creds[0])
	}
	return fmt.Sprintf("; if %s are credentials that change, give each with secrets: (from_env: <name>) and env:, not pass:", strings.Join(creds, " and "))
}

// missing says which program of requires: is not in PATH.
func (e *engine) missing(inst *instance, r *resolved) error {
	for _, name := range r.requires {
		if _, err := plugin.LookPath(name, e.requiredPath(r)); err != nil {
			if r.plugin != nil {
				return fmt.Errorf("plugin %s requires %s, which is not in PATH", r.plugin.target.Package.Name, name)
			}
			return fmt.Errorf("requires: %w", err)
		}
	}
	return nil
}

// runsBefore names the instances that inst depends on and this run runs,
// in plan order.
func (e *engine) runsBefore(inst *instance) []string {
	var ups []*instance
	for _, d := range inst.deps {
		if (d.plan.run || len(d.plan.waitFor) > 0) && e.sel.has(d) {
			ups = append(ups, d)
		}
	}
	return e.inPlanOrder(ups)
}

// tombstoned says why a unit cannot take the address of rec, which name
// writes as opstruss state rm takes it: a move or a forget left it, or an
// instance of a component has it.
func tombstoned(rec *state.Record, name string) error {
	if rec != nil && rec.Tombstone == nil && rec.Kind == "component" {
		return errors.New("an instance of a component has this address; destroy what is inside with the files that still use the component first")
	}
	if rec == nil || rec.Tombstone == nil {
		return nil
	}
	if to := rec.Tombstone.Migrated; to != "" {
		return fmt.Errorf("this address moved to %s with opstruss state migrate in run %s, while this run ran", to, rec.Tombstone.Run)
	}
	if to := rec.Tombstone.MovedTo; to != "" {
		return fmt.Errorf("this address moved to %s in run %s; these files are older than that move", to, rec.Tombstone.Run)
	}
	return fmt.Errorf("this address was forgotten in run %s; opstruss state rm %s removes the tombstone so the name can be used again", rec.Tombstone.Run, name)
}

// decide plans an instance from its record: up runs a new unit, one whose
// last attempt did not finish, one forced, one whose digest changed, and one
// whose generates are missing. What the plan of a plugin writes waits in
// held when it is not nil.
func (e *engine) decide(ctx context.Context, inst *instance, r *resolved, rec *state.Record, held *heldLogs) plan {
	d, err := e.digest(inst, r)
	if err != nil {
		return plan{err: err}
	}
	p := plan{digest: d.digest, parts: d.parts, run: true, emptySources: d.empty}
	if a := pendingMove(rec); a != nil {
		return plan{err: fmt.Errorf("this address is moving to %s in run %s; the files with that moved: finish it", a.Peer, a.Run)}
	}
	if rec != nil {
		// Attempts with the contract up writes become part of the record.
		destroy := e.destroyContract(inst, r)
		p.contract = !same(rec.Destroy, destroy)
		for _, a := range rec.Abandoned {
			if !sameTarget(a.Destroy, destroy) {
				if err := e.checkDestroy(ctx, a.Destroy); err != nil {
					return plan{err: err}
				}
				p.teardown = append(p.teardown, a.Run)
			}
		}
		if a := rec.Pending; a != nil && a.Op == "up" && !sameTarget(a.Destroy, destroy) {
			if err := e.checkDestroy(ctx, a.Destroy); err != nil {
				return plan{err: err}
			}
			p.teardown = append(p.teardown, a.Run)
		}
	}
	switch {
	case rec == nil:
		p.cause, p.reason = "new", "new"
	case rec.Pending != nil:
		p.cause, p.reason = "pending", pendingReason(rec.Pending)
	case len(changedPass(rec, r)) > 0:
		// The destroy of the record reaches the target of the values it
		// recorded; up with others would leave that target without one.
		changed := changedPass(rec, r)
		names := strings.Join(changed, ", ")
		if !e.forced(inst) {
			verb := "differs"
			if len(changed) > 1 {
				verb = "differ"
			}
			return plan{err: fmt.Errorf("context changed: %s %s from the record, whose destroy reaches the old target; up --force moves the unit and forgets that target%s", names, verb, credentialHint(changed))}
		}
		p.cause, p.reason = "context", "context changed: "+names+"; forced, the old target is forgotten"
	case e.forced(inst):
		p.cause, p.reason = "forced", "forced"
	case rec.Digest != d.digest:
		p.cause, p.reason, p.changed = "definition", "definition changed", changedParts(rec.Parts, d.parts)
		if len(p.changed) > 0 {
			p.reason += ": " + someOf(p.changed, 5)
		}
	case r.service != nil && !e.running(inst.address):
		p.cause, p.reason = "not_running", "not running"
	case len(d.missing) > 0:
		p.cause, p.reason = "generates", "generates missing: "+strings.Join(d.missing, ", ")
	default:
		p.run = false
	}
	if err := e.toolMoved(inst, r); err != nil {
		return plan{err: err}
	}
	if r.plugin != nil && r.plugin.plan != nil {
		pp, err := e.planPlugin(ctx, inst, r, rec, held)
		if err != nil {
			return plan{err: err}
		}
		if inst.def.Protect {
			if err := protects(pp.Changes); err != nil {
				return plan{err: err}
			}
		}
		p.changes, p.outputs, p.pluginDigest, p.inexact = pp.Changes, pp.Outputs, pp.Digest, !pp.Exact
		switch {
		case len(pp.Changes) > 0 && !p.run:
			p.run, p.cause, p.reason = true, "plan", "plan: "+describe(pp.Changes)
		case len(pp.Changes) > 0:
			p.reason += "; plan: " + describe(pp.Changes)
		}
	}
	return p
}

// endAttempt writes in rec that its pending attempt ended without
// succeeding, cancelled when parent, the context of the run, ended, so
// the next plan says so rather than that it did not finish; a record that
// cannot be written keeps the attempt as one that did not finish.
func (e *engine) endAttempt(addr string, rec *state.Record, etag string, parent context.Context) {
	rec.Pending.Outcome, rec.Pending.Ended = failure, record.Stamp(time.Now())
	if parent.Err() != nil {
		rec.Pending.Outcome = cancelled
	}
	if _, err := e.store.Put(addr, rec, etag); err != nil {
		e.debug(addr, "the record keeps the attempt as one that did not finish: %v", err)
	}
}

// pendingReason says what the attempt that a record has pending left: one
// that ended without succeeding says how, and one that did not end, as
// when its process died, says who ran it.
func pendingReason(a *state.Attempt) string {
	switch a.Outcome {
	case failure:
		return fmt.Sprintf("%s of run %s failed", a.Op, a.Run)
	case cancelled:
		return fmt.Sprintf("%s of run %s was cancelled", a.Op, a.Run)
	}
	return fmt.Sprintf("%s of %s did not finish", a.Op, a.Holder)
}

// someOf joins the first n of names, and says how many more there are.
func someOf(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(names[:n], ", "), len(names)-n)
}

func (e *engine) forced(inst *instance) bool {
	return e.pass.force && e.sel.named(inst)
}

// changedPass names the pass variables whose values differ from those
// recorded with destroy.
func changedPass(rec *state.Record, r *resolved) []string {
	if rec.Destroy == nil {
		return nil
	}
	var names []string
	for k, fp := range rec.Destroy.Pass {
		if v, ok := r.pass[k]; !ok || fingerprint(v) != fp {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

func (e *engine) setRecord(inst *instance, rec *state.Record) {
	e.mu.Lock()
	inst.record = rec
	e.mu.Unlock()
}

// finish says how an instance ended; units that read it see its outputs.
func (e *engine) finish(inst *instance, outcome string, changed bool, outputs, marks map[string]any) {
	e.mu.Lock()
	inst.outcome, inst.changed, inst.outputs, inst.outMarks = outcome, changed, outputs, marks
	e.mu.Unlock()
}

// outputMarks marks the sensitive outputs of a unit: those it or its
// plugin declares so, those its program names in OPSTRUSS_RESULT, and those
// that hold a sensitive value, which a diagnostic names unless quiet. The
// values of them are hidden from then on.
func (e *engine) outputMarks(inst *instance, r *resolved, res *plugin.Result, quiet bool) map[string]any {
	marks := map[string]any{}
	for k, o := range inst.def.Outputs {
		if o.Sensitive {
			marks[k] = true
		}
	}
	if r.plugin != nil {
		for k, o := range r.plugin.target.Package.Plugin.Outputs.Declared {
			if o.Sensitive {
				marks[k] = true
			}
		}
	}
	for _, k := range res.Sensitive {
		marks[k] = true
	}
	if quiet {
		for k, v := range res.Outputs {
			if e.redact.Contains(v) {
				marks[k] = true
			}
		}
	} else {
		marks = e.markContent(res.Outputs, marks, Event{Address: inst.address, Task: "up"})
	}
	for k := range marks {
		if _, ok := res.Outputs[k]; !ok {
			delete(marks, k)
		}
	}
	e.hide(res.Outputs, anyMarks(marks))
	return marks
}

// withHidden is hidden with the names of the parts in more in place of its
// own.
func withHidden(hidden, more map[string][]string, parts ...string) map[string][]string {
	out := map[string][]string{}
	for p, names := range hidden {
		out[p] = names
	}
	for _, p := range parts {
		if len(more[p]) > 0 {
			out[p] = more[p]
		} else {
			delete(out, p)
		}
	}
	return out
}

// turns runs every instance once the instances it depends on are done, at
// most OPSTRUSS_PARALLEL at once. Those that are ready start in the order
// of the plan, each holding its place there before any of them runs, so
// their questions come in that order whatever their plans take.
func (e *engine) turns(ctx context.Context) {
	left := map[*instance]int{} // the instances not started, by the instances they wait for
	next := map[*instance][]*instance{}
	for _, inst := range e.insts {
		left[inst] = len(inst.deps)
		for _, d := range inst.deps {
			next[d] = append(next[d], inst)
		}
	}
	end := func(inst *instance) {
		close(inst.done)
		for _, n := range next[inst] {
			left[n]--
		}
	}
	ended := make(chan *instance)
	running := 0
	for len(left) > 0 || running > 0 {
		moved := false
		for place, inst := range e.insts {
			if n, ok := left[inst]; !ok || n > 0 || running == e.parallel {
				continue
			}
			delete(left, inst)
			moved = true
			inst.upstreamRan = slices.ContainsFunc(inst.deps, func(d *instance) bool { return d.ran() || d.upstreamRan })
			if skip := e.skips(ctx, inst); skip {
				end(inst)
				continue
			}
			running++
			inst.place = place
			leave := e.asks.enter(place)
			go func() {
				e.turn(ctx, inst, leave)
				ended <- inst
			}()
		}
		if moved {
			continue
		}
		inst := <-ended
		running--
		end(inst)
	}
}

// skips finishes inst without its turn when it is not selected, when an
// instance it depends on did not succeed, or when its turn would find what
// its plan found (quiet): then it takes no lock and reads nothing.
func (e *engine) skips(ctx context.Context, inst *instance) bool {
	if !e.sel.has(inst) {
		e.finish(inst, success, false, nil, nil)
		return true
	}
	for _, d := range inst.deps {
		if d.outcome != success {
			e.finish(inst, skipped, false, nil, nil)
			if d.stopped {
				e.ended(inst.address, "up", skipped, "skipped: %s stopped at plan", d.address)
			} else {
				e.ended(inst.address, "up", skipped, "skipped: %s is %s", d.address, d.outcome)
			}
			return true
		}
	}
	if !e.quiet(inst) {
		return false
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		e.finish(inst, cancelled, false, nil, nil)
		e.ended(inst.address, "up", cancelled, "interrupted before its turn")
		return true
	}
	rec := inst.record
	e.finish(inst, success, false, rec.Outputs, hiddenMarks(rec.Hidden[state.PartOutputs]))
	e.ended(inst.address, "up", success, "unchanged")
	return true
}

// quiet says whether the plan of inst is all that its turn would do: it
// changes nothing, exactly, with the destroy contract of the record, and no
// instance it depends on, at any depth, ran in this run. What changed in
// its files since the plan otherwise waits for the next run, so what runs
// is what was approved.
func (e *engine) quiet(inst *instance) bool {
	p := inst.plan
	if !p.exact() || p.inexact || p.run || len(p.teardown) > 0 || p.contract || e.moveFailed[inst.address] != nil {
		return false
	}
	return !inst.upstreamRan
}

// turn is the turn of one instance: it takes the address lock, plans again
// with what its upstream units gave in this run, asks for approval, marks
// the record pending, runs the program, and writes the record. It calls
// leave once it asked or knows that it will not ask.
func (e *engine) turn(ctx context.Context, inst *instance, leave func()) {
	defer leave()
	addr := inst.address
	if errors.Is(ctx.Err(), context.Canceled) {
		// The run was interrupted before this turn, as at a question.
		e.finish(inst, cancelled, false, nil, nil)
		e.ended(addr, "up", cancelled, "interrupted before its turn")
		return
	}
	failed := func(err error) {
		if errors.Is(ctx.Err(), context.Canceled) {
			// The run was interrupted while the unit ran, which stopped it.
			e.finish(inst, cancelled, false, nil, nil)
			e.ended(addr, "up", cancelled, "%s", interruptedText(err))
			return
		}
		e.finish(inst, failure, false, nil, nil)
		e.failOp(addr, "up", err)
	}
	if inst.plan.err != nil {
		failed(inst.plan.err)
		return
	}
	if err := e.moveFailed[addr]; err != nil {
		failed(err)
		return
	}
	timeout := DefaultTimeout
	if t := inst.def.Timeout; t != "" {
		d, err := time.ParseDuration(t)
		if err != nil {
			failed(fmt.Errorf("timeout: %w", err))
			return
		}
		timeout = d
	}
	parent := ctx
	ctx, cancel := withTimeout(ctx, timeout)
	defer cancel()
	token, err := e.lock(ctx, addr)
	if err != nil {
		failed(err)
		return
	}
	defer func() { _ = e.store.Unlock(addr, token) }()
	rec, etag, err := e.store.Get(addr)
	if err == nil {
		err = tombstoned(rec, e.short(addr))
	}
	if err == nil && rec != nil && rec.Pending != nil && rec.Pending.Run != e.runID {
		err = e.waitForPrograms(ctx, addr, rec.Pending)
	}
	if err != nil {
		failed(err)
		return
	}
	e.setRecord(inst, rec)
	r, err := e.resolve(inst, false)
	if err != nil {
		inst.turnPlan = &plan{err: err}
		failed(err)
		return
	}
	if err := e.missing(inst, r); err != nil {
		inst.turnPlan = &plan{err: err}
		failed(err)
		return
	}
	// The plan of the preview showed what the plugin wrote; the same plan
	// again does not show it twice, as only a plan that changed is news.
	var held *heldLogs
	if inst.plan.pluginDigest != "" {
		held = &heldLogs{}
	}
	p := e.decide(ctx, inst, r, rec, held)
	inst.turnPlan = &p
	if held != nil {
		held.release(e, p.err != nil || p.approval() != inst.plan.approval())
	}
	if p.err != nil {
		failed(p.err)
		return
	}
	e.debug(addr, "took the lock; digest %s; %s", p.digest, p.summary())
	destroy := e.destroyContract(inst, r)
	if p.run || len(p.teardown) > 0 || rec != nil && !same(rec.Destroy, destroy) {
		// Only the checkout that keeps a service writes its record, whatever
		// the unit is now.
		if err := e.serviceElsewhere(addr, rec); err != nil {
			failed(err)
			return
		}
	}
	if !p.run && len(p.teardown) == 0 {
		leave()
		// A destroy contract that changed alone is written without running.
		if !same(rec.Destroy, destroy) {
			rec.Destroy = destroy
			rec.Hidden = withHidden(rec.Hidden, r.hidden(destroy), state.PartEnv, state.PartEnvFiles)
			if _, err := e.store.Put(addr, rec, etag); err != nil {
				failed(err)
				return
			}
		}
		e.finish(inst, success, false, rec.Outputs, hiddenMarks(rec.Hidden[state.PartOutputs]))
		e.ended(addr, "up", success, "unchanged")
		return
	}
	approval := e.approvalOf(inst.def)
	if approval != "auto" {
		source, why, waited := e.approves(ctx, Question{Op: "up", Address: addr, Summary: p.summary()}, p.approval(), inst.place)
		if why != "" && errors.Is(ctx.Err(), context.Canceled) {
			// The run was interrupted while the unit waited for its answer.
			e.finish(inst, cancelled, false, nil, nil)
			e.ended(addr, "up", cancelled, "interrupted before its approval")
			return
		}
		if why != "" {
			inst.stopped = true
			e.finish(inst, skipped, false, nil, nil)
			e.stoppedAt(addr, "up", "%s; %s, stopped at plan", p.summary(), why)
			e.stopAtPlan()
			return
		}
		approval = source
		if waited > 0 {
			// Waiting for the answer does not count toward the timeout.
			deadline, _ := ctx.Deadline()
			var more context.CancelFunc
			ctx, more = context.WithDeadline(parent, deadline.Add(waited))
			defer more()
		}
	}
	leave()
	inst.approval = approval
	e.begin("unit", addr, "up", "", "up: started")
	if !p.run {
		// Only old attempts are left to destroy; the approval covered them.
		if err := e.tearDown(ctx, addr, rec, etag); err != nil {
			failed(err)
			return
		}
		e.finish(inst, success, true, rec.Outputs, hiddenMarks(rec.Hidden[state.PartOutputs]))
		e.ended(addr, "up", success, "up: done")
		return
	}
	reason := "changed"
	switch {
	case rec != nil && rec.Pending != nil:
		reason = "interrupted"
	case p.reason == "forced":
		reason = "forced"
	}

	next := &state.Record{}
	if rec != nil {
		*next = *rec
	} else {
		next.ID = e.recordID(inst)
		next.StateKey = addr + "." + next.ID
	}
	attempt := &state.Attempt{Op: "up", Run: e.runID, Holder: e.holder, Approval: approval, Digest: p.digest,
		Destroy: destroy, Needs: e.needs(inst), Inputs: r.inputs(), Source: r.source(inst), Hidden: r.hidden(destroy)}
	if r.sensitive() {
		// What the program writes may hold what it was given.
		attempt.Hidden = withHidden(attempt.Hidden, map[string][]string{state.PartRawOutput: {""}}, state.PartRawOutput)
	}
	if prev := next.Pending; prev != nil {
		if sameTarget(prev.Destroy, destroy) {
			// What an interrupted attempt parsed stays until this one parses
			// its own, so ids of what it made are not lost if this one stops
			// too.
			attempt.Outputs, attempt.RawOutput = prev.Outputs, prev.RawOutput
			attempt.Hidden = withHidden(attempt.Hidden, prev.Hidden, state.PartOutputs)
		} else {
			// An attempt with another destroy contract may have made something
			// elsewhere; it is kept to be destroyed after this one succeeds.
			next.Abandoned = append(next.Abandoned, prev)
		}
	}
	next.Pending = attempt
	if r.service != nil {
		// Before it starts, so a last write that fails still names the
		// service and the daemon that keeps it.
		next.Kind, next.Host, next.Hostname, next.Checkout = r.kind(), e.host, hostname(), e.p.Dir
	}
	if data, err := e.store.Encode(next); err != nil || len(data)+plugin.MaxOutputs > MaxRecord {
		if err != nil {
			failed(err)
			return
		}
		failed(fmt.Errorf("the record has no room for outputs of %d bytes", plugin.MaxOutputs))
		return
	}
	release, err := e.holdFrames(ctx, inst)
	if err != nil {
		failed(err)
		return
	}
	failpoint.Hit("up-before-pending")
	etag, err = e.store.Put(addr, next, etag)
	release()
	if err != nil {
		failed(err)
		return
	}
	if err := e.upstreamStays(inst); err != nil {
		// Nothing ran, so the record goes back to what it was.
		var undo error
		if rec == nil {
			undo = e.store.Delete(addr, etag)
		} else {
			_, undo = e.store.Put(addr, rec, etag)
		}
		if undo != nil {
			e.warn(addr, "the up mark stays in the record: %v", undo)
		}
		failed(err)
		return
	}
	failpoint.Hit("up-before-program")
	// up of a plugin gets the digest of its own plan, to apply what it
	// planned or refuse.
	keep := func(res *plugin.Result, marks map[string]any) error {
		if res.OutputErr == nil && !parsed(res.Outputs) {
			// An attempt that gave no outputs leaves those it carries.
			return nil
		}
		next.Pending.Outputs, next.Pending.RawOutput = res.Outputs, ""
		if res.OutputErr != nil {
			next.Pending.RawOutput = string(res.RawOutput)
		}
		if len(expr.JSON(next.Pending.Outputs))+len(expr.JSON(next.Pending.RawOutput)) > plugin.MaxOutputs {
			// pending leaves room for the outputs of the next attempt:
			// outputs too large to keep with the raw output, which holds
			// what the program wrote, are not kept.
			next.Pending.Outputs, marks = nil, nil
		}
		next.Pending.Hidden = withHidden(next.Pending.Hidden, map[string][]string{state.PartOutputs: slices.Sorted(maps.Keys(marks))}, state.PartOutputs)
		tag, err := e.store.Put(addr, next, etag)
		var keyErr *state.KeyError
		if errors.As(err, &keyErr) {
			// An output that the program marked sensitive needs the data key,
			// which the stack cannot have: it is not kept, and the others are,
			// so the next attempt finds what this one made.
			for k := range marks {
				delete(next.Pending.Outputs, k)
			}
			next.Pending.Hidden, next.Pending.RawOutput = withHidden(next.Pending.Hidden, nil, state.PartOutputs), ""
			if tag, err = e.store.Put(addr, next, etag); err == nil {
				err = fmt.Errorf("the program gave sensitive outputs (%s), which were not kept: %w", strings.Join(slices.Sorted(maps.Keys(marks)), ", "), keyErr)
			}
		}
		if tag != "" {
			etag = tag
		}
		return err
	}
	res, err := e.attempts(ctx, inst, r, next, reason, cmp.Or(p.pluginDigest, p.digest), func(res *plugin.Result) error {
		return keep(res, e.outputMarks(inst, r, res, true))
	})
	failpoint.Hit("up-after-program")
	if err != nil {
		e.endAttempt(addr, next, etag, parent)
		failed(err)
		return
	}
	// What the program made is kept in pending first, so a last write
	// that fails still leaves its ids for the next attempt.
	outMarks := e.outputMarks(inst, r, res, false)
	if err := keep(res, outMarks); err != nil {
		failed(err)
		return
	}
	done := &state.Record{ID: next.ID, StateKey: next.StateKey, Kind: r.kind(), Source: attempt.Source, Inputs: attempt.Inputs,
		Destroy: destroy, Needs: attempt.Needs, Outputs: res.Outputs, Digest: p.digest, Parts: p.parts, Run: e.runID, Stack: e.runStack(addr),
		Updated: time.Now().UTC().Format(time.RFC3339), Abandoned: next.Abandoned,
		Hidden: withHidden(attempt.Hidden, map[string][]string{state.PartOutputs: slices.Sorted(maps.Keys(outMarks))}, state.PartOutputs, state.PartRawOutput)}
	if r.service != nil {
		done.Host, done.Hostname, done.Checkout = e.host, hostname(), e.p.Dir
	}
	err = failpoint.Fail("up-before-put")
	if err == nil {
		etag, err = e.store.Put(addr, done, etag)
	}
	if err != nil {
		failed(e.errored(addr, done, err))
		return
	}
	if kept := e.erroredPath(addr); fileExists(kept) {
		// A record kept after a write that failed is older than this one.
		_ = os.Remove(kept)
		e.warn(addr, "removed %s, which this up replaces", kept)
	}
	msg := "up: done"
	if !res.Changed {
		msg = "up: done, nothing changed"
	}
	if err := e.tearDown(ctx, addr, done, etag); err != nil {
		// The program did its up; an older attempt that it could not tear
		// destroy ends the operation.
		e.say("unit", addr, "%s", msg)
		failed(err)
		return
	}
	e.finish(inst, success, res.Changed, res.Outputs, outMarks)
	e.ended(addr, "up", success, "%s", msg)
	if _, missing, _, _ := files(inst.dir, nil, inst.def.Generates); len(missing) > 0 {
		e.warn(addr, "generates still missing after up: %s", strings.Join(missing, ", "))
	}
}

// tearDown runs destroy for each abandoned attempt of rec once up succeeded,
// under the same lock, and drops each one whose destroy succeeded; one that
// fails stays in the record, and the unit fails. An attempt with the
// contract of the record is dropped without destroy, since what it made now
// belongs to the record.
func (e *engine) tearDown(ctx context.Context, addr string, rec *state.Record, etag string) error {
	for len(rec.Abandoned) > 0 {
		a := rec.Abandoned[0]
		if sameTarget(a.Destroy, rec.Destroy) {
			rec.Abandoned = rec.Abandoned[1:]
			var err error
			if etag, err = e.store.Put(addr, rec, etag); err != nil {
				return err
			}
			e.say("unit", addr, "the attempt of run %s has the contract of the record now; dropped without destroy", a.Run)
			continue
		}
		if names := e.passDiffers(a.Destroy); len(names) > 0 {
			return fmt.Errorf("the abandoned attempt of run %s needs %s as it recorded them; run up with those values, or destroy --force", a.Run, strings.Join(names, ", "))
		}
		if err := e.runDestroy(ctx, addr, rec.StateKey, a); err != nil {
			return fmt.Errorf("destroying the attempt of run %s: %w", a.Run, err)
		}
		rec.Abandoned = rec.Abandoned[1:]
		var err error
		if etag, err = e.store.Put(addr, rec, etag); err != nil {
			return err
		}
		e.say("unit", addr, "destroyed the attempt of run %s", a.Run)
	}
	return nil
}

// sameTarget reports whether two destroy contracts destroy the same thing:
// the same program, directory, env, and pass values. Timeout and stop do
// not change that.
func sameTarget(a, b *state.Destroy) bool {
	if a == nil || b == nil {
		return a == b
	}
	return same([]any{a.Run, a.Shell, a.Dir, a.Plugin, a.Env, a.EnvFiles, a.Pass, destroyIdentities(a), a.DirSource, a.PluginSource, a.Binaries},
		[]any{b.Run, b.Shell, b.Dir, b.Plugin, b.Env, b.EnvFiles, b.Pass, destroyIdentities(b), b.DirSource, b.PluginSource, b.Binaries})
}

// attempts runs the program as often as retry allows: while an attempt
// fails, or, with until, while until is false. Each attempt that fails is
// kept in the pending record before the next.
func (e *engine) attempts(ctx context.Context, inst *instance, r *resolved, rec *state.Record, reason, digest string,
	keep func(*plugin.Result) error) (*plugin.Result, error) {
	retry := inst.def.Retry
	if r.service != nil {
		// A service restarts by restart:; its start is not repeated.
		retry = nil
	}
	n, delay, backoff := 1, time.Duration(0), 1.0
	if retry != nil {
		n = max(1, retry.Attempts)
		if retry.Delay != "" {
			d, err := time.ParseDuration(retry.Delay)
			if err != nil {
				return nil, fmt.Errorf("retry.delay: %w", err)
			}
			delay = d
		}
		if retry.Backoff > 0 {
			backoff = retry.Backoff
		}
	}
	for i := 1; ; i++ {
		if retry != nil {
			inst.attempt = i
		}
		res, err := e.exec(ctx, inst, r, rec, reason, digest)
		if err != nil {
			return nil, err
		}
		ferr := outcomeErr(res)
		done := ferr == nil
		if retry != nil && retry.Until != nil {
			s := e.scope(inst)
			s.Vars["outputs"] = res.Outputs
			ok, err := expr.EvalCondition(retry.Until, s)
			if err != nil {
				return nil, fmt.Errorf("retry.until: %w", err)
			}
			done = ok
		}
		if done && ferr == nil {
			return res, nil
		}
		if err := keep(res); err != nil {
			return nil, err
		}
		if done || i >= n || ctx.Err() != nil {
			if ferr == nil {
				ferr = untilFalse(i)
			}
			return nil, ferr
		}
		e.emit(Event{Type: "unit", Level: "info", Address: inst.address, Attempt: i,
			Message: fmt.Sprintf("attempt %d of %d failed: %v; again in %s", i, n, ferr, delay)})
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(delay):
		}
		delay = time.Duration(float64(delay) * backoff)
		reason = "interrupted"
	}
}

// untilFalse is the failure of a result that succeeded while retry.until
// stayed false until the last attempt.
func untilFalse(attempts int) error {
	if attempts == 1 {
		return errors.New("retry.until is still false after 1 attempt")
	}
	return fmt.Errorf("retry.until is still false after %d attempts", attempts)
}

// outcomeErr says why a program's result is a failure, or nil.
func outcomeErr(res *plugin.Result) error {
	if err := exitErr(res, "the program"); err != nil {
		return err
	}
	return res.OutputErr
}

// exitErr says why what, a program that ended with res, failed: its timeout
// stopped it, it exited with a code other than 0, or the run stopped it,
// which leaves it unfinished whatever it exited with.
func exitErr(res *plugin.Result, what string) error {
	var t timedOut
	switch {
	case errors.As(res.Stopped, &t):
		return fmt.Errorf("%s %w", what, t)
	case res.ExitCode != 0:
		return fmt.Errorf("%s exited with %d", what, res.ExitCode)
	case res.Stopped != nil:
		return fmt.Errorf("%s exited with 0 after the run stopped it", what)
	}
	return nil
}

// timedOut is the cause of a context that a timeout of d ended.
type timedOut time.Duration

func (d timedOut) Error() string { return "timed out after " + time.Duration(d).String() }

// interruptedText is what a unit or a step that the interrupt of the run
// ended with err says.
func interruptedText(err error) string {
	if errors.Is(err, plugin.ErrNotStarted) {
		return "interrupted before its program started"
	}
	return "interrupted: " + err.Error()
}

// withTimeout is context.WithTimeout whose cause names the timeout.
func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, d, timedOut(d))
}

// exec runs the program of up for inst, the task of a unit that uses one,
// or the start of a service.
func (e *engine) exec(ctx context.Context, inst *instance, r *resolved, rec *state.Record, reason, digest string) (*plugin.Result, error) {
	if r.service != nil {
		return e.startService(ctx, inst, r, rec)
	}
	command := r.task != nil && r.task.target.Kind == model.TargetBuiltin && r.task.target.Task == "command"
	if r.task != nil && !command {
		return e.execTask(ctx, inst, r, rec, reason), nil
	}
	c := &plugin.Call{Command: r.cmd, Shell: r.shell, Base: inst.dir, Dir: r.dir, Env: r.env,
		Pass: slices.Sorted(maps.Keys(r.pass)), Stdin: r.stdin, Stop: r.stop, Task: "up", Reason: reason, Digest: digest,
		Unit: e.unitOf(inst, r, rec), Outputs: inst.def.Outputs, Sudo: r.sudo}
	if r.plugin != nil {
		outs := r.plugin.target.Package.Plugin.Outputs
		c.Inputs, c.PluginDir, c.Outputs, c.AnyOutputs = r.plugin.inputs, r.plugin.dir, outs.Declared, outs.Tool
	}
	ss := e.streams(c, r.tty, Event{Address: inst.address, Task: "up", Attempt: inst.attempt}, nil)
	defer ss.out.flush()
	defer ss.err.flush()
	res, err := e.execCall(ctx, c, Event{Address: inst.address, Task: "up"})
	ss.end()
	if err != nil {
		return nil, err
	}
	for _, w := range res.Warnings {
		e.warn(inst.address, "%s", w)
	}
	logRead(res, c.Outputs, e.outputMarks(inst, r, res, true), ss.out, ss.err)
	if command {
		// A unit that uses command has its outputs.
		res.Outputs = map[string]any{"stdout": res.Stdout, "stderr": res.Stderr, "exit_code": int64(res.ExitCode)}
	}
	return res, nil
}

// programState is $OPSTRUSS_STATE for up: the inputs and outputs of the
// last attempt that succeeded, the pending one with what it parsed, and the
// abandoned ones, as the program contract lists them.
func programState(rec *state.Record) map[string]any {
	s := map[string]any{"inputs": rec.Inputs, "outputs": rec.Outputs}
	if a := rec.Pending; a != nil {
		s["pending"] = map[string]any{"op": a.Op, "inputs": a.Inputs, "outputs": a.Outputs}
	}
	if len(rec.Abandoned) > 0 {
		var list []any
		for _, a := range rec.Abandoned {
			list = append(list, map[string]any{"op": a.Op, "inputs": a.Inputs, "outputs": a.Outputs})
		}
		s["abandoned"] = list
	}
	return s
}

func (e *engine) workdir(addr string) string {
	return filepath.Join(e.root, "work", filepath.FromSlash(addr))
}

// path is the PATH of the run, read once when it started.
func (e *engine) path() string {
	for _, kv := range e.opts.Environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			return v
		}
	}
	return ""
}

// upstreamStays checks, once inst carries its up mark, that each unit it
// needs and that had a record in this run still has one that no destroy
// holds. That destroy marks its unit before it looks for units that need it
// (see stillNeeded), so of the two runs one always sees the other.
func (e *engine) upstreamStays(inst *instance) error {
	for _, d := range inst.deps {
		e.mu.Lock()
		had := d.record != nil || e.sel.has(d)
		e.mu.Unlock()
		if !had {
			continue
		}
		rec, _, err := e.store.Get(d.address)
		switch {
		case err != nil:
			return err
		case rec == nil:
			return fmt.Errorf("%s, which it needs, was destroyed after this run read it; up again makes both", d.address)
		case rec.Pending != nil && rec.Pending.Op == "destroy":
			return fmt.Errorf("%s, which it needs, has an unfinished destroy of run %s; up again once that run ends", d.address, rec.Pending.Run)
		}
	}
	return nil
}

// needs are the addresses inst depends on, which destroy follows in reverse.
func (e *engine) needs(inst *instance) []string {
	var out []string
	for _, d := range inst.deps {
		out = append(out, d.address)
	}
	return out
}

// parsed reports whether a program gave any of its outputs.
func parsed(outputs map[string]any) bool {
	for _, v := range outputs {
		if v != nil {
			return true
		}
	}
	return false
}

// same reports whether a and b are the same as JSON, as records store them.
func same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func (e *engine) erroredPath(addr string) string {
	return filepath.Join(e.root, "errored", filepath.FromSlash(addr)+".json")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// errored keeps a record that the backend did not take in
// .opstruss/errored/, from where opstruss state push puts it back.
func (e *engine) errored(addr string, rec *state.Record, cause error) error {
	data, err := e.store.Encode(rec)
	if err == nil {
		p := e.erroredPath(addr)
		if err = os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
			err = os.WriteFile(p, data, 0o600)
		}
		if err == nil {
			return fmt.Errorf("writing the record: %w; it is kept in %s for opstruss state push", cause, p)
		}
	}
	return fmt.Errorf("writing the record: %w; keeping it failed too: %v", cause, err)
}
