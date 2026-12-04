# One calculation

Status: **built**. Prose: [architecture](../architecture.md#one-calculation).

```mermaid
sequenceDiagram
  title The request: answered once the outbox row is stored
  participant C as client
  participant G as gateway
  participant K as calculate
  participant DB as Postgres (schema calculate)

  C->>G: POST /v1/calculations
  break body outside the public contract
    G-->>C: 400, 413 or 415 problem
  end
  G->>K: POST /v1/calculations<br/>(calculate contract, X-Request-Id)
  break bad field or expression
    K-->>G: 400, or 422 with position
    G-->>C: the same problem
  end
  K->>DB: one transaction:<br/>insert outbox row
  break insert fails
    K-->>G: 500 problem, no event
    G-->>C: 500 problem
  end
  K-->>G: 201 calculation
  G-->>C: 201, Location
```

```mermaid
sequenceDiagram
  title The event: outbox to history, at least once
  participant R as relay (in calculate)
  participant DB as Postgres
  participant P as Pub/Sub
  participant H as history

  loop every 500 ms
    R->>DB: lock up to 100 outbox rows
    R->>P: publish CalculationPerformed
    alt accepted
      R->>DB: delete the row
    else Pub/Sub down
      R->>DB: roll back, row stays
    end
  end
  P->>H: deliver, in any order, maybe twice
  alt new event id
    H->>DB: one transaction: event id<br/>+ history entry
    H-->>P: ack
  else known event id
    H-->>P: ack, nothing written
  else database down
    H-->>P: nack, redelivered later
  end
```

A message that cannot be decoded is logged at error level and acked; the dead-letter service is **planned**.
Each service writes one access line per request and `history` one line per message.
