# Runtime settings

Status: **built**. Prose: [runtime settings](../architecture.md#runtime-settings),
[ADR 0010](../adr/0010-a-config-service-and-one-way-for-settings-to-reach-services.md).

```mermaid
sequenceDiagram
  title A change: stored with its event, then sent to one replica of each service
  participant O as operator or /settings page
  participant F as config
  participant DB as Postgres (schema config)
  participant P as Pub/Sub
  participant S as a service's settings client

  O->>F: PATCH /v1/settings, bearer token
  break no token, no role, or a refused value
    F-->>O: 401, 403, or 400 naming each bad key
  end
  F->>DB: one transaction: next version,<br/>current values, outbox row
  F-->>O: 200 with the new snapshot
  loop relay in config
    F->>DB: lock outbox rows
    F->>P: publish ConfigChanged to config-changed
    F->>DB: delete the row once accepted
  end
  P->>S: deliver on config-changed-#lt;service#gt;,<br/>to one replica
  alt newer version, every value accepted
    S->>S: swap the snapshot
  else older version or a refused value
    S->>S: keep the last good snapshot,<br/>log once
  end
  S-->>P: ack
```

```mermaid
sequenceDiagram
  title A replica: first snapshot at start, then a refetch that catches what events miss
  participant S as a service's settings client
  participant P as Pub/Sub
  participant F as config

  S->>P: open config-changed-#lt;service#gt; by name
  break subscription or topic missing
    S->>S: exit
  end
  loop until an answer, at most 30 s
    S->>F: GET /v1/settings
  end
  break no answer, or the catalogue refuses a value
    S->>S: exit
  end
  S->>S: snapshot in use, code reads it on each use
  loop every 5 min
    S->>F: GET /v1/settings
    alt newer version
      S->>S: swap the snapshot
    else config down or a refused value
      S->>S: keep the last good snapshot,<br/>log once
    end
  end
```

Replicas of one service share its subscription `config-changed-<service>`: one gets the event, and the
others reach the new version at their next refetch.
