// Package magwasm runs magnitude, compiled to WebAssembly, in the game
// process with wazero (ADR 0008). It implements game.Arithmetic over the
// module's ABI v1 (magnitude/crates/magnitude-wasm/ABI.md).
//
// The module is embedded from magnitude.wasm, which scripts/wasm.sh builds
// and copies here; it is not tracked. scripts/generate.sh runs that script.
package magwasm

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	wapi "github.com/tetratelabs/wazero/api"

	"github.com/MathiasRainman/over-engineered-calculator/internal/game"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/telemetry"
)

//go:generate sh ../../../scripts/wasm.sh

//go:embed magnitude.wasm
var wasm []byte

// abiVersion is the ABI this adapter speaks.
const abiVersion = 1

// The ABI's status codes.
const (
	statusOK        = 0
	statusNotFinite = 1
	statusRange     = 2
	statusArg       = 3
	statusBuffer    = 4
)

// Errors for the ABI's failure codes. The first three are permanent and
// wrap game.ErrArithmetic.
var (
	ErrNotFinite = fmt.Errorf("%w: not a finite number", game.ErrArithmetic)
	ErrRange     = fmt.Errorf("%w: out of range", game.ErrArithmetic)
	ErrArg       = fmt.Errorf("%w: invalid argument", game.ErrArithmetic)
	ErrBuffer    = errors.New("magnitude: text buffer too small")
)

// textCap is the format buffer; the ABI says 64 bytes always fit.
const textCap = 64

// Magnitude is the module behind a mutex: a wazero instance is not safe
// for concurrent calls. Calls take about a microsecond, so one instance
// serves the service. After a trap the instance is dropped and the next
// call makes a new one.
type Magnitude struct {
	mu       sync.Mutex
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	inst     *instance
	calls    *telemetry.WasmCalls
}

type instance struct {
	mod                                   wapi.Module
	normalize, add, sub, mul, mulF64, cmp wapi.Function
	format                                wapi.Function
	out, text, textLen                    uint32 // blocks from mag_alloc, reused by every call
}

var _ game.Arithmetic = (*Magnitude)(nil)

// New compiles the embedded module and instantiates it once to check its
// ABI version.
func New(ctx context.Context) (*Magnitude, error) {
	rt := wazero.NewRuntime(ctx)
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("compile magnitude wasm: %w", err)
	}
	mag := &Magnitude{rt: rt, compiled: compiled, calls: telemetry.NewWasmCalls()}
	if mag.inst, err = mag.instantiate(ctx); err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	return mag, nil
}

// Close releases the runtime.
func (mag *Magnitude) Close(ctx context.Context) error {
	mag.mu.Lock()
	defer mag.mu.Unlock()
	mag.inst = nil
	return mag.rt.Close(ctx)
}

func (mag *Magnitude) instantiate(ctx context.Context) (*instance, error) {
	// An empty name lets several instances live in one runtime.
	mod, err := mag.rt.InstantiateModule(ctx, mag.compiled, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, fmt.Errorf("instantiate magnitude wasm: %w", err)
	}
	fail := func(err error) (*instance, error) {
		_ = mod.Close(ctx)
		return nil, err
	}
	fn := func(name string) wapi.Function { return mod.ExportedFunction(name) }
	version := fn("mag_abi_version")
	if version == nil {
		return fail(errors.New("magnitude wasm: no mag_abi_version export"))
	}
	res, err := version.Call(ctx)
	if err != nil {
		return fail(fmt.Errorf("magnitude wasm: mag_abi_version: %w", err))
	}
	if abi := wapi.DecodeU32(res[0]); abi != abiVersion {
		return fail(fmt.Errorf("magnitude wasm: ABI version %d, want %d", abi, abiVersion))
	}
	in := &instance{
		mod: mod, normalize: fn("mag_normalize"), add: fn("mag_add"), sub: fn("mag_sub"), mul: fn("mag_mul"),
		mulF64: fn("mag_mul_f64"), cmp: fn("mag_cmp"), format: fn("mag_format"),
	}
	for name, export := range map[string]wapi.Function{
		"mag_normalize": in.normalize, "mag_add": in.add, "mag_sub": in.sub, "mag_mul": in.mul,
		"mag_mul_f64": in.mulF64, "mag_cmp": in.cmp, "mag_format": in.format,
	} {
		if export == nil {
			return fail(fmt.Errorf("magnitude wasm: no %s export", name))
		}
	}
	alloc := fn("mag_alloc")
	if alloc == nil {
		return fail(errors.New("magnitude wasm: no mag_alloc export"))
	}
	for _, entry := range []struct {
		ptr  *uint32
		size uint64
	}{{&in.out, 16}, {&in.text, textCap}, {&in.textLen, 4}} {
		res, err := alloc.Call(ctx, entry.size)
		if err != nil {
			return fail(fmt.Errorf("magnitude wasm: mag_alloc: %w", err))
		}
		if *entry.ptr = wapi.DecodeU32(res[0]); *entry.ptr == 0 {
			return fail(errors.New("magnitude wasm: mag_alloc returned null"))
		}
	}
	return in, nil
}

// call runs fn, the operation named, on the instance under the lock, making
// a new instance first when a trap dropped the last one. It records fn's
// duration.
func (mag *Magnitude) call(operation string, fn func(ctx context.Context, in *instance) error) error {
	ctx := context.Background()
	mag.mu.Lock()
	defer mag.mu.Unlock()
	if mag.inst == nil {
		in, err := mag.instantiate(ctx)
		if err != nil {
			return err
		}
		mag.inst = in
	}
	start := time.Now()
	err := fn(ctx, mag.inst)
	mag.calls.Record(ctx, operation, time.Since(start))
	if err != nil {
		var trap *trapError
		if errors.As(err, &trap) {
			_ = mag.inst.mod.Close(ctx)
			mag.inst = nil
		}
		return err
	}
	return nil
}

// trapError is a Call that failed in the runtime; the instance is unusable.
type trapError struct{ err error }

func (err *trapError) Error() string { return "magnitude wasm trapped: " + err.err.Error() }
func (err *trapError) Unwrap() error { return err.err }

func invoke(ctx context.Context, fn wapi.Function, args ...uint64) (uint64, error) {
	res, err := fn.Call(ctx, args...)
	if err != nil {
		return 0, &trapError{err}
	}
	return res[0], nil
}

func statusErr(code int32) error {
	switch code {
	case statusOK:
		return nil
	case statusNotFinite:
		return ErrNotFinite
	case statusRange:
		return ErrRange
	case statusArg:
		return ErrArg
	case statusBuffer:
		return ErrBuffer
	}
	return fmt.Errorf("magnitude: unknown status %d", code)
}

func amountArgs(amount game.Amount) []uint64 {
	return []uint64{wapi.EncodeF64(amount.Mantissa), wapi.EncodeI32(amount.Exponent)}
}

// readOut reads the MagValue the last call wrote.
func (in *instance) readOut() (game.Amount, error) {
	mem := in.mod.Memory()
	bits, ok1 := mem.ReadUint64Le(in.out)
	exp, ok2 := mem.ReadUint32Le(in.out + 8)
	if !ok1 || !ok2 {
		return game.Amount{}, errors.New("magnitude wasm: result out of memory bounds")
	}
	return game.Amount{Mantissa: math.Float64frombits(bits), Exponent: wapi.DecodeI32(uint64(exp))}, nil
}

// value calls a function that writes one MagValue.
func (mag *Magnitude) value(operation string, pick func(*instance) wapi.Function, args ...uint64) (game.Amount, error) {
	var out game.Amount
	err := mag.call(operation, func(ctx context.Context, in *instance) error {
		res, err := invoke(ctx, pick(in), append(args, uint64(in.out))...)
		if err != nil {
			return err
		}
		if err := statusErr(wapi.DecodeI32(res)); err != nil {
			return err
		}
		out, err = in.readOut()
		return err
	})
	return out, err
}

// Normalize returns a with its mantissa in [1, 10) or the zero (0, 0).
func (mag *Magnitude) Normalize(amount game.Amount) (game.Amount, error) {
	return mag.value("normalize", func(in *instance) wapi.Function { return in.normalize }, amountArgs(amount)...)
}

// Add returns left + right.
func (mag *Magnitude) Add(left, right game.Amount) (game.Amount, error) {
	return mag.value("add", func(in *instance) wapi.Function { return in.add }, append(amountArgs(left), amountArgs(right)...)...)
}

// Sub returns left - right.
func (mag *Magnitude) Sub(left, right game.Amount) (game.Amount, error) {
	return mag.value("sub", func(in *instance) wapi.Function { return in.sub }, append(amountArgs(left), amountArgs(right)...)...)
}

// Mul returns left × right.
func (mag *Magnitude) Mul(left, right game.Amount) (game.Amount, error) {
	return mag.value("mul", func(in *instance) wapi.Function { return in.mul }, append(amountArgs(left), amountArgs(right)...)...)
}

// Scale returns amount × factor, the factor read by its shortest decimal digits.
func (mag *Magnitude) Scale(amount game.Amount, factor float64) (game.Amount, error) {
	return mag.value("scale", func(in *instance) wapi.Function { return in.mulF64 }, append(amountArgs(amount), wapi.EncodeF64(factor))...)
}

// Cmp returns -1, 0 or 1 as left is less than, equal to or greater than right.
func (mag *Magnitude) Cmp(left, right game.Amount) (int, error) {
	var out int
	err := mag.call("cmp", func(ctx context.Context, in *instance) error {
		res, err := invoke(ctx, in.cmp, append(amountArgs(left), amountArgs(right)...)...)
		if err != nil {
			return err
		}
		switch code := wapi.DecodeI32(res); code {
		case -1, 0, 1:
			out = int(code)
			return nil
		default:
			return ErrNotFinite
		}
	})
	return out, err
}

// Format returns magnitude's suffix-style text with places decimals.
func (mag *Magnitude) Format(amount game.Amount, places uint32) (string, error) {
	var out string
	err := mag.call("format", func(ctx context.Context, in *instance) error {
		args := append(amountArgs(amount), uint64(places), uint64(in.text), textCap, uint64(in.textLen))
		res, err := invoke(ctx, in.format, args...)
		if err != nil {
			return err
		}
		if err := statusErr(wapi.DecodeI32(res)); err != nil {
			return err
		}
		mem := in.mod.Memory()
		size, ok := mem.ReadUint32Le(in.textLen)
		if !ok || size > textCap {
			return errors.New("magnitude wasm: text length out of bounds")
		}
		text, ok := mem.Read(in.text, size)
		if !ok {
			return errors.New("magnitude wasm: text out of memory bounds")
		}
		out = string(text) // copies; text is a view of guest memory
		return nil
	})
	return out, err
}
