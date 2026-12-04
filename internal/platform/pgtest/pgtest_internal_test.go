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

func (fake *fakeT) Helper()           {}
func (fake *fakeT) Fatal(args ...any) { fake.fatal = fmt.Sprint(args...) }
func (fake *fakeT) Skip(args ...any)  { fake.skip = fmt.Sprint(args...) }

func TestNoDatabase(test *testing.T) {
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
		test.Setenv("CI", tt.ci)
		fake := &fakeT{}
		noDatabase(fake, cause)
		got, other := fake.skip, fake.fatal
		if tt.wantFatal {
			got, other = fake.fatal, fake.skip
		}
		if other != "" || !strings.Contains(got, EnvURL) || !strings.Contains(got, "Docker") || !strings.Contains(got, cause.Error()) {
			test.Errorf("CI=%q: fatal %q, skip %q", tt.ci, fake.fatal, fake.skip)
		}
	}
}
