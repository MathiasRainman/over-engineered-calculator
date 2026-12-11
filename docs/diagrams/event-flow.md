# Event flow and dead letters

Status: **built**. Prose: [dead letters](../architecture.md#dead-letters),
[ADR 0011](../adr/0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md).

```mermaid
flowchart LR
  calc["calculate<br/>outbox relay"] -->|publish CalculationPerformed| T(["topic calculations"])
  T -->|history-calculations| H["history"]
  T -->|game-calculations| G["game"]
  H -->|"nack: 5th delivery"| DH(["history-calculations-dead"])
  G -->|"nack: 5th delivery"| DG(["game-calculations-dead"])
  DH -->|deadletter-history-calculations-dead| D["deadletter<br/>messages table"]
  DG -->|deadletter-game-calculations-dead| D
  D -->|"replay: outbox row, same transaction"| OB[("deadletter.outbox")]
  OB -->|"relay publishes to the stored source topic"| T
```

Pub/Sub forwards a message to the `-dead` topic of a subscription after the
fifth failed delivery. `deadletter` stores it once and an operator replays it:
the relay publishes it again to the topic it came from, so both `history` and
`game` receive it, and each ignores it if it already holds that event id.
A publish that fails defers its outbox row with a backoff of up to a minute; the
relay stops that batch and later polls skip the row until its `retry_at`.
`config-changed` is not dead-lettered; a service keeps its last good snapshot
and refetches every 5 minutes.
