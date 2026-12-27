package expr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"
	"go.yaml.in/yaml/v3"
)

// Namespaces are the variables an expression can read; where each one may
// be read is checked from the references of the expression.
var Namespaces = []string{"inputs", "locals", "units", "tasks", "steps", "secrets", "stack", "each", "event", "opstruss", "outputs"}

// MaxFile is the most that file() reads, the limit of a value.
const MaxFile = 1 << 20

var env = sync.OnceValues(func() (*cel.Env, error) {
	opts := []cel.EnvOption{
		cel.CustomTypeAdapter(adapter{}),
		// Library versions are pinned, so upgrading cel-go never changes
		// what an expression written earlier returns.
		ext.Strings(ext.StringsVersion(5)),
		ext.Lists(ext.ListsVersion(3)),
		ext.Math(ext.MathVersion(3)),
		ext.Sets(ext.SetsVersion(0)),
		ext.TwoVarComprehensions(ext.TwoVarComprehensionsVersion(0)),
		ext.Bindings(ext.BindingsVersion(1)),
		ext.Encoders(ext.EncodersVersion(1)),
		cel.OptionalTypes(cel.OptionalTypesVersion(2)),
		unary("toJSON", cel.DynType, cel.StringType, func(v ref.Val) ref.Val {
			n, err := Native(v)
			if err != nil {
				return types.NewErr("toJSON: %v", err)
			}
			return types.String(JSON(n))
		}),
		unary("fromJSON", cel.StringType, cel.DynType, func(v ref.Val) ref.Val {
			n, err := FromJSON([]byte(v.(types.String)))
			if err != nil {
				return types.NewErr("fromJSON: %v", err)
			}
			return adapter{}.NativeToValue(n)
		}),
		unary("toYAML", cel.DynType, cel.StringType, func(v ref.Val) ref.Val {
			n, err := Native(v)
			if err != nil {
				return types.NewErr("toYAML: %v", err)
			}
			out, err := ToYAML(n)
			if err != nil {
				return types.NewErr("toYAML: %v", err)
			}
			return types.String(out)
		}),
		unary("fromYAML", cel.StringType, cel.DynType, func(v ref.Val) ref.Val {
			n, err := FromYAML([]byte(v.(types.String)))
			if err != nil {
				return types.NewErr("fromYAML: %v", err)
			}
			return adapter{}.NativeToValue(n)
		}),
		unary("sha256", cel.StringType, cel.StringType, func(v ref.Val) ref.Val {
			sum := sha256.Sum256([]byte(v.(types.String)))
			return types.String(hex.EncodeToString(sum[:]))
		}),
		// kv(key) and kv(key, default) read the memory of the stack that the
		// scope gives: the macro hands the function the reader in the
		// activation, since a binding cannot see the activation itself.
		cel.Macros(cel.GlobalMacro("kv", 1, kvMacro), cel.GlobalMacro("kv", 2, kvMacro)),
		cel.Variable(kvVar, cel.DynType),
		cel.Function("kv",
			cel.Overload("kv_reader_string", []*cel.Type{cel.DynType, cel.StringType}, cel.DynType,
				cel.BinaryBinding(func(r, key ref.Val) ref.Val { return kvRead(r, key, nil) })),
			cel.Overload("kv_reader_string_dyn", []*cel.Type{cel.DynType, cel.StringType, cel.DynType}, cel.DynType,
				cel.FunctionBinding(func(args ...ref.Val) ref.Val { return kvRead(args[0], args[1], args[2]) }))),
		cel.Function("strftime",
			cel.MemberOverload("timestamp_strftime", []*cel.Type{cel.TimestampType, cel.StringType}, cel.StringType,
				cel.BinaryBinding(func(t, f ref.Val) ref.Val {
					return strftimeVal(t, f, types.String("UTC"))
				})),
			cel.MemberOverload("timestamp_strftime_zone", []*cel.Type{cel.TimestampType, cel.StringType, cel.StringType}, cel.StringType,
				cel.FunctionBinding(func(args ...ref.Val) ref.Val {
					return strftimeVal(args[0], args[1], args[2])
				}))),
	}
	for _, n := range Namespaces {
		opts = append(opts, cel.Variable(n, cel.DynType))
	}
	return cel.NewEnv(opts...)
})

func unary(name string, in, out *cel.Type, fn func(ref.Val) ref.Val) cel.EnvOption {
	return cel.Function(name, cel.Overload(name+"_"+in.String(), []*cel.Type{in}, out, cel.UnaryBinding(fn)))
}

func strftimeVal(t, f, zone ref.Val) ref.Val {
	loc, err := time.LoadLocation(string(zone.(types.String)))
	if err != nil {
		return types.NewErr("strftime: %v", err)
	}
	s, err := strftime(t.(types.Timestamp).In(loc), string(f.(types.String)))
	if err != nil {
		return types.NewErr("strftime: %v", err)
	}
	return types.String(s)
}

var envs sync.Map

// envFor returns the environment whose file() reads relative to dir, the
// directory of the file that wrote the expression.
func envFor(dir string) (*cel.Env, error) {
	if e, ok := envs.Load(dir); ok {
		return e.(*cel.Env), nil
	}
	base, err := env()
	if err != nil {
		return nil, err
	}
	e, err := base.Extend(unary("file", cel.StringType, cel.StringType, readFile(dir)))
	if err != nil {
		return nil, err
	}
	envs.Store(dir, e)
	return e, nil
}

type programKey struct{ src, dir string }

var programs sync.Map

// program compiles src for the file in dir.
func program(src, dir string) (cel.Program, error) {
	key := programKey{src, dir}
	if p, ok := programs.Load(key); ok {
		return p.(cel.Program), nil
	}
	e, err := envFor(dir)
	if err != nil {
		return nil, err
	}
	checked, iss := e.Compile(src)
	if iss.Err() != nil {
		return nil, compileError(src, iss.Err())
	}
	p, err := e.Program(checked, cel.CustomDecoratorV2(sortLiterals))
	if err != nil {
		return nil, err
	}
	programs.Store(key, p)
	return p, nil
}

func readFile(dir string) func(ref.Val) ref.Val {
	return func(v ref.Val) ref.Val {
		name := string(v.(types.String))
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		f, err := os.Open(name)
		if err != nil {
			return types.NewErr("file: %v", err)
		}
		data, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return types.NewErr("file: %v", err)
		}
		if len(data) > MaxFile {
			return types.NewErr("file: %s is larger than 1 MiB", v)
		}
		return types.String(strings.ToValidUTF8(string(data), string(utf8.RuneError)))
	}
}

// Scope is the data an expression reads, which parts of it are sensitive,
// the directory of the file that wrote it, and what kv() reads: a name, or
// a prefix ending in *.
type Scope struct {
	Vars  map[string]any
	Marks map[string]any // the marks of each variable that has sensitive parts
	Dir   string
	KV    func(key string) (any, error)
	// KVMarked says whether kv() of key reads a sensitive value: a name, a
	// prefix ending in *, or "" for a name known only when it runs.
	KVMarked func(key string) bool
}

// With returns a copy of s in which name holds v, which has no sensitive
// parts.
func (s *Scope) With(name string, v any) *Scope { return s.WithMarks(name, v, nil) }

// WithMarks returns a copy of s in which name holds v, with marks saying
// which parts of v are sensitive.
func (s *Scope) WithMarks(name string, v, marks any) *Scope {
	vars := make(map[string]any, len(s.Vars)+1)
	for k, x := range s.Vars {
		vars[k] = x
	}
	vars[name] = v
	var ms map[string]any
	if len(s.Marks) > 0 || marks != nil {
		ms = make(map[string]any, len(s.Marks)+1)
		for k, m := range s.Marks {
			ms[k] = m
		}
		delete(ms, name)
		if marks != nil {
			ms[name] = marks
		}
	}
	return &Scope{Vars: vars, Marks: ms, Dir: s.Dir, KV: s.KV, KVMarked: s.KVMarked}
}

// WithKV returns a copy of s whose kv() reads through read, and marked
// says which names hold sensitive values.
func (s *Scope) WithKV(read func(string) (any, error), marked func(string) bool) *Scope {
	return &Scope{Vars: s.Vars, Marks: s.Marks, Dir: s.Dir, KV: read, KVMarked: marked}
}

func (s *Scope) activation() map[string]any {
	a := make(map[string]any, len(Namespaces))
	for _, n := range Namespaces {
		if v, ok := s.Vars[n]; ok {
			a[n] = v
		} else {
			a[n] = map[string]any{}
		}
	}
	a[kvVar] = kvReader{read: s.KV}
	return a
}

// Broken is a value that fails each expression that reads it, with err.
func Broken(err error) any { return types.NewErr("%v", err) }

// IsBroken says whether v is a value that Broken made.
func IsBroken(v any) bool {
	_, ok := v.(*types.Err)
	return ok
}

// kvVar is the variable through which kv() reaches the reader of its
// scope.
const kvVar = "__kv"

func kvMacro(eh cel.MacroExprFactory, _ ast.Expr, args []ast.Expr) (ast.Expr, *common.Error) {
	return eh.NewCall("kv", append([]ast.Expr{eh.NewIdent(kvVar)}, args...)...), nil
}

// kvReader carries the reader of a scope into an evaluation.
type kvReader struct{ read func(string) (any, error) }

func (r kvReader) ConvertToNative(reflect.Type) (any, error) {
	return nil, errors.New("kv() reads names, not the memory itself")
}
func (r kvReader) ConvertToType(ref.Type) ref.Val { return types.NewErr("kv() reads names") }
func (r kvReader) Equal(ref.Val) ref.Val          { return types.False }
func (r kvReader) Type() ref.Type                 { return kvReaderType }
func (r kvReader) Value() any                     { return r.read }

var kvReaderType = types.NewOpaqueType("opstruss.kv")

func kvRead(r, key, def ref.Val) ref.Val {
	reader, ok := r.(kvReader)
	if !ok {
		return types.NewErr("kv() takes a name and a default")
	}
	if reader.read == nil {
		return types.NewErr("kv() reads the memory of a stack, which is only open in a run")
	}
	v, err := reader.read(string(key.(types.String)))
	if err != nil {
		return types.NewErr("kv: %v", err)
	}
	if v == nil && def != nil {
		return def
	}
	return adapter{}.NativeToValue(v)
}

// Eval evaluates the source of one expression.
func Eval(src string, s *Scope) (any, error) {
	p, err := program(src, s.Dir)
	if err != nil {
		return nil, err
	}
	act := s.activation()
	out, _, err := p.Eval(act)
	if err != nil {
		return nil, fmt.Errorf("${{ %s }}: %w", src, missingKey(err, src, s.Dir, act))
	}
	return Native(out)
}

// envVar is a variable of the environment as a shell writes it.
var envVar = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

// dashName is a name with - read as a field, such as units.my-db, which
// an expression reads as units.my minus db.
var dashName = regexp.MustCompile(`\b(units|tasks|steps|secrets|locals|inputs)\.([a-z0-9_]+(?:-[a-z0-9_]+)+)`)

// compileError is why src does not compile, with what to write instead
// where the parser says it poorly: $NAME reads the environment in a
// shell, which an expression never reads, a name with - is read with
// brackets, and a name or a function that is not there is named, with the
// one meant.
func compileError(src string, err error) error {
	if strings.Contains(err.Error(), "token recognition error at: '$'") {
		name := "<VAR>"
		if m := envVar.FindStringSubmatch(src); m != nil {
			name = m[1]
		}
		return fmt.Errorf("${{ %s }}: an expression reads no environment variable; give it to an input or a secret with from_env: %s, and read inputs.<name> or secrets.<name>", src, name)
	}
	if m := dashName.FindStringSubmatch(src); m != nil && strings.Contains(err.Error(), "undeclared reference") {
		return fmt.Errorf("${{ %s }}: write %s['%s'] for a name with -, which %s.%s reads as a minus", src, m[1], m[2], m[1], m[2])
	}
	if msg, ok := unknown(src, err.Error()); ok {
		return fmt.Errorf("${{ %s }}: %s", src, msg)
	}
	return fmt.Errorf("${{ %s }}: %w", src, err)
}

// IsFunction says whether name is a function or a macro of expressions,
// such as toJSON or size, which a path cannot hold as a key.
func IsFunction(name string) bool {
	switch name {
	case "has", "all", "exists", "exists_one", "map", "filter":
		return true
	}
	e, err := envFor("")
	return err == nil && e.HasFunction(name)
}

// missingKey adds to an error of a key that a map lacks the keys that the
// map has, at most ten, read from the path of src that ends with the key
// and that the evaluation reached, or that the key names a function.
func missingKey(err error, src, dir string, act map[string]any) error {
	key, ok := strings.CutPrefix(err.Error(), "no such key: ")
	if !ok {
		return err
	}
	if IsFunction(key) {
		return fmt.Errorf("%w; %s is a function, called as %s(<value>)", err, key, key)
	}
	u, reached, rerr := reach(src, dir, act)
	if rerr != nil {
		return err
	}
	for _, r := range u.Refs {
		i := slices.Index(r.Path, key)
		if i < 1 || !reached(r.ID) {
			continue
		}
		v := act[r.Path[0]]
		for _, k := range r.Path[1:i] {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if _, has := m[key]; has {
			continue
		}
		where := strings.Join(r.Path[:i], ".")
		keys := slices.Sorted(maps.Keys(m))
		switch {
		case len(keys) == 0 && i == 3 && r.Path[0] == "steps" && r.Path[2] == "outputs":
			// A step that calls the task of units gives outputs per unit.
			steps, _ := act["steps"].(map[string]any)
			step, _ := steps[r.Path[1]].(map[string]any)
			if units, _ := step["units"].(map[string]any); len(units) > 0 {
				return fmt.Errorf("%w; %s is empty, and the task of units gives its outputs per unit: steps.%s.units['%s'].outputs.%s",
					err, where, r.Path[1], slices.Sorted(maps.Keys(units))[0], key)
			}
			return fmt.Errorf("%w; %s is empty", err, where)
		case len(keys) == 0:
			return fmt.Errorf("%w; %s is empty", err, where)
		case len(keys) > 10:
			return fmt.Errorf("%w; %s has %s, and %d more", err, where, strings.Join(keys[:10], ", "), len(keys)-10)
		}
		return fmt.Errorf("%w; %s has %s", err, where, strings.Join(keys, ", "))
	}
	return err
}

// reach evaluates src again, tracking the nodes that it reaches, and gives
// what it reads, so that a hint names a path that the evaluation read, not
// one in a branch that it skipped. It runs only for an error.
func reach(src, dir string, act map[string]any) (*Use, func(id int64) bool, error) {
	e, err := envFor(dir)
	if err != nil {
		return nil, nil, err
	}
	checked, iss := e.Compile(src)
	if iss.Err() != nil {
		return nil, nil, iss.Err()
	}
	p, err := e.Program(checked, cel.CustomDecoratorV2(sortLiterals), cel.EvalOptions(cel.OptTrackState))
	if err != nil {
		return nil, nil, err
	}
	u := &Use{}
	u.walk(checked.NativeRep().Expr(), src)
	_, details, _ := p.Eval(act)
	if details == nil || details.State() == nil {
		return u, func(int64) bool { return true }, nil
	}
	return u, func(id int64) bool {
		_, ok := details.State().Value(id)
		return ok
	}, nil
}

// EvalString evaluates the expressions in str. A string that is exactly
// one expression keeps the expression's type; inside text, numbers and
// booleans become text, and arrays, objects, and null are refused.
func EvalString(str string, s *Scope) (any, error) {
	parts, err := Split(str)
	if err != nil {
		return nil, err
	}
	if len(parts) == 1 && parts[0].IsExpr {
		return Eval(parts[0].Expr, s)
	}
	var b strings.Builder
	for _, p := range parts {
		if !p.IsExpr {
			b.WriteString(p.Text)
			continue
		}
		v, err := Eval(p.Expr, s)
		if err != nil {
			return nil, err
		}
		switch v.(type) {
		case nil:
			return nil, withWhy(fmt.Sprintf("${{ %s }} is null inside text", p.Expr), whyNull(p.Expr, s))
		case []any, map[string]any:
			return nil, fmt.Errorf("${{ %s }} is %s inside text: write the whole value as one ${{ }}, or use toJSON()", p.Expr, TypeName(v))
		}
		b.WriteString(Text(v))
	}
	return b.String(), nil
}

// EvalText evaluates a value that is always a string, such as an env value
// or an argv item.
func EvalText(str string, s *Scope) (string, error) {
	v, err := EvalString(str, s)
	if err != nil {
		return "", err
	}
	switch v.(type) {
	case nil:
		return "", withWhy(fmt.Sprintf("%q is null, and env values and argv items are strings", str), WhyNull(str, s))
	case []any, map[string]any:
		return "", fmt.Errorf("%q is %s, and env values and argv items are strings: use toJSON()", str, TypeName(v))
	}
	return Text(v), nil
}

// WhyNull says why a value as written, such as "${{ units.db.outputs.count
// }}", is null when it reads an output that is null: "unit db gave no value
// for output count", as a plugin that does not write it. It is "" for a
// value that reads no such output.
func WhyNull(v any, s *Scope) string {
	str, ok := v.(string)
	if !ok {
		return ""
	}
	parts, err := Split(str)
	if err != nil {
		return ""
	}
	for _, p := range parts {
		if !p.IsExpr {
			continue
		}
		if why := whyNull(p.Expr, s); why != "" {
			return why
		}
	}
	return ""
}

// whyNull is WhyNull for the source of one expression: the first output of
// a unit or a step that src reads whose value is null.
func whyNull(src string, s *Scope) string {
	u, err := analyzed(src)
	if err != nil {
		return ""
	}
	for _, r := range u.Refs {
		var kind string
		switch r.Path[0] {
		case "units":
			kind = "unit"
		case "steps":
			kind = "step"
		default:
			continue
		}
		n := len(r.Path)
		if r.Dynamic || n < 4 || r.Path[n-2] != "outputs" || !nullAt(s.Vars[r.Path[0]], r.Path[1:]) {
			continue
		}
		return fmt.Sprintf("%s %s gave no value for output %s", kind, r.Path[1], r.Path[n-1])
	}
	return ""
}

// nullAt reports whether v holds null at path: a key there whose value is
// null, not a key that is missing.
func nullAt(v any, path []string) bool {
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		if v, ok = m[k]; !ok {
			return false
		}
	}
	return v == nil
}

// withWhy is the error msg, followed by why when there is one.
func withWhy(msg, why string) error {
	if why == "" {
		return errors.New(msg)
	}
	return fmt.Errorf("%s: %s", msg, why)
}

// EvalValue evaluates every expression in a string, map, or list.
func EvalValue(v any, s *Scope) (any, error) {
	switch x := v.(type) {
	case string:
		return EvalString(x, s)
	case map[string]any:
		out := make(map[string]any, len(x))
		for _, k := range sortedKeys(x) {
			e, err := EvalValue(x[k], s)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			out[k] = e
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			r, err := EvalValue(e, s)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

// EvalCondition evaluates a condition key: a boolean, or an expression
// that may be written without ${{ }}.
func EvalCondition(v any, s *Scope) (bool, error) {
	var r any
	var err error
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		if strings.Contains(x, "${{") {
			r, err = EvalString(x, s)
		} else {
			r, err = Eval(x, s)
		}
	default:
		return false, fmt.Errorf("a condition is a boolean or an expression, not %s", TypeName(v))
	}
	if err != nil {
		return false, err
	}
	b, ok := r.(bool)
	if !ok {
		return false, fmt.Errorf("the condition %q is %s, not a boolean", v, TypeName(r))
	}
	return b, nil
}

// ConditionSource returns the CEL source of a condition key.
func ConditionSource(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	if strings.Contains(s, "${{") {
		return Whole(s)
	}
	return s, true
}

// Native turns a CEL value into the engine's types: map[string]any, []any,
// string, bool, nil, int64, and float64. Timestamps become RFC 3339 text.
func Native(v ref.Val) (any, error) {
	switch x := v.(type) {
	case types.Null:
		return nil, nil
	case types.Bool:
		return bool(x), nil
	case types.Int:
		return int64(x), nil
	case types.Uint:
		if uint64(x) <= math.MaxInt64 {
			return int64(x), nil
		}
		return float64(x), nil
	case types.Double:
		return float64(x), nil
	case types.String:
		return string(x), nil
	case types.Bytes:
		return string(x), nil
	case types.Timestamp:
		return x.Time.UTC().Format(time.RFC3339Nano), nil
	case types.Duration:
		return x.String(), nil
	case traits.Mapper:
		out := map[string]any{}
		it := x.Iterator()
		for it.HasNext() == types.True {
			k := it.Next()
			ks, ok := k.(types.String)
			if !ok {
				return nil, fmt.Errorf("map key %v is not a string", k)
			}
			e, err := Native(x.Get(k))
			if err != nil {
				return nil, err
			}
			out[string(ks)] = e
		}
		return out, nil
	case traits.Lister:
		n := int64(x.Size().(types.Int))
		out := make([]any, n)
		for i := range n {
			e, err := Native(x.Get(types.Int(i)))
			if err != nil {
				return nil, err
			}
			out[i] = e
		}
		return out, nil
	}
	if o, ok := v.(interface{ GetValue() ref.Val }); ok {
		return Native(o.GetValue())
	}
	return nil, fmt.Errorf("a value of type %s cannot leave an expression", v.Type())
}

// TypeName names the type of a value the way schemas do.
func TypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case int64:
		return "integer"
	case float64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

// Text writes a value as text: strings as they are, numbers and booleans
// as text, others as JSON.
func Text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	}
	return JSON(v)
}

// JSON writes compact JSON with sorted keys.
func JSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// FromJSON reads JSON with numbers as int64 when whole, float64 otherwise.
func FromJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return jsonNumbers(v), nil
}

// ToYAML writes a value as YAML, maps in key order.
func ToYAML(v any) ([]byte, error) { return yaml.Marshal(v) }

// FromYAML reads YAML 1.2 into the engine's types.
func FromYAML(data []byte) (any, error) {
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return normalize(v)
}

func jsonNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return wholeNumber(f)
	case map[string]any:
		for k, e := range x {
			x[k] = jsonNumbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = jsonNumbers(e)
		}
	}
	return v
}

func wholeNumber(f float64) any {
	if f == math.Trunc(f) && f >= -(1<<63) && f < 1<<63 {
		return int64(f)
	}
	return f
}

func normalize(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
		return x, nil
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			ks, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("key %v is not a string", k)
			}
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			out[ks] = n
		}
		return out, nil
	case []any:
		for i, e := range x {
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
		return x, nil
	case int:
		return int64(x), nil
	case float64:
		return wholeNumber(x), nil
	}
	return v, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
