package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/opstruss/opstruss/internal/daemon"
	"github.com/opstruss/opstruss/internal/model"
	"github.com/opstruss/opstruss/internal/sources"
	"github.com/opstruss/opstruss/internal/state"
	"github.com/spf13/cobra"
)

func (a *app) stateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "state",
		Short: "Read and repair the records of a stack",
		Long:  "Read and repair the state of a stack without touching its storage.",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(a.stateList(), a.statePull(), a.statePush(), a.stateRm(), a.stateMigrate())
	a.globalFlag(cmd, true)
	return cmd
}

// store opens the state of the project's stack in its backend. A plugin
// backend runs as the engine runs it, with the inputs and secrets that its
// with: reads; one that does not match what this checkout kept the stack in
// is only a warning, since these commands are what repairs it.
func (a *app) store() (*model.Project, *state.Store, func(), error) {
	dir, err := a.projectDir()
	if err != nil {
		return nil, nil, nil, err
	}
	stack, err := a.scope(dir, "", nil)
	if err != nil {
		return nil, nil, nil, err
	}
	p, err := model.LoadWith(context.Background(), dir, stack, sources.Options{Locked: a.locked})
	if err != nil {
		return nil, nil, nil, err
	}
	if b := p.Backend; b == nil || b.Local {
		s, err := state.Open(state.NewLocal(filepath.Join(dir, ".opstruss", "state")), p.StackName, p.Name)
		if err != nil {
			p.Close()
			return nil, nil, nil, err
		}
		return p, s, p.Close, nil
	}
	p.Close()
	req, err := a.request(nil)
	if err != nil {
		return nil, nil, nil, err
	}
	h, err := a.api().State(context.Background(), req)
	if err != nil {
		return nil, nil, nil, err
	}
	if h.Warning != nil {
		fmt.Fprintf(a.stderr, "warning: %s\n", h.Warning)
	}
	return h.Project, h.Store, h.Close, nil
}

// holder describes this command as the holder of a lock.
func (a *app) holder() (state.Holder, error) {
	host, err := state.HostID()
	if err != nil {
		return state.Holder{}, err
	}
	return state.NewHolder(state.NewRunID(), host), nil
}

type listEntry struct {
	Address   string           `json:"address"`
	ID        string           `json:"id"`
	Kind      string           `json:"kind,omitempty"`
	Orphan    bool             `json:"orphan,omitempty"`
	MovesTo   string           `json:"moves_to,omitempty"`
	Pending   string           `json:"pending,omitempty"`
	Abandoned int              `json:"abandoned,omitempty"`
	Tombstone *state.Tombstone `json:"tombstone,omitempty"`
}

func (e listEntry) status() string {
	var parts []string
	switch {
	case e.Tombstone != nil && e.Tombstone.Migrated != "":
		parts = append(parts, "migrated to "+e.Tombstone.Migrated)
	case e.Tombstone != nil && e.Tombstone.MovedTo != "":
		parts = append(parts, "moved to "+e.Tombstone.MovedTo)
	case e.Tombstone != nil:
		parts = append(parts, "forgotten")
	case e.MovesTo != "":
		parts = append(parts, "moves to "+e.MovesTo+" at the next up")
	case e.Orphan:
		parts = append(parts, "orphan: no longer in the files")
	}
	if e.Pending != "" {
		parts = append(parts, "pending "+e.Pending)
	}
	if e.Abandoned > 0 {
		parts = append(parts, fmt.Sprintf("%d abandoned", e.Abandoned))
	}
	if len(parts) == 0 {
		return "ok"
	}
	return strings.Join(parts, ", ")
}

func (a *app) stateList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the records and kv keys of the stack",
		Long:  "List the addresses that have a record: orphans, pending and abandoned attempts, and tombstones too; then the keys of kv.",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			p, s, done, err := a.store()
			if err != nil {
				return err
			}
			defer done()
			entries := []listEntry{}
			kv, err := s.List(func(addr string, r *state.Record) error {
				e := listEntry{Address: addr, ID: r.ID, Kind: r.Kind, Abandoned: len(r.Abandoned), Tombstone: r.Tombstone}
				if r.Pending != nil {
					e.Pending = r.Pending.Op
				}
				n := p.NodeAt(strings.TrimPrefix(addr, p.StackName+"/"))
				e.Orphan = r.Tombstone == nil && (n == nil || (n.Component() != nil) != (r.Kind == "component"))
				if to := movedTo(p.Moved, strings.TrimPrefix(addr, p.StackName+"/")); e.Orphan && to != "" {
					e.Orphan, e.MovesTo = false, p.StackName+"/"+to
				}
				entries = append(entries, e)
				return nil
			})
			if err != nil {
				return err
			}
			if a.json {
				return a.printJSON(map[string]any{"stack": p.StackName, "records": entries, "kv": kv})
			}
			for _, e := range entries {
				fmt.Fprintf(a.stdout, "%s\t%s\n", e.Address, e.status())
			}
			for _, k := range kv {
				fmt.Fprintf(a.stdout, "%s\t%s\n", k.Key, kvStatus(k, time.Now()))
			}
			return nil
		},
	}
}

// movedTo is where the entries of moved: take the record at addr, a unit
// or what is inside a component, in their order, so a chain ends at its
// last address; "" when none takes it.
func movedTo(moved []*model.Move, addr string) string {
	to := addr
	for _, m := range moved {
		if to == m.From {
			to = m.To
		} else if rest, ok := strings.CutPrefix(to, m.From+"/"); ok {
			to = m.To + "/" + rest
		}
	}
	if to == addr {
		return ""
	}
	return to
}

// kvStatus is the line of state list for a key of kv.
func kvStatus(k state.KVInfo, now time.Time) string {
	parts := []string{"kv"}
	if t := k.Tombstone; t != nil && t.Migrated != "" {
		return "kv, migrated to " + t.Migrated
	}
	if k.Sensitive {
		parts = append(parts, "sensitive")
	}
	if t, err := time.Parse(time.RFC3339Nano, k.Expires); err == nil {
		if t.After(now) {
			parts = append(parts, "expires "+k.Expires)
		} else {
			parts = append(parts, "expired")
		}
	}
	return strings.Join(parts, ", ")
}

func (a *app) statePull() *cobra.Command {
	return &cobra.Command{
		Use:   "pull <key>",
		Short: "Print one record or key as stored",
		Long:  "Print a key as stored, and its etag on stderr; key is an address without the stack, _meta, or _kv/<name>.",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			_, s, done, err := a.store()
			if err != nil {
				return err
			}
			defer done()
			key, _, _ := s.KeyOf(args[0])
			data, etag, err := s.Backend.Get(key)
			if errors.Is(err, state.ErrNotExist) {
				return fmt.Errorf("there is no %s in stack %s", args[0], s.Stack)
			}
			if err != nil {
				return err
			}
			if _, err := a.stdout.Write(data); err != nil {
				return err
			}
			fmt.Fprintf(a.stderr, "etag %s\n", etag)
			return nil
		},
	}
}

func (a *app) statePush() *cobra.Command {
	var ifMatch string
	var force bool
	cmd := &cobra.Command{
		Use:   "push <key>",
		Short: "Replace one record or key from stdin",
		Long:  "Replace a key with stdin, under its lock, when it still has the etag of the pull.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			if ifMatch == "" && !force {
				return errors.New("push needs --if-match <etag> from state pull, or --force, so a stale copy is refused")
			}
			_, s, done, err := a.store()
			if err != nil {
				return err
			}
			defer done()
			data, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			key, lock, address := s.KeyOf(args[0])
			switch args[0] {
			case "_meta":
				if _, err := state.DecodeMeta(data); err != nil {
					return err
				}
			default:
				if err := s.EnsureMeta(); err != nil {
					return err
				}
				if address != "" {
					r, err := state.DecodeRecord(data, address)
					if err != nil {
						return err
					}
					if r.Address != address {
						return fmt.Errorf("the record is for %s, not %s", r.Address, address)
					}
				}
			}
			h, err := a.holder()
			if err != nil {
				return err
			}
			token, err := s.Backend.Lock(lock, h)
			if err != nil {
				return err
			}
			defer func() {
				if uerr := s.Backend.Unlock(lock, token); err == nil {
					err = uerr
				}
			}()
			_, current, err := s.Backend.Get(key)
			switch {
			case errors.Is(err, state.ErrNotExist):
				if !force {
					return fmt.Errorf("there is no %s yet; creating it needs --force", args[0])
				}
			case err != nil:
				return err
			case !force && current != ifMatch:
				return fmt.Errorf("%s changed since the pull (etag %s, not %s); pull it again", args[0], current, ifMatch)
			}
			etag, err := s.Backend.Put(key, data, current)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stderr, "etag %s\n", etag)
			return nil
		},
	}
	cmd.Flags().StringVar(&ifMatch, "if-match", "", "the etag that state pull printed")
	cmd.Flags().BoolVar(&force, "force", false, "replace the key whatever it holds now")
	return cmd
}

func (a *app) stateRm() *cobra.Command {
	var tool, force bool
	var ifMatch string
	cmd := &cobra.Command{
		Use:   "rm <address|_kv/<name>>",
		Short: "Forget a record without destroying anything",
		Example: `  opstruss state rm web      # forget web; up makes it again
  opstruss state rm _kv/runs # remove the kv key runs`,
		Long: "Forget a record without destroying anything, leaving a tombstone; on a tombstone, remove it; or remove a key of kv.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) (err error) {
			_, s, done, err := a.store()
			if err != nil {
				return err
			}
			defer done()
			if name, ok := strings.CutPrefix(args[0], "_kv/"); ok {
				return a.rmKV(s, name, ifMatch, force)
			}
			if ifMatch != "" || force {
				return errors.New("--if-match and --force are for a key of kv, _kv/<name>")
			}
			address := s.Stack + "/" + args[0]
			h, err := a.holder()
			if err != nil {
				return err
			}
			token, err := s.Lock(address, h)
			if err != nil {
				return err
			}
			defer func() {
				if uerr := s.Unlock(address, token); err == nil {
					err = uerr
				}
			}()
			if tool {
				if err := s.ForgetTool(address, h.Run); err != nil {
					return err
				}
				fmt.Fprintf(a.stdout, "%s: the tool's state moved to _forgotten; the record stays\n", address)
				return nil
			}
			msg, err := s.Forget(address, h.Run)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s\n", address, msg)
			return nil
		},
	}
	cmd.Flags().BoolVar(&tool, "tool", false, "only move the tool's own state to _forgotten, and keep the record")
	cmd.Flags().StringVar(&ifMatch, "if-match", "", "for _kv/<name>: the etag that state pull printed")
	cmd.Flags().BoolVar(&force, "force", false, "for _kv/<name>: remove the key whatever it holds now")
	return cmd
}

// rmKV removes the key name of kv under the lock of kv, while it still has
// the etag of the pull, so a claim that a run left is released without
// losing one written since.
func (a *app) rmKV(s *state.Store, name, ifMatch string, force bool) (err error) {
	if ifMatch == "" && !force {
		return errors.New("removing a key of kv needs --if-match <etag> from state pull, or --force, so a value written since is not lost")
	}
	if err := state.CheckKVName(name); err != nil {
		return err
	}
	key, lock, _ := s.KeyOf("_kv/" + name)
	h, err := a.holder()
	if err != nil {
		return err
	}
	token, err := s.Backend.Lock(lock, h)
	if err != nil {
		return err
	}
	defer func() {
		if uerr := s.Backend.Unlock(lock, token); err == nil {
			err = uerr
		}
	}()
	_, current, err := s.Backend.Get(key)
	switch {
	case errors.Is(err, state.ErrNotExist):
		return fmt.Errorf("there is no _kv/%s", name)
	case err != nil:
		return err
	case !force && current != ifMatch:
		return fmt.Errorf("_kv/%s changed since the pull (etag %s, not %s); pull it again", name, current, ifMatch)
	}
	if err := s.Backend.Delete(key, current); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "_kv/%s: removed\n", name)
	return nil
}

func (a *app) stateMigrate() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Move the state of the stack to the backend the project names",
		Long: "Move the state of the stack, or of the global scope with --global, from the backend that this checkout keeps it in " +
			"to the backend that the project names now, once you agree to the summary, or with --yes. " +
			"The backend it leaves keeps a tombstone of each record, and runs there stop. A move that stopped finishes when it runs again.",
		Example: `  opstruss state migrate --stack prod
  opstruss state migrate --global --yes`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			req, err := a.request(nil)
			if err != nil {
				return err
			}
			req.Yes = yes
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			m, err := a.api().Migrate(ctx, req)
			if err != nil {
				return err
			}
			if m.Unapproved {
				a.hintApproval(2, yes, "state migrate")
				return exitCode(2)
			}
			if a.json {
				return a.printJSON(m)
			}
			what := "stack " + m.Scope
			if m.Scope == model.GlobalScope {
				what = "the global scope"
			}
			switch m.Done {
			case "nothing":
				fmt.Fprintf(a.stdout, "%s: nothing to migrate; its state is in %s\n", what, m.ToName)
				return nil
			case "moved":
				fmt.Fprintf(a.stdout, "%s: moved %s and %s to %s; %s keeps a tombstone of each\n", what, some(m.Records, "record"), some(m.KV, "kv key"), m.ToName, m.FromName)
			default:
				fmt.Fprintf(a.stdout, "%s: the state is in %s already; this checkout keeps it there now\n", what, m.ToName)
				if m.Left > 0 {
					verb := "stay"
					if m.Left == 1 {
						verb = "stays"
					}
					fmt.Fprintf(a.stdout, "%s: %s of it %s unused in %s\n", what, some(m.Left, "record"), verb, m.FromName)
				}
			}
			root := filepath.Join(req.Dir, ".opstruss")
			if m.Scope != model.GlobalScope && daemon.Alive(root, m.Scope) {
				fmt.Fprintf(a.stderr, "warning: the daemon of %s keeps the backend it started with; restart it with opstruss stop --stack %s, then opstruss up -d --stack %s\n", what, m.Scope, m.Scope)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "move the state without asking, as in CI")
	return cmd
}

// some is n of noun: a record, or 3 records.
func some(n int, noun string) string {
	if n == 1 {
		return "a " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
