// Package events holds the Pub/Sub events, encoded as JSON, and the names of
// their topic, subscription and message attributes.
package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"uuid"
)

// Pub/Sub names.
const (
	Topic               = "calculations"
	HistorySubscription = "history-calculations"
	// GameSubscription is the game service's subscription to Topic (ADR 0008).
	GameSubscription = "game-calculations"
	// ConfigTopic carries ConfigChanged. Each service that reads settings has
	// one subscription to it, made by infrastructure (ADR 0010).
	ConfigTopic = "config-changed"

	AttrEventID = "event_id"
	AttrType    = "type"
)

// SettingsSubscription is the subscription of service to ConfigTopic.
func SettingsSubscription(service string) string { return ConfigTopic + "-" + service }

// DeadLetterTopic is the topic Pub/Sub forwards a message to after its fifth
// failed delivery on the subscription sub (ADR 0011).
func DeadLetterTopic(sub string) string { return sub + "-dead" }

// DeadLetterSubscription is the subscription the deadletter service reads
// DeadLetterTopic(sub) through; it has no dead-letter policy.
func DeadLetterSubscription(sub string) string { return "deadletter-" + DeadLetterTopic(sub) }

// Type attributes of the events.
const (
	TypeCalculationPerformed = "CalculationPerformed"
	TypeConfigChanged        = "ConfigChanged"
)

// Event is implemented by every event struct.
type Event interface {
	EventType() string
}

// CalculationPerformed is a calculation, with the API's field names; ID is the
// calculation id and UserID the sub of the user who made it. Steps is absent
// in events from before steps were recorded, and when there are none.
type CalculationPerformed struct {
	ID         uuid.UUID `json:"id"`
	UserID     string    `json:"user_id"`
	Expression string    `json:"expression"`
	Canonical  string    `json:"canonical"`
	Result     string    `json:"result"`
	Exact      bool      `json:"exact"`
	AngleUnit  string    `json:"angle_unit"`
	Precision  int32     `json:"precision"`
	CreatedAt  time.Time `json:"created_at"`
	Steps      []Step    `json:"steps,omitempty"`
}

// Step is one evaluated sub-expression, as the API's CalculationStep.
type Step struct {
	Text  string `json:"text"`
	Value string `json:"value"`
	Exact bool   `json:"exact"`
}

// EventType implements Event.
func (CalculationPerformed) EventType() string { return TypeCalculationPerformed }

func (e CalculationPerformed) validate() error {
	switch {
	case e.ID == uuid.Nil():
		return errors.New("id is missing")
	case e.UserID == "":
		return errors.New("user_id is missing")
	case e.Result == "":
		return errors.New("result is missing")
	case e.AngleUnit != "radians" && e.AngleUnit != "degrees":
		return fmt.Errorf("angle_unit %q is neither radians nor degrees", e.AngleUnit)
	case e.Precision < 1 || e.Precision > 100:
		return fmt.Errorf("precision %d is outside 1 to 100", e.Precision)
	case e.CreatedAt.IsZero():
		return errors.New("created_at is missing")
	}
	return nil
}

// ConfigChanged is a new version of the runtime settings: the version and the
// whole snapshot, every key of the catalogue with its value as a string.
// Versions rise by one with each change, so a consumer applies one only when
// it is newer than the one it holds.
type ConfigChanged struct {
	Version  int64             `json:"version"`
	Settings map[string]string `json:"settings"`
}

// EventType implements Event.
func (ConfigChanged) EventType() string { return TypeConfigChanged }

func (e ConfigChanged) validate() error {
	switch {
	case e.Version < 1:
		return fmt.Errorf("version %d is not positive", e.Version)
	case e.Settings == nil:
		return errors.New("settings is missing")
	}
	return nil
}

// Errors wrapped by Decode; such a message can never be processed.
var (
	ErrUnknownType = errors.New("unknown event type")
	ErrMalformed   = errors.New("malformed event")
)

// Encode returns the message data of e.
func Encode(e Event) ([]byte, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", e.EventType(), err)
	}
	return b, nil
}

// Attributes returns the message attributes of an event.
func Attributes(eventID uuid.UUID, eventType string) map[string]string {
	return map[string]string{AttrEventID: eventID.String(), AttrType: eventType}
}

// Decode returns the event id and the event, as a value such as CalculationPerformed or ConfigChanged.
func Decode(attrs map[string]string, data []byte) (uuid.UUID, Event, error) {
	id, err := uuid.Parse(attrs[AttrEventID])
	if err != nil || id == uuid.Nil() {
		return uuid.Nil(), nil, fmt.Errorf("%w: attribute %s is not a UUID", ErrMalformed, AttrEventID)
	}
	switch t := attrs[AttrType]; t {
	case TypeCalculationPerformed:
		var e CalculationPerformed
		if err := decodeJSON(data, &e); err != nil {
			return id, nil, fmt.Errorf("%w: %s: %w", ErrMalformed, t, err)
		}
		if err := e.validate(); err != nil {
			return id, nil, fmt.Errorf("%w: %s: %w", ErrMalformed, t, err)
		}
		return id, e, nil
	case TypeConfigChanged:
		var e ConfigChanged
		if err := decodeJSON(data, &e); err != nil {
			return id, nil, fmt.Errorf("%w: %s: %w", ErrMalformed, t, err)
		}
		if err := e.validate(); err != nil {
			return id, nil, fmt.Errorf("%w: %s: %w", ErrMalformed, t, err)
		}
		return id, e, nil
	default:
		return id, nil, fmt.Errorf("%w: %q", ErrUnknownType, t)
	}
}

// decodeJSON ignores unknown members, since fields are added to events over time.
func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("data follows the JSON object")
	}
	return nil
}
