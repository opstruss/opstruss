// Package engine runs a stack: the plan, up, and destroy of its units in
// graph order, each under the lock of its address, with what each unit did
// in its record.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opstruss/opstruss/internal/expr"
	"github.com/opstruss/opstruss/internal/model"
	"github.com/opstruss/opstruss/internal/plugin"
	"github.com/opstruss/opstruss/internal/proc"
	"github.com/opstruss/opstruss/internal/record"
	"github.com/opstruss/opstruss/internal/secret"
	"github.com/opstruss/opstruss/internal/sources"
	"github.com/opstruss/opstruss/internal/state"
)

// Options says what a run does.
type Options struct {
	Locked bool

	Dir    string            // the project directory
	Cwd    string            // where OpsTruss started, before -C: opstruss.cwd
	Stack  string            // empty chooses the only stack
	Inputs map[string]string // --input
	// Flags are inputs of a task as a command line writes them: a text,
	// the texts of a flag given more than once, or a boolean. Each task
	// that the call reaches reads them by the types of its own inputs,
	// over the inputs of the call.
	Flags     map[string]any
	LookupEnv func(string) (string, bool)
	Environ   []string // the operator's environment
	Units     []string // names or patterns; none means every unit
	Yes       bool     // approve the changes of this run
	Force     bool     // up: run the units named although unchanged; destroy: although pass values differ
	NoDeps    bool     // leave out the dependencies of up and the dependents of destroy
	Follow    bool     // logs: go on with what services and plugins write
	Limit     int      // runs: only that many of the newest; 0 reads all
	// Color says that the output of the run is shown in color, so its
	// programs may print color; without it they get NO_COLOR.
	Color bool

	ShowSensitive bool // outputs: give sensitive values as they are
	Emit          func(Event)
	// Approve asks whoever is at a terminal to approve one change, one
	// question at a time; without it, a change that needs approval stops
	// at plan. Ask asks for a required input that has no value.
	Approve func(context.Context, Question) (bool, error)
	Ask     func(context.Context, string, *model.Input) (string, error)
	Debug   bool // OPSTRUSS_LOG=debug: diagnostics of the engine as debug events
	// Terminal is the terminal that shows the run as it goes, when one does;
	// a program whose tty says so then gets a terminal of its own.
	Terminal *Terminal
	// Supervisor keeps the services of the stack; without one, a service
	// cannot start.
	Supervisor Supervisor
	// Daemon says that the run is in the daemon of its stack, which runs
	// the triggers of the tasks.
	Daemon bool
	// Install, in the daemon, installs the triggers of the tasks again from
	// the files, with the inputs of the run; an up calls it once its units
	// are done, and fails when the triggers could not be installed.
	Install func(inputs map[string]string) error
	// TriggerError, in the daemon, says why the last install of the
	// triggers failed, or "" once it succeeded.
	TriggerError func() string
	// Model is the project as a daemon read it when it installed its
	// triggers, for the runs they make; without it, the files are read.
	Model *model.Project
	// Event is what made the run; without it, the command line did.
	Event *TriggerEvent
	// Started hears the id of a run made by Fire once its record is there.
	Started func(run string)
	// RerunOf is the run that this one runs again, as runs rerun does.
	RerunOf string

	// report says that the caller reports what is wrong with the backend
	// of the stack, as doctor does, rather than stopping on it.
	report bool
	// stateOnly says that the caller only makes the state, which needs the
	// inputs that the backend reads: a required input without a value
	// fails only where it is read.
	stateOnly bool
	// migrating says that the caller opens the backends of the scope
	// itself, the one it leaves and the one it moves to, as state migrate
	// does, so the state is not opened.
	migrating bool
}

// Question is a change that waits for approval, or with Items, several
// that one answer approves together.
type Question struct {
	Op      string     `json:"op,omitempty"` // up, destroy, or task: what yes approves
	Address string     `json:"address,omitempty"`
	Task    string     `json:"task,omitempty"`
	Summary string     `json:"summary"`
	Items   []Question `json:"items,omitempty"`
}

// Terminal is the terminal that shows the run as it goes: a program with
// tty gets a terminal of its own, as big as Size says, and Draw shows the
// rows that the program may still change.
type Terminal struct {
	Size func() (cols, rows int)
	Draw func(Rows)
}

// Rows are the rows that one program may still change, none once it ended.
type Rows struct {
	Address, Task, Step string
	Time                time.Time
	Rows                []string
}

// Event is one thing that happened in a run; the last one, of type run,
// carries the outcome, the exit code, and the outputs of a task.
type Event = record.Event

// Result is how a run ended.
type Result struct {
	Run      string
	ExitCode int // 0 success, 1 failure, 2 stopped at plan for approval
	Outcome  string
	Outputs  map[string]any    // of a task, as written gives them
	Record   *record.Record    // as the run finished it, also when its directory went
	Inputs   map[string]string // --input of the run, which a rerun takes from the run it runs again
	// Followers are the runs that this one makes through after:, which the
	// process that ran it runs next.
	Followers []*Follower
}

// Outcomes of units, tasks, and steps.
const (
	success   = "success"
	failure   = "failure"
	skipped   = "skipped"
	cancelled = "cancelled"
)

// MaxDepth is how deep runs nest, through opstruss in a program of a run.
const MaxDepth = 3

// DefaultParallel is how many units run at once without OPSTRUSS_PARALLEL.
const DefaultParallel = 10

// DefaultTimeout bounds a unit's turn, from waiting for its lock to the end
// of its program.
const DefaultTimeout = 6 * time.Hour

type engine struct {
	calls atomic.Int64 // the calls of task: that steps made, which number their events

	// unitsHint is the note of an up without units that the daemon gives
	// once it installed the triggers that it names.
	unitsHint string

	releaseSources func()

	ctx      context.Context // the run's, for the programs of secrets, which an expression starts without one of its own
	opts     Options
	p        *model.Project
	inputs   map[string]any
	locals   map[string]any
	store    *state.Store
	snap     *state.Snapshot // the records of the scopes as the plan of the pass read them
	backends *backends       // where the scopes of the run keep their state, shared with its global scope
	// originErr is why the backend of the scope does not match what this
	// checkout last kept it in, for doctor, which reports it.
	originErr error
	root      string // the project's .opstruss
	runID     string
	parents   []string
	host      string
	holder    state.Holder
	started   time.Time
	run       *plugin.Run
	sudo      sudoSession
	parallel  int
	sel       *selection
	pass      pass
	passMu    sync.Mutex
	read      map[string]string // digests of the exact plans read in this run, by address; empty when not exact
	answers   map[string]string // digests of the plans of the pass approved at the terminal before its turns, by address; empty for a no
	rec       *record.Run
	touched   map[string]*record.Unit
	ran       map[string]*record.Task // the tasks of the project that ran inside the run, through task:, needs, or a unit

	rootTask string
	needed   map[string]*taskOnce // tasks of needs, which run once per run
	event    map[string]any       // event: what made the run
	trigger  bool                 // reads the expressions of a trigger, which outside a run read secrets from sops and env
	outcome  string               // how the run ended, once it closed
	outputs  map[string]any       // and what it gave, as shown

	insts  []*instance            // in graph order
	byUnit map[string][]*instance // by the path of the unit
	top    *frame                 // the project, where its units are
	// global, in a run of a stack whose project declares global units or
	// tasks, answers for their scope; see openGlobal.
	global *engine
	frames map[string]*frameSet // instances of components, by the path of the unit that uses each

	moveFrom   map[string]*state.Record // the record a target of moved: starts from
	moveFailed map[string]error         // targets whose move cannot happen
	moving     map[string]bool          // addresses that moved: moves away from
	pairs      []movePair               // the records that moved: moves, in order
	have       map[string]bool          // the addresses with records, as the moves of the pass leave them
	collect    bool                     // the pass previews the moves of the instances of components it finds
	stale      []string                 // records of instances of components that the pass did not find
	atPlan     map[string]*state.Record // records that the plan saw and the pass does not destroy
	// movesMu guards the moves while the preview of a pass finds the
	// instances of components, as other units are planned.
	movesMu sync.Mutex

	mu          sync.Mutex
	exit        int
	asks        askOrder          // the questions at the terminal, one at a time
	rerun       *replay           // what runs rerun gives again, or nil while nothing
	keepsReplay bool              // runs rerun can run this run again
	inPass      bool              // a pass is expanding and planning units
	kv          *kvMemory         // what kv() reads in this pass
	kvLocals    bool              // a local reads kv()
	hashes      map[string]string // of plugin directories, read once a run

	redact     *secret.Redactor // hides the sensitive values the run knows in what it writes out
	shortPass  map[string]bool  // the variables passed whose value is too short to hide, warned of; under mu
	inputMarks map[string]any   // the sensitive inputs of the project
	localMarks map[string]any   // the locals that read them, or a secret
	tooShort   []string         // sensitive values too short to hide, by name, for a warning once the run starts

	secrets   map[string]any // secrets.<name>, each resolved when an expression of the run first reads it
	sopsMu    sync.Mutex
	sopsFiles map[string]any // the sops files of secrets, by path, each decrypted once a run

	keyOnce sync.Once
	key     []byte // the data key of the stack, once a value needed it
	keyErr  error
	writes  bool              // the run writes state, so it wraps the data key again for encryption_keys
	newIDs  map[string]string // the ids of records that up makes, by address

	release   func()         // ends the context that control made, once the run closed
	cancelReq *record.Cancel // the first request to cancel the run; under mu
	killReq   bool           // a request with force came; under mu
}

// open reads the project and the state of its stack, and starts the
// record of a run of command, or of the task with that name.
//
// The run's context, e.ctx, also ends on a request in its cancel.jsonl, so
// callers go on with it, not with ctx.
func open(ctx context.Context, opts Options, command, task string) (*engine, error) {
	e, err := loadContext(ctx, opts)
	if err != nil {
		return nil, err
	}
	if e.p.Undeclared && !slices.Contains(undeclaredReaches, command) {
		e.releaseSources()
		return nil, undeclaredError(e.p)
	}
	e.ctx = ctx
	if err := e.start(command, task, nil, nil); err != nil {
		e.releaseSources()
		return nil, err
	}
	return e, nil
}

// load reads the project and opens the state of its stack, for a run or
// for a command that only reads.
func load(opts Options) (*engine, error) { return loadContext(context.Background(), opts) }

func loadContext(ctx context.Context, opts Options) (*engine, error) {
	p := opts.Model
	if p != nil {
		session, err := p.Sources.Acquire(ctx)
		if err != nil {
			return nil, err
		}
		copy := *p
		copy.Sources = session
		p = &copy
	}
	if p == nil {
		var err error
		if p, err = model.LoadWith(ctx, opts.Dir, opts.Stack, sources.Options{Locked: opts.Locked}); err != nil {
			return nil, err
		}
	}
	releaseSources := p.Sources.Retain()
	p.Close()
	bs := &backends{}
	loaded := false
	defer func() {
		if !loaded {
			bs.close()
			releaseSources()
		}
	}()
	// A sensitive input is known before it is checked, so the error of the
	// check hides it.
	red := secret.NewRedactor()
	var short []string
	given := opts.Inputs
	if p.Global && opts.Event != nil && opts.Event.Trigger == "after" {
		// A global task after a run of a stack takes the --input of that
		// run that its scope has.
		given = map[string]string{}
		for k, v := range opts.Inputs {
			if p.Inputs[k] != nil {
				given[k] = v
			}
		}
		opts.Inputs = given
	}
	known := func(name string, v any) {
		if red.Add(v) {
			short = append(short, "input "+name)
		}
	}
	var values map[string]model.InputValue
	var missing []string
	var err error
	if opts.stateOnly {
		values, missing, err = p.ResolveSomeInputs(given, opts.LookupEnv, known)
	} else {
		values, err = p.ResolveInputs(given, opts.LookupEnv, known)
	}
	if err != nil {
		return nil, red.Err(err)
	}
	inputs, inputMarks := map[string]any{}, map[string]any{}
	for k, v := range values {
		inputs[k] = v.Value
		if p.Inputs[k].Sensitive {
			red.Add(v.Value)
			inputMarks[k] = true
		}
	}
	for _, k := range missing {
		inputs[k] = expr.Later(func() (any, error) { return nil, fmt.Errorf("input %s: required", k) })
	}
	e := &engine{releaseSources: func() { bs.close(); releaseSources() }, backends: bs, opts: opts, p: p, inputs: inputs, root: filepath.Join(p.Dir, ".opstruss"),
		redact: red, inputMarks: inputMarks, tooShort: short,
		started: time.Now().UTC(), parallel: DefaultParallel, byUnit: map[string][]*instance{},
		read: map[string]string{}, needed: map[string]*taskOnce{},
		touched: map[string]*record.Unit{}, ran: map[string]*record.Task{}, hashes: map[string]string{}, frames: map[string]*frameSet{},
		sopsFiles: map[string]any{}}
	e.event = eventOf(opts.Event, e.started)
	e.secrets = e.secretValues()
	e.localMarks = p.LocalMarks(e.projectMarks(inputMarks), nil)
	if e.locals, err = e.evalLocals(nil); err != nil {
		return nil, red.Err(err)
	}
	e.top = &frame{in: p, address: p.StackName}
	for _, v := range p.Locals {
		if use, err := expr.AnalyzeValue(v); err == nil && slices.Contains(use.Funcs, "kv") {
			e.kvLocals = true
		}
	}
	if s, ok := opts.LookupEnv("OPSTRUSS_PARALLEL"); ok {
		if e.parallel, err = strconv.Atoi(s); err != nil || e.parallel < 1 {
			return nil, fmt.Errorf("OPSTRUSS_PARALLEL is %q, not a number above 0", s)
		}
	}
	// A run started by a program of another run is nested in it.
	if run, ok := opts.LookupEnv("OPSTRUSS_RUN"); ok && run != "" {
		if s, _ := opts.LookupEnv("OPSTRUSS_RUN_PARENTS"); s != "" {
			e.parents = strings.Split(s, ",")
		}
		e.parents = append(e.parents, run)
		if len(e.parents) > MaxDepth {
			return nil, fmt.Errorf("runs nest at most %d deep, through %s", MaxDepth, strings.Join(e.parents, ", "))
		}
	}
	if e.host, err = state.HostID(); err != nil {
		return nil, err
	}
	if opts.migrating {
		loaded = true
		return e, nil
	}
	if e.store, err = e.openStore(p); err != nil {
		return nil, err
	}
	if opts.Supervisor != nil && !p.Global {
		if err := opts.Supervisor.CheckBackend(backendID(e.store.Backend)); err != nil {
			return nil, err
		}
	}
	if !p.Global && !p.Undeclared && p.HasGlobal() {
		if e.global, err = e.openGlobal(ctx); err != nil {
			return nil, err
		}
		e.store.Global = e.global.store
		own := e.releaseSources
		e.releaseSources = func() { own(); e.global.releaseSources() }
	}
	loaded = true
	return e, nil
}

// start begins a run: the record of the run, the holder of its locks, and
// its directory of temporary files. with are the inputs that its caller
// gave the task, and tr the trigger whose event made it, which runs rerun
// gives again.
func (e *engine) start(command, task string, with map[string]any, tr *Trigger) error {
	p, opts := e.p, e.opts
	rec := &record.Record{Project: p.Name, Stack: p.StackName, Command: command, Task: task, Args: opts.Units,
		Trigger: e.event["trigger"].(string), Host: e.host, PID: os.Getpid(), Started: record.Stamp(e.started),
		NoDeps: opts.NoDeps, RerunOf: opts.RerunOf}
	var rp *replay
	rec.Replay, rp = e.replayOf(command, with, tr)
	if ev := opts.Event; ev != nil && ev.Simulated {
		// The event is the caller's; the run comes from the command line.
		rec.Trigger, rec.Simulated = "cli", ev.Trigger
	}
	if len(e.parents) > 0 {
		rec.Parent = e.parents[len(e.parents)-1]
	}
	rec.Hostname, rec.User = hostname(), username()
	created, err := record.Create(e.root, state.NewRunID, rec, e.sink())
	if err != nil {
		return err
	}
	// A plugin backend may write its stderr into the run at any time.
	e.mu.Lock()
	e.rec = created
	e.mu.Unlock()
	e.runID = e.rec.ID()
	e.control()
	e.emit(Event{Type: "run", Level: "info", Task: rec.Task, Status: record.Running, Message: "started"})
	for _, w := range p.Warnings {
		e.emit(Event{Type: "diagnostic", Level: "warn", Message: w.String()})
	}
	// A run that ended without its record is marked before this one plans,
	// or at its end once the programs it left end too.
	e.prune()
	// The run is in its record now, which is what a webhook answers after;
	// the rest of the start comes after that answer.
	if opts.Started != nil {
		opts.Started(e.runID)
	}
	if opts.RerunOf != "" {
		e.say("diagnostic", "", "rerun of run %s", opts.RerunOf)
	}
	e.rerun, e.keepsReplay = rp, rec.Replay != nil
	if rp != nil {
		e.keepReplay(rp)
	}
	for _, name := range e.tooShort {
		e.warnShort(name)
	}
	e.cleanTemp()
	e.holder = state.NewHolder(e.runID, e.host)
	run := &plugin.Run{SourceFiles: e.p.Sources.Files, RetainSources: e.p.Sources.Retain, PluginBins: e.p.PluginBinaries(), Project: p.Name, Stack: p.StackName, ID: e.runID, Parents: e.parents,
		Temp: e.tempOf(e.runID), Artifacts: filepath.Join(e.root, "runs", p.StackName, e.runID, "artifacts"), Environ: opts.Environ,
		Color: opts.Color, Passed: e.passed}
	if err := run.Open(); err != nil {
		e.abort(err)
		return err
	}
	e.run = run
	if e.global != nil {
		e.global.share(e)
	}
	return nil
}

// prune marks the runs of the stack that ended without their record, and
// says so, and drops the oldest runs beyond what the stack keeps.
func (e *engine) prune() {
	marked, err := record.Prune(e.root, e.p.StackName)
	for _, r := range marked {
		if r.Reason == "interrupted" {
			e.warn("", "run %s ended without finishing its record; it is marked cancelled, as interrupted", r.Run)
		} else {
			e.warn("", "run %s ended without writing its record; it is marked %s, as its last event says", r.Run, r.Outcome)
		}
	}
	if err != nil {
		e.warn("", "%v", err)
	}
}

// abort ends a run whose start failed after its record was made: failed,
// with err among its events. The caller reports err itself, so the events
// go to the record alone.
func (e *engine) abort(err error) {
	e.opts.Emit = nil
	e.fail("", err)
	e.close(failure, nil, nil)
}

// sink hands events to the caller; debug events only with OPSTRUSS_LOG=debug.
func (e *engine) sink() func(Event) {
	return func(ev Event) {
		if e.opts.Emit != nil && (ev.Level != "debug" || e.opts.Debug) {
			e.opts.Emit(ev)
		}
	}
}

// debug reports a diagnostic of the engine, which the caller sees only
// with OPSTRUSS_LOG=debug.
func (e *engine) debug(addr, format string, args ...any) {
	if e.opts.Debug {
		e.emit(Event{Type: "diagnostic", Level: "debug", Address: addr, Message: fmt.Sprintf(format, args...)})
	}
}

// close ends the run: its record, then the runs that a crash left running
// marked and old runs dropped, then the last event, of type run, whose
// exit code says whether the record was written; the run's temporary
// files go first. The outputs, of the task of the run, are written out
// as written gives them.
func (e *engine) close(outcome string, outputs, marks map[string]any) {
	if e.run != nil {
		e.endSudo()
		if err := e.run.Close(); err != nil {
			e.warn("", "removing the run's temporary files: %v", err)
		}
	}
	if outputs != nil {
		outputs = e.written(outputs, marks, taskTypes(e.p.Tasks[e.rootTask]))
	}
	e.mu.Lock()
	touched, ran, code := e.touched, e.ran, e.exit
	e.mu.Unlock()
	// A run that a signal or a request stopped ends cancelled, also when
	// what it stopped leaves its exit code 0, as units that ended
	// cancelled do; one that ended before anything stopped keeps its
	// outcome.
	reason, stopCode := e.cancelledBy()
	if reason != "" && (outcome != success || stopped(touched, ran)) {
		outcome, code = cancelled, stopCode
	}
	e.outcome, e.outputs = outcome, outputs
	err := e.rec.Finish(func(r *record.Record) {
		exit := code
		r.Outcome, r.ExitCode, r.Outputs = outcome, &exit, outputs
		if outcome == cancelled && reason != "" {
			r.Reason = reason
		}
		if len(touched) > 0 {
			r.Units = touched
		}
		if len(ran) > 0 {
			r.Tasks = ran
		}
	})
	if err != nil {
		// What the run did stands, and is not done again; only its record
		// is missing, until the next run marks it from its events.
		e.emit(Event{Type: "diagnostic", Level: "error",
			Message: fmt.Sprintf("the record of run %s was not written: %v; the next run of the stack marks it from its events", e.runID, err)})
		if code == 0 || code == 2 {
			code = 1
		}
	} else {
		e.prune()
	}
	e.mu.Lock()
	e.exit = code
	e.mu.Unlock()
	e.emit(Event{Type: "run", Level: "info", Task: e.rec.Task(), Message: outcome, Status: record.Finished, Outcome: outcome,
		ExitCode: &code, Outputs: outputs})
	e.rec.Close()
	if e.release != nil {
		e.release()
	}
}

// cleanTemp removes the temporary directories of runs that no longer run
// and whose programs are all gone: a crash leaves them behind.
func (e *engine) cleanTemp() {
	ents, err := os.ReadDir(filepath.Join(e.root, "tmp"))
	if err != nil {
		return
	}
	for _, ent := range ents {
		run := ent.Name()
		// A run makes its record before its temporary directory, so a run
		// that is starting is alive by its record before its programs hold
		// the directory's lock.
		if run == e.runID || record.Alive(e.root, run) {
			continue
		}
		// A run that just finished removed its directory itself; only one
		// that a crash left needs the processes looked through.
		if _, err := os.Stat(e.tempOf(run)); err != nil {
			continue
		}
		ps, held, err := plugin.Marker(run, e.tempOf(run)).Alive()
		if err == nil && len(ps) == 0 && !held {
			_ = os.RemoveAll(e.tempOf(run))
		}
	}
}

// resetUnits forgets the instances of the units and components that the
// last pass found, for a pass that finds them again.
func (e *engine) resetUnits() {
	e.mu.Lock()
	e.insts, e.byUnit, e.frames = nil, map[string][]*instance{}, map[string]*frameSet{}
	e.mu.Unlock()
}

// ranTask notes that the task name of the project ran inside the run, for
// its record; calls of it end as one outcome, as those of for_each do.
func (e *engine) ranTask(name, outcome string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.ran[name]; t == nil || rank[outcome] > rank[t.Outcome] {
		e.ran[name] = &record.Task{Outcome: outcome}
	}
}

// touch notes what the run did to a unit, for its record.
func (e *engine) touch(addr string, u *record.Unit) {
	e.mu.Lock()
	e.touched[addr] = u
	e.mu.Unlock()
}

func (e *engine) tempOf(run string) string { return filepath.Join(e.root, "tmp", run) }

// emit writes an event out as the run writes out what it says: every
// sensitive value the run knows hidden, and the shapes of well-known
// credentials (secret.Redactor.Log).
func (e *engine) emit(ev Event) {
	ev.Message = e.redact.Log(ev.Message)
	if ev.Outputs != nil {
		ev.Outputs = e.redact.LogValue(ev.Outputs).(map[string]any)
	}
	if ev.Plan != nil {
		ev.Plan = e.redact.LogValue(ev.Plan).(map[string]any)
	}
	e.send(ev)
}

// send writes out an event whose values are hidden already: the one place
// where what the run says leaves it.
func (e *engine) send(ev Event) {
	if e.rec != nil {
		e.rec.Emit(ev)
	}
}

// warnShort warns that a sensitive value is too short to hide.
func (e *engine) warnShort(name string) {
	e.warn("", "%s is shorter than %d characters, so the output does not hide it", name, secret.MinLen)
}

// known makes v, a sensitive value the run was given, hidden in what the
// run writes out, with a warning when it is too short for that.
func (e *engine) known(name string, v any) {
	if e.redact.Add(v) {
		e.warnShort(name)
	}
}

// passed makes the value of a variable that pass: lets through to a
// program hidden in what the run writes out, as a secret, when its name
// says that it is one (secret.HiddenName); a value too short to hide is
// warned of once.
func (e *engine) passed(name, value string) {
	if !secret.HiddenName(name) || !e.redact.Add(value) {
		return
	}
	e.mu.Lock()
	warned := e.shortPass[name]
	if e.shortPass == nil {
		e.shortPass = map[string]bool{}
	}
	e.shortPass[name] = true
	e.mu.Unlock()
	if !warned {
		e.warnShort("variable " + name)
	}
}

// hide makes the parts of v that marks marks hidden in what the run writes
// out, as values computed from sensitive ones.
func (e *engine) hide(v, marks any) {
	switch m := marks.(type) {
	case bool:
		if m {
			e.redact.AddDerived(v)
		}
	case map[string]any:
		vm, ok := v.(map[string]any)
		if !ok {
			e.redact.AddDerived(v)
			return
		}
		for k, sub := range m {
			e.hide(vm[k], sub)
		}
	case []any:
		vl, ok := v.([]any)
		if !ok || len(vl) != len(m) {
			e.redact.AddDerived(v)
			return
		}
		for i, sub := range m {
			e.hide(vl[i], sub)
		}
	}
}

// markContent marks the outputs that hold a sensitive value the run knows,
// and says which; marks may be nil, and the marks are returned.
func (e *engine) markContent(outputs, marks map[string]any, ev Event) map[string]any {
	for _, k := range slices.Sorted(maps.Keys(outputs)) {
		if marks[k] != nil || !e.redact.Contains(outputs[k]) {
			continue
		}
		if marks == nil {
			marks = map[string]any{}
		}
		marks[k] = true
		ev.Type, ev.Level, ev.Message = "diagnostic", "warn", fmt.Sprintf("output %s holds a sensitive value, so it is sensitive", k)
		e.emit(ev)
	}
	return marks
}

// shown is outputs as the run writes them out: the outputs that marks
// marks as secret.Mask, and the sensitive values the run knows hidden in
// the others.
func (e *engine) shown(outputs, marks map[string]any) map[string]any {
	if outputs == nil {
		return nil
	}
	out := make(map[string]any, len(outputs))
	for k, v := range outputs {
		if marks[k] != nil {
			out[k] = secret.Mask
			continue
		}
		out[k] = e.redact.Value(v)
	}
	return out
}

// written is outputs as a run writes them out, in its last event and its
// record: each as record.OutputOf gives it, with no value when marks marks
// it, and the sensitive values the run knows hidden in the others.
func (e *engine) written(outputs, marks map[string]any, types map[string]string) map[string]any {
	if outputs == nil {
		return nil
	}
	out := make(map[string]any, len(outputs))
	for k, o := range e.outputList(outputs, marks, types, false) {
		var v any
		if o.Value != nil {
			v = *o.Value
		}
		out[k] = record.OutputOf(v, o.Sensitive, o.Type)
	}
	return out
}

func (e *engine) say(typ, addr, format string, args ...any) {
	e.emit(Event{Type: typ, Level: "info", Address: addr, Message: fmt.Sprintf(format, args...)})
}

// sayTask reports on the task, or the step, that at names.
func (e *engine) sayTask(at Event, format string, args ...any) {
	at.Type, at.Level, at.Message = taskType(at.Step), "info", fmt.Sprintf(format, args...)
	e.emit(at)
}

func taskType(step string) string {
	if step != "" {
		return "step"
	}
	return "task"
}

// begin reports that a unit operation, a task, or a step starts. The event
// that ends it has the same address, task, and step, so a reader pairs
// the two and puts the lines of the program between them in one group.
func (e *engine) begin(typ, addr, task, step, message string) {
	e.emit(Event{Type: typ, Level: "info", Address: addr, Task: task, Step: step, Status: record.Running, Message: message})
}

// startTask reports that the task, or the step, that at names starts; its
// address is the unit that runs it, as the lines of its programs say.
func (e *engine) startTask(at Event) {
	at.Type, at.Level, at.Status, at.Message = taskType(at.Step), "info", record.Running, "started"
	e.emit(at)
}

// endTask reports how the task, or the step, that at names ended.
func (e *engine) endTask(at Event, outcome, format string, args ...any) {
	at.Type, at.Level, at.Status, at.Outcome, at.Message = taskType(at.Step), "info", record.Finished, outcome, fmt.Sprintf(format, args...)
	e.emit(at)
}

// ended reports how the operation op (plan, up, destroy) of the unit at addr
// ended, whether it started or not.
func (e *engine) ended(addr, op, outcome, format string, args ...any) {
	e.emit(Event{Type: "unit", Level: "info", Address: addr, Task: op, Status: record.Finished, Outcome: outcome,
		Message: fmt.Sprintf(format, args...)})
}

// stoppedAt reports that the operation op of the unit at addr waits for an
// approval that it did not get, which ends the operation as skipped.
func (e *engine) stoppedAt(addr, op, format string, args ...any) {
	e.emit(Event{Type: "approval", Level: "info", Address: addr, Task: op, Status: record.Finished, Outcome: skipped,
		Message: fmt.Sprintf(format, args...)})
}

func (e *engine) warn(addr, format string, args ...any) {
	e.emit(Event{Type: "diagnostic", Level: "warn", Address: addr, Message: fmt.Sprintf(format, args...)})
}

// fail reports err for addr and makes the run exit with 1.
func (e *engine) fail(addr string, err error) {
	e.failWith(Event{Type: "unit", Level: "error", Address: addr, Message: err.Error()})
}

// failOp is fail for the operation op of a unit, which err ends.
func (e *engine) failOp(addr, op string, err error) {
	e.failWith(Event{Type: "unit", Level: "error", Address: addr, Task: op, Status: record.Finished, Outcome: failure,
		Message: err.Error()})
}

func (e *engine) failWith(ev Event) {
	e.emit(ev)
	e.mu.Lock()
	e.exit = 1
	e.mu.Unlock()
}

// stopAtPlan makes the run exit with 2, unless something failed.
func (e *engine) stopAtPlan() {
	e.mu.Lock()
	if e.exit == 0 {
		e.exit = 2
	}
	e.mu.Unlock()
}

func (e *engine) result() *Result {
	rec := e.rec.Record()
	return &Result{Run: e.runID, ExitCode: e.exit, Outcome: e.outcome, Outputs: e.outputs, Record: rec, Followers: e.followers(rec)}
}

// username is the name of the user, read once.
var username = sync.OnceValue(func() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
})

// hostname is the name of this machine, read once.
var hostname = sync.OnceValue(func() string {
	h, _ := os.Hostname()
	return h
})

// facts are what opstruss.* holds for the units of this run.
func (e *engine) facts(inst *instance) map[string]any {
	f := map[string]any{"project": e.p.Name, "os": runtime.GOOS, "arch": runtime.GOARCH, "host": hostname(),
		"run": e.runID, "time": e.started}
	if inst != nil {
		f["dir"], f["address"] = inst.dir, inst.address
	}
	return f
}

// projectMarks are the marks of what the expressions in the files of the
// project read: its inputs that inputMarks marks, and every secret.
func (e *engine) projectMarks(inputMarks map[string]any) map[string]any {
	marks := map[string]any{"inputs": inputMarks}
	if len(e.secrets) > 0 {
		marks["secrets"] = true
	}
	return marks
}

// evalLocals evaluates the locals of the project, with kv() through kv; a
// sensitive one is hidden in what the run writes out once it is made.
func (e *engine) evalLocals(kv func(string) (any, error)) (map[string]any, error) {
	locals, err := e.p.EvalLocals(e.inputs, kv, e.secrets)
	if err != nil {
		return nil, err
	}
	for k := range e.localMarks {
		v := locals[k]
		if !expr.IsLater(v) {
			e.redact.AddDerived(v)
			continue
		}
		locals[k] = expr.Later(func() (any, error) {
			made, err := expr.Made(v)
			if err == nil {
				e.redact.AddDerived(made)
			}
			return made, err
		})
	}
	return locals, nil
}

// lineWriter turns the output of a program into log events, one per line,
// with what the run hides hidden; a line longer than secret.MaxLine goes in
// pieces.
type lineWriter struct {
	e      *engine
	at     Event // whose lines they are: the address, task, step, call, and attempt of each
	stream string
	lines  *secret.Lines
	held   *heldLogs // nil, or where the lines wait
	level  string    // of the lines; info when empty
}

func (w *lineWriter) Write(p []byte) (int, error) {
	if w.lines == nil {
		w.lines = secret.NewLines(w.e.redact.Stream(), func(text string) {
			ev := Event{Type: "log", Level: cmp.Or(w.level, "info"), Address: w.at.Address, Task: w.at.Task, Step: w.at.Step,
				Call: w.at.Call, Attempt: w.at.Attempt, Stream: w.stream, Message: text}
			if !w.held.hold(w.e, ev) {
				w.e.send(ev)
			}
		})
	}
	return w.lines.Write(p)
}

// maxHeldLogs bounds the lines that heldLogs holds back.
const maxHeldLogs = 4 << 20

// heldLogs holds the lines of a program back until what it found shows
// whether they are worth showing again; past maxHeldLogs they go out as
// they come.
type heldLogs struct {
	mu     sync.Mutex
	events []Event
	bytes  int
	off    bool
}

// hold keeps ev, or sends it with those held when the bound is passed; it
// reports whether ev is taken care of.
func (h *heldLogs) hold(e *engine, ev Event) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.off {
		return false
	}
	h.events, h.bytes = append(h.events, ev), h.bytes+len(ev.Message)
	if h.bytes > maxHeldLogs {
		for _, ev := range h.events {
			e.send(ev)
		}
		h.events, h.off = nil, true
	}
	return true
}

// release sends the lines held: as they are when shown, and otherwise at
// level debug, which the record keeps and OPSTRUSS_LOG=debug shows.
func (h *heldLogs) release(e *engine, shown bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ev := range h.events {
		if !shown {
			ev.Level = "debug"
		}
		e.send(ev)
	}
	h.events, h.off = nil, true
}

// holding reports whether h holds lines back now.
func (h *heldLogs) holding() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.off
}

func (w *lineWriter) flush() {
	if w.lines != nil {
		w.lines.Flush()
	}
}

// liveEvery is how often the rows that a program may still change are drawn
// at most.
const liveEvery = 100 * time.Millisecond

// screenWriter turns what a program writes to a terminal of its own into
// log events, one per row once the row is final, as lineWriter does for
// lines, and draws the rows that the program may still change on the
// terminal of the run: at most every liveEvery, and not while the lines of
// the program are held.
type screenWriter struct {
	e      *engine
	ev     Event // the address, task, and step of the program
	held   *heldLogs
	mu     sync.Mutex
	screen *secret.Screen
	drawn  time.Time   // when the rows were drawn last
	timer  *time.Timer // the draw that waits for liveEvery
	ended  bool
}

func (e *engine) newScreenWriter(ev Event, held *heldLogs, cols, rows int) *screenWriter {
	w := &screenWriter{e: e, ev: ev, held: held}
	w.screen = secret.NewScreen(e.redact.Stream(), cols, rows, func(text string) {
		ev := Event{Type: "log", Level: "info", Address: w.ev.Address, Task: w.ev.Task, Step: w.ev.Step, Call: w.ev.Call,
			Attempt: w.ev.Attempt, Stream: "stdout", Message: text}
		if !w.held.hold(w.e, ev) {
			w.e.send(ev)
		}
	})
	return w
}

func (w *screenWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = w.screen.Write(p)
	switch wait := liveEvery - time.Since(w.drawn); {
	case w.timer != nil:
	case wait <= 0:
		w.draw(w.screen.Rows())
	default:
		w.timer = time.AfterFunc(wait, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.timer = nil
			if !w.ended {
				w.draw(w.screen.Rows())
			}
		})
	}
	return len(p), nil
}

// draw shows rows as those that the program may still change, unless its
// lines are held.
func (w *screenWriter) draw(rows []string) {
	w.drawn = time.Now()
	if !w.held.holding() {
		w.e.opts.Terminal.Draw(Rows{Address: w.ev.Address, Task: w.ev.Task, Step: w.ev.Step, Time: w.drawn, Rows: rows})
	}
}

// flush takes the rows away from the terminal once the program ended, and
// sends those left as events.
func (w *screenWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.ended = true
	w.draw(nil)
	w.screen.Flush()
}

// lock takes the lock of addr, waiting while another run holds it; a lock
// that a run this one is nested in holds fails at once, since that run
// waits for this one.
func (e *engine) lock(ctx context.Context, addr string) (string, error) {
	return e.waitLock(ctx, addr, false)
}

// briefLock takes the lock of the record of an instance of a component,
// which every run holds only for a moment, also a run this one is nested
// in, so it waits for it too.
func (e *engine) briefLock(ctx context.Context, addr string) (string, error) {
	return e.waitLock(ctx, addr, true)
}

func (e *engine) waitLock(ctx context.Context, addr string, brief bool) (string, error) {
	var last string
	for delay := 20 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		token, err := e.store.Lock(addr, e.holder)
		var le *state.LockedError
		if !errors.As(err, &le) {
			return token, err
		}
		// The holder writes who it is just after it takes the lock.
		if h := le.Holder; h.Run != "" {
			for _, p := range e.parents {
				if p == h.Run && !brief {
					return "", fmt.Errorf("the lock is held by run %s, which this run is nested in", h.Run)
				}
			}
			if h.Run != last && h.Run != e.runID {
				e.say("unit", addr, "waiting for the lock held by %s", h)
				last = h.Run
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for the lock: %w", context.Cause(ctx))
		case <-time.After(delay):
		}
	}
}

// waitForPrograms waits while programs of the interrupted attempt a still
// live on this host, since the lock of a killed OpsTruss is free while its
// programs may still change the unit.
func (e *engine) waitForPrograms(ctx context.Context, addr string, a *state.Attempt) error {
	if a.Holder.Host != e.host {
		return nil
	}
	err := plugin.Marker(a.Run, e.tempOf(a.Run)).WaitGone(ctx, func(ps []proc.Process, held bool) {
		what := "programs"
		if len(ps) > 0 {
			what = fmt.Sprint(ps)
		}
		e.say("unit", addr, "waiting for %s of interrupted run %s", what, a.Run)
	})
	if errors.Is(err, proc.ErrList) {
		// Without the list nothing proves that those programs stopped.
		return fmt.Errorf("cannot wait for the programs of interrupted run %s: %w; a run waits for them before it runs or destroys the unit again, so run opstruss where it can list processes", a.Run, err)
	}
	return err
}
