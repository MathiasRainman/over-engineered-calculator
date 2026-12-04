package pgtest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeT records how a test was ended instead of ending it.
type fakeT struct {
	testing.TB
	fatal, skip string
}

func (f *fakeT) Helper()        {}
func (f *fakeT) Fatal(a ...any) { f.fatal = fmt.Sprint(a...) }
func (f *fakeT) Skip(a ...any)  { f.skip = fmt.Sprint(a...) }

func TestNoDatabase(t *testing.T) {
	cause := errors.New("Cannot connect to the Docker daemon")
	for _, tt := range []struct {
		ci        string
		wantFatal bool
	}{
		{"", false},
		{"false", false},
		{"true", true},
		{"1", true},
	} {
		t.Setenv("CI", tt.ci)
		f := &fakeT{}
		noDatabase(f, cause)
		got, other := f.skip, f.fatal
		if tt.wantFatal {
			got, other = f.fatal, f.skip
		}
		if other != "" || !strings.Contains(got, EnvURL) || !strings.Contains(got, "Docker") || !strings.Contains(got, cause.Error()) {
			t.Errorf("CI=%q: fatal %q, skip %q", tt.ci, f.fatal, f.skip)
		}
	}
}
