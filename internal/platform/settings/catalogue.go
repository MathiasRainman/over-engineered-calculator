// Package settings holds the runtime settings (ADR 0010): the catalogue that
// defines every setting once, the validated Snapshot services read from, and
// the Client that keeps a service's snapshot current.
//
// The config service validates a change with the catalogue; every service
// validates what it receives with the same catalogue. A value is always a
// string on the wire and in the store; the catalogue parses it.
package settings

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// WriterRole is the realm role a user needs to change a setting.
const WriterRole = "config-writer"

// Key names a setting.
type Key string

// The keys of the catalogue.
const (
	LogLevel              Key = "log_level"
	CalculateMaxLength    Key = "calculate.max_length"
	CalculateMaxDepth     Key = "calculate.max_depth"
	CalculateMaxExponent  Key = "calculate.max_exponent"
	CalculateMaxFactorial Key = "calculate.max_factorial"
	GameMantissaPlaces    Key = "game.mantissa_places"
	GameFullRateSeconds   Key = "game.full_rate_seconds"
	GameAwayCapHours      Key = "game.away_cap_hours"
	GameBonusEverySeconds Key = "game.bonus_every_seconds"
	GameBonusBurst        Key = "game.bonus_burst"
)

// Setting is one entry of the catalogue.
type Setting struct {
	Key      Key
	Default  string
	Services []string // the services that read it
	Doc      string   // what it does and its bounds
	parse    func(string) (any, error)
}

// catalogue is every runtime setting. A key never changes meaning; remove
// one only after no service reads it. The calculate limits are the bounds of
// expr.Options, which validates them again. game.mantissa_places stops at 20,
// magnitude's bound. The full-rate and away-cap ranges do not overlap.
var catalogue = []Setting{
	{LogLevel, "info", []string{"gateway", "calculate", "history", "game", "deadletter"},
		"the minimum level logged: debug, info, warn or error; the environment's LOG_LEVEL is used until the first snapshot", parseLevel},
	{CalculateMaxLength, "1024", []string{"calculate"}, "longest expression in bytes, 1 to 65536", intIn(1, 1<<16)},
	{CalculateMaxDepth, "64", []string{"calculate"}, "deepest nesting of parentheses, calls, signs and powers, 1 to 1000", intIn(1, 1000)},
	{CalculateMaxExponent, "6144", []string{"calculate"}, "every nonzero value lies in [1e-n, 1e(n+1)), n from 1 to 9000", intIn(1, 9000)},
	{CalculateMaxFactorial, "1000", []string{"calculate"}, "largest argument of !, 0 to 10000", intIn(0, 10000)},
	{GameMantissaPlaces, "3", []string{"gateway", "game"}, "decimal places of the mantissa in every game amount shown, 3 as in 1.500K, 0 to 20", intIn(0, 20)},
	{GameFullRateSeconds, "60", []string{"game"}, "seconds of full-rate production after a player's last press, purchase or refactor, then half rate, 10 to 600", intIn(10, 600)},
	{GameAwayCapHours, "8", []string{"game"}, "hours after a player's last press, purchase or refactor when production stops, 1 to 24", intIn(1, 24)},
	{GameBonusEverySeconds, "5", []string{"game"}, "seconds between paid calculation bonuses, 1 to 60", intIn(1, 60)},
	{GameBonusBurst, "12", []string{"game"}, "paid calculation bonuses a player can save up, 1 to 60", intIn(1, 60)},
}

// Catalogue returns every setting, in a fixed order.
func Catalogue() []Setting {
	return append([]Setting(nil), catalogue...)
}

func lookup(key Key) (Setting, bool) {
	for _, setting := range catalogue {
		if setting.Key == key {
			return setting, true
		}
	}
	return Setting{}, false
}

// ErrUnknownKey is returned by Check for a key outside the catalogue.
var ErrUnknownKey = errors.New("is not a setting of the catalogue")

// Known returns ErrUnknownKey for a key outside the catalogue, else nil.
func Known(key string) error {
	if _, ok := lookup(Key(key)); !ok {
		return ErrUnknownKey
	}
	return nil
}

// Check validates one value against the catalogue.
func Check(key, value string) error {
	setting, ok := lookup(Key(key))
	if !ok {
		return ErrUnknownKey
	}
	_, err := setting.parse(value)
	return err
}

func parseLevel(val string) (any, error) {
	switch val {
	case "debug", "info", "warn", "error":
		return logging.ParseLevel(val)
	}
	return nil, errors.New("must be debug, info, warn or error")
}

func intIn(lo, hi int) func(string) (any, error) {
	return func(val string) (any, error) {
		count, err := strconv.Atoi(val)
		if err != nil || count < lo || count > hi || strings.TrimSpace(val) != val {
			return nil, fmt.Errorf("must be an integer from %d to %d", lo, hi)
		}
		return count, nil
	}
}

// Snapshot is one version of every setting, validated. It never changes;
// a new version is a new Snapshot.
type Snapshot struct {
	version int64
	raw     map[string]string
	values  map[Key]any
}

// NewSnapshot validates values with the catalogue. A key it lacks takes its
// default; a key outside the catalogue is ignored, so a service keeps working
// while the config service already knows a newer catalogue. The error names
// every bad key, never a value.
func NewSnapshot(version int64, values map[string]string) (*Snapshot, error) {
	snap := &Snapshot{version: version, raw: map[string]string{}, values: map[Key]any{}}
	var errs []error
	for _, st := range catalogue {
		val, ok := values[string(st.Key)]
		if !ok {
			val = st.Default
		}
		parsed, err := st.parse(val)
		if err != nil {
			errs = append(errs, fmt.Errorf("setting %s %w", st.Key, err))
			continue
		}
		snap.raw[string(st.Key)], snap.values[st.Key] = val, parsed
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("snapshot version %d: %w", version, err)
	}
	return snap, nil
}

// Defaults is version 0: every setting at its default.
func Defaults() *Snapshot {
	snap, err := NewSnapshot(0, nil)
	if err != nil {
		panic(err) // the catalogue's defaults are checked by its tests
	}
	return snap
}

// Version is the snapshot's version; 0 before the first change.
func (snap *Snapshot) Version() int64 { return snap.version }

// Values returns every key and its value as a string.
func (snap *Snapshot) Values() map[string]string {
	out := make(map[string]string, len(snap.raw))
	for key, val := range snap.raw {
		out[key] = val
	}
	return out
}

// Int returns an integer setting; it panics on a key that is not one, which
// is a programming error.
func (snap *Snapshot) Int(key Key) int { return snap.values[key].(int) }

// Level returns the log_level setting.
func (snap *Snapshot) Level() slog.Level { return snap.values[LogLevel].(slog.Level) }
