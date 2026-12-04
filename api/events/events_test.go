package events

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
	"uuid"
)

func sample() CalculationPerformed {
	return CalculationPerformed{
		ID:         uuid.NewV7(),
		UserID:     "user-1",
		Expression: "1/3",
		Canonical:  "1 / 3",
		Result:     "0.3333333333333333333333333333333333",
		Exact:      false,
		AngleUnit:  "radians",
		Precision:  34,
		CreatedAt:  time.Date(2026, 12, 3, 10, 0, 0, 123456000, time.UTC),
		Steps:      []Step{{Text: "1 / 3", Value: "0.3333333333333333333333333333333333", Exact: false}},
	}
}

func TestRoundTrip(t *testing.T) {
	want := sample()
	eventID := uuid.NewV7()
	data, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	attrs := Attributes(eventID, want.EventType())
	if attrs[AttrType] != "CalculationPerformed" || attrs[AttrEventID] != eventID.String() {
		t.Fatalf("attributes: %v", attrs)
	}

	gotID, ev, err := Decode(attrs, data)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := ev.(CalculationPerformed)
	if gotID != eventID || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v %#v, want %v %#v", gotID, ev, eventID, want)
	}
}

// The data uses the API's field names, so the JSON reads like a Calculation.
func TestFieldNames(t *testing.T) {
	data, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "user_id", "expression", "canonical", "result", "exact", "angle_unit", "precision", "created_at", "steps"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, data)
		}
	}
	if len(m) != 10 {
		t.Errorf("got %d fields: %s", len(m), data)
	}
	step, _ := m["steps"].([]any)[0].(map[string]any)
	if len(step) != 3 || step["text"] != "1 / 3" || step["value"] == nil || step["exact"] != false {
		t.Errorf("step: %v", step)
	}
}

// An event from before steps were recorded decodes with none, and no steps are not sent.
func TestWithoutSteps(t *testing.T) {
	data := []byte(`{"id":"019ad9c4-5f0e-7b3a-9c41-0d2e6f1a8b77","user_id":"user-1","expression":"1","canonical":"1","result":"1","exact":true,"angle_unit":"degrees","precision":34,"created_at":"2026-12-03T10:00:00Z"}`)
	_, ev, err := Decode(Attributes(uuid.NewV7(), TypeCalculationPerformed), data)
	if err != nil {
		t.Fatal(err)
	}
	if c := ev.(CalculationPerformed); c.Steps != nil {
		t.Errorf("steps %v, want none", c.Steps)
	}
	none := sample()
	none.Steps = nil
	out, _ := Encode(none)
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["steps"]; ok {
		t.Errorf("no steps encode as %s", out)
	}
}

func TestUnknownFieldsAreIgnored(t *testing.T) {
	data := []byte(`{"id":"019ad9c4-5f0e-7b3a-9c41-0d2e6f1a8b77","user_id":"user-1","expression":"1","canonical":"1","result":"1","exact":true,"angle_unit":"degrees","precision":34,"created_at":"2026-12-03T10:00:00Z","added_later":1}`)
	if _, _, err := Decode(Attributes(uuid.NewV7(), TypeCalculationPerformed), data); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownType(t *testing.T) {
	data, _ := Encode(sample())
	for _, typ := range []string{"", "CalculationDeleted"} {
		_, _, err := Decode(Attributes(uuid.NewV7(), typ), data)
		if !errors.Is(err, ErrUnknownType) {
			t.Errorf("type %q: got %v, want ErrUnknownType", typ, err)
		}
	}
}

func TestMalformed(t *testing.T) {
	good, _ := Encode(sample())
	attrs := Attributes(uuid.NewV7(), TypeCalculationPerformed)
	noUser := sample()
	noUser.UserID = ""
	anonymous, _ := Encode(noUser)
	noPrecision := sample()
	noPrecision.Precision = 0
	badPrecision, _ := Encode(noPrecision)

	for name, tc := range map[string]struct {
		attrs map[string]string
		data  []byte
	}{
		"no event id":     {map[string]string{AttrType: TypeCalculationPerformed}, good},
		"bad event id":    {map[string]string{AttrType: TypeCalculationPerformed, AttrEventID: "x"}, good},
		"not JSON":        {attrs, []byte("{")},
		"empty":           {attrs, nil},
		"trailing data":   {attrs, append(append([]byte{}, good...), []byte(" {}")...)},
		"wrong type":      {attrs, []byte(`{"id":1}`)},
		"bad calc id":     {attrs, []byte(`{"id":"nope"}`)},
		"missing fields":  {attrs, []byte(`{}`)},
		"out of contract": {attrs, badPrecision},
		"no user":         {attrs, anonymous},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Decode(tc.attrs, tc.data)
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("got %v, want ErrMalformed", err)
			}
		})
	}
}

func TestConfigChanged(t *testing.T) {
	want := ConfigChanged{Version: 3, Settings: map[string]string{"log_level": "debug"}}
	data, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"version":3,"settings":{"log_level":"debug"}}` {
		t.Errorf("data %s", data)
	}
	eventID := uuid.NewV7()
	_, ev, err := Decode(Attributes(eventID, TypeConfigChanged), data)
	if got, ok := ev.(ConfigChanged); err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, %v", ev, err)
	}
	for _, bad := range []string{`{"version":0,"settings":{}}`, `{"version":1}`, `{"version":"1","settings":{}}`} {
		if _, _, err := Decode(Attributes(eventID, TypeConfigChanged), []byte(bad)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", bad, err)
		}
	}
}

func TestDeadLetterNames(t *testing.T) {
	if got := DeadLetterTopic("a-sub"); got != "a-sub-dead" {
		t.Errorf("DeadLetterTopic = %q", got)
	}
	if got := DeadLetterSubscription("a-sub"); got != "deadletter-a-sub-dead" {
		t.Errorf("DeadLetterSubscription = %q", got)
	}
}
