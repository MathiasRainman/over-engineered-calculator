# Data model

Status: **built**. One Postgres database, one schema per service. Each schema
also holds goose's version table, `<schema>.goose_db_version`.

```mermaid
erDiagram
  LOGIN["gateway.logins"] {
    bytea state_hash PK "sha256 of the state in the login cookie"
    text nonce
    text verifier "PKCE"
    timestamptz expires_at "10 minutes"
  }
  SESSION["gateway.sessions"] {
    bytea id_hash PK "sha256 of the session cookie"
    text user_id "the token's sub"
    text username
    bytea tokens "AES-GCM sealed, bound to id_hash"
    timestamptz access_expires_at "refresh before this"
    timestamptz expires_at "the refresh token's end"
  }
```

```mermaid
erDiagram
  OUTBOX["calculate.outbox"] {
    uuid id PK "event id, UUIDv7"
    text type "CalculationPerformed"
    jsonb payload "the calculation"
    text traceparent "the writing span; empty without one"
    timestamptz created_at "the relay sends rows in this order, id breaks ties"
  }
```

```mermaid
erDiagram
  CHANGE ||--o{ SETTING : "last set by"
  CHANGE["config.changes"] {
    bigint version PK "1, 2, ...; one change at a time"
    text changed_by "the token's sub"
    timestamptz changed_at
    jsonb settings "the keys and values of this change"
  }
  SETTING["config.settings"] {
    text key PK "a catalogue key; a missing key takes its default"
    text value
    bigint version FK
  }
  CONFIG_OUTBOX["config.outbox"] {
    uuid id PK "event id, UUIDv7"
    text type "ConfigChanged"
    jsonb payload "version and the whole snapshot"
    text traceparent "the writing span; empty without one"
    timestamptz created_at "the relay sends rows in this order, id breaks ties"
  }
```

```mermaid
erDiagram
  PROCESSED_EVENT["history.processed_events"] {
    uuid event_id PK
    timestamptz processed_at
  }
  ENTRY["history.entries"] {
    uuid id PK "calculation id, UUIDv7"
    text user_id "the token's sub; indexed with created_at and id"
    text expression "as submitted"
    text canonical
    text result "decimal string"
    boolean exact
    text angle_unit "radians or degrees"
    integer precision "1 to 100"
    timestamptz created_at "newest first"
    jsonb steps "text, value, exact per step; NULL when none"
  }
```

```mermaid
erDiagram
  PLAYER ||--o{ ACHIEVEMENT : "earns, once each"
  PLAYER["game.players"] {
    text user_id PK "the token's sub"
    text username "from the token; empty until the player opens the game"
    float8 balance_mantissa "with balance_exponent: a magnitude value; >= 0"
    float8 produced_mantissa "this run, with produced_exponent"
    float8 total_mantissa "all runs, with total_exponent; the leaderboard's order"
    float8 multiplier_mantissa "with multiplier_exponent; doubles per refactor"
    bigint refactors
    bigint presses
    bigint calculations
    jsonb owned "operator id to count"
    text_array upgrades
    timestamptz settled_at "production is paid up to here"
    timestamptz press_at "the press allowance"
    timestamptz active_at "last time the player was present"
    timestamptz bonus_at "the bonus allowance runs from here"
    timestamptz created_at
    timestamptz updated_at
  }
  ACHIEVEMENT["game.achievements"] {
    text user_id PK
    text achievement PK
    uuid event_id "the event that earned it"
    timestamptz earned_at
  }
  GAME_PROCESSED["game.processed_events"] {
    uuid event_id PK
    timestamptz processed_at
  }
```

```mermaid
erDiagram
  DEAD_LETTER["deadletter.messages"] {
    uuid id PK "UUIDv7"
    text message_id "Pub/Sub's; unique with source_subscription"
    text source_subscription "from DEAD_LETTER_SOURCES"
    text source_topic "the topic that subscription reads"
    text event_id "attribute as sent; NULL when missing"
    text type "attribute as sent; NULL when missing"
    text traceparent "attribute as sent; NULL when missing"
    integer delivery_attempts "Pub/Sub's count"
    timestamptz published_at
    timestamptz received_at "newest first, with id"
    bytea payload "never logged or listed"
    text status "dead or replayed"
    timestamptz replayed_at
    text replayed_by "the token's sub"
  }
  DL_OUTBOX["deadletter.outbox"] {
    uuid id PK "UUIDv7"
    text event_id "the dead letter's"
    text type "the dead letter's"
    text topic "the dead letter's source_topic"
    bytea payload "the dead letter's, as it arrived"
    text traceparent "the dead letter's"
    timestamptz created_at "relay order, with id"
  }
```

The current version is the highest in `config.changes`; 0 when empty.
Expired logins and sessions are deleted at each new login.
The relay deletes an outbox row once Pub/Sub accepts it.
A history event id and its entry commit in one transaction; so do a replayed dead letter and its outbox row.
A game event id, its bonus and its achievements commit in one transaction.
Dead letters are deleted 30 days after a replay, or 90 days after arrival when never replayed.
A clear deletes `history.entries` only; processed event ids stay, so a redelivery cannot bring an entry back.
