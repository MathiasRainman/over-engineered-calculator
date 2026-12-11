# One calculation

Status: **built**. Prose: [architecture](../architecture.md#one-calculation).

```mermaid
sequenceDiagram
  title The request: answered once the outbox row is stored
  participant C as client
  participant G as gateway
  participant K as calculate
  participant DB as Postgres (schema calculate)

  C->>G: POST /v1/calculations,<br/>bearer token or none
  break body outside the public contract, or a bad token
    G-->>C: 400, 413 or 415 problem, or 401 for the token
  end
  G->>K: POST /v1/calculations<br/>(calculate contract, X-Request-Id, the token)
  K->>K: check the token again
  break bad field or expression
    K-->>G: 400, or 422 with position
    G-->>C: the same problem
  end
  K->>K: evaluate, keeping each step
  opt logged in
    K->>DB: one transaction: insert outbox row<br/>(result, steps, user id)
  end
  break insert fails
    K-->>G: 500 problem, no event
    G-->>C: 500 problem
  end
  K-->>G: 201 calculation with its steps
  G-->>C: 201, with Location when logged in
```

```mermaid
sequenceDiagram
  title The event: outbox to history and game, at least once
  participant R as relay (in calculate)
  participant DB as Postgres
  participant P as Pub/Sub
  participant H as history
  participant M as game
  participant D as deadletter

  loop every 500 ms
    R->>DB: lock up to 100 due rows (retry_at passed)
    R->>P: publish CalculationPerformed
    alt accepted
      R->>DB: delete the row
    else Pub/Sub refuses a row
      R->>DB: defer that row with a backoff (up to a minute),<br/>stop the batch, commit the deletes so far
    end
  end
  P->>H: deliver on history-calculations,<br/>in any order, maybe twice
  alt new event id, newer than the user's clear
    H->>DB: one transaction: event id<br/>+ history entry with steps
    H-->>P: ack
  else known event id
    H-->>P: ack, nothing written
  else made at or before the user's last clear
    H-->>P: ack, nothing written
  else database down, or a message that cannot be decoded
    H-->>P: nack, redelivered 10 s to 10 min later
  end
  P->>M: the same event on game-calculations,<br/>with the same rules: event id, one transaction, ack or nack
  opt fifth delivery not acked, on either subscription
    P->>D: the message, on history-calculations-dead<br/>or game-calculations-dead
    D->>DB: store it once, for an operator to replay
  end
```

An anonymous calculation is answered and writes no event. The token checks are
in [login and tokens](login.md), the dead-letter rules in
[dead letters](../architecture.md#dead-letters).
Each service writes one access line per request; `history` and `game` one line per message.
The whole path of an event, with the replay, is in [event flow](event-flow.md).
