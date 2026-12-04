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

func TestRoundTrip(test *testing.T) {
	want := sample()
	eventID := uuid.NewV7()
	data, err := Encode(want)
	if err != nil {
		test.Fatal(err)
	}
	attrs := Attributes(eventID, want.EventType())
	if attrs[AttrType] != "CalculationPerformed" || attrs[AttrEventID] != eventID.String() {
		test.Fatalf("attributes: %v", attrs)
	}

	gotID, ev, err := Decode(attrs, data)
	if err != nil {
		test.Fatal(err)
	}
	got, ok := ev.(CalculationPerformed)
	if gotID != eventID || !ok || !reflect.DeepEqual(got, want) {
		test.Fatalf("got %v %#v, want %v %#v", gotID, ev, eventID, want)
	}
}

// The data uses the API's field names, so the JSON reads like a Calculation.
func TestFieldNames(test *testing.T) {
	data, err := Encode(sample())
	if err != nil {
		test.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		test.Fatal(err)
	}
	for _, key := range []string{"id", "user_id", "expression", "canonical", "result", "exact", "angle_unit", "precision", "created_at", "steps"} {
		if _, ok := fields[key]; !ok {
			test.Errorf("missing %q in %s", key, data)
		}
	}
	if len(fields) != 10 {
		test.Errorf("got %d fields: %s", len(fields), data)
	}
	step, _ := fields["steps"].([]any)[0].(map[string]any)
	if len(step) != 3 || step["text"] != "1 / 3" || step["value"] == nil || step["exact"] != false {
		test.Errorf("step: %v", step)
	}
}

// An event from before steps were recorded decodes with none, and no steps are not sent.
func TestWithoutSteps(test *testing.T) {
	data := []byte(`{"id":"019ad9c4-5f0e-7b3a-9c41-0d2e6f1a8b77","user_id":"user-1","expression":"1","canonical":"1","result":"1","exact":true,"angle_unit":"degrees","precision":34,"created_at":"2026-12-03T10:00:00Z"}`)
	_, ev, err := Decode(Attributes(uuid.NewV7(), TypeCalculationPerformed), data)
	if err != nil {
		test.Fatal(err)
	}
	if event := ev.(CalculationPerformed); event.Steps != nil {
		test.Errorf("steps %v, want none", event.Steps)
	}
	none := sample()
	none.Steps = nil
	out, _ := Encode(none)
	var fields map[string]any
	if err := json.Unmarshal(out, &fields); err != nil {
		test.Fatal(err)
	}
	if _, ok := fields["steps"]; ok {
		test.Errorf("no steps encode as %s", out)
	}
}

func TestUnknownFieldsAreIgnored(test *testing.T) {
	data := []byte(`{"id":"019ad9c4-5f0e-7b3a-9c41-0d2e6f1a8b77","user_id":"user-1","expression":"1","canonical":"1","result":"1","exact":true,"angle_unit":"degrees","precision":34,"created_at":"2026-12-03T10:00:00Z","added_later":1}`)
	if _, _, err := Decode(Attributes(uuid.NewV7(), TypeCalculationPerformed), data); err != nil {
		test.Fatal(err)
	}
}

func TestUnknownType(test *testing.T) {
	data, _ := Encode(sample())
	for _, typ := range []string{"", "CalculationDeleted"} {
		_, _, err := Decode(Attributes(uuid.NewV7(), typ), data)
		if !errors.Is(err, ErrUnknownType) {
			test.Errorf("type %q: got %v, want ErrUnknownType", typ, err)
		}
	}
}

func TestMalformed(test *testing.T) {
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
		test.Run(name, func(test *testing.T) {
			_, _, err := Decode(tc.attrs, tc.data)
			if !errors.Is(err, ErrMalformed) {
				test.Fatalf("got %v, want ErrMalformed", err)
			}
		})
	}
}

func TestConfigChanged(test *testing.T) {
	want := ConfigChanged{Version: 3, Settings: map[string]string{"log_level": "debug"}}
	data, err := Encode(want)
	if err != nil {
		test.Fatal(err)
	}
	if string(data) != `{"version":3,"settings":{"log_level":"debug"}}` {
		test.Errorf("data %s", data)
	}
	eventID := uuid.NewV7()
	_, ev, err := Decode(Attributes(eventID, TypeConfigChanged), data)
	if got, ok := ev.(ConfigChanged); err != nil || !ok || !reflect.DeepEqual(got, want) {
		test.Fatalf("got %#v, %v", ev, err)
	}
	for _, bad := range []string{`{"version":0,"settings":{}}`, `{"version":1}`, `{"version":"1","settings":{}}`} {
		if _, _, err := Decode(Attributes(eventID, TypeConfigChanged), []byte(bad)); !errors.Is(err, ErrMalformed) {
			test.Errorf("%s: %v, want ErrMalformed", bad, err)
		}
	}
}

func TestDeadLetterNames(test *testing.T) {
	if got := DeadLetterTopic("a-sub"); got != "a-sub-dead" {
		test.Errorf("DeadLetterTopic = %q", got)
	}
	if got := DeadLetterSubscription("a-sub"); got != "deadletter-a-sub-dead" {
		test.Errorf("DeadLetterSubscription = %q", got)
	}
}
