# Context Manager

`contextmgr.Manager` owns conversation, run, settlement, fork, and compaction semantics. Storage implementations provide typed heads and sequence-addressed message logs.

```text
React Agent
    |
    v
contextmgr.Manager
    |
    v
contextmgr.Store  ->  RAM | MongoDB | MySQL
```

Applications normally use one of the supported constructors:

```go
manager := ram.NewRAMContextManager()
manager, err := mongodb.NewMongoDBContextManager(mongodb.Config{
    URI:      "mongodb://localhost:27017",
    Database: "goat",
})

manager, err := mysql.NewMySQLContextManager(mysql.Config{
    DSN: "user:password@tcp(127.0.0.1:3306)/goat?parseTime=true&charset=utf8mb4",
})
```

## Manager Workflows

- `Create` creates a conversation with initial committed messages.
- `Load` returns committed history.
- `Append` adds committed messages and reopens a finalized context.
- `Replace` atomically replaces committed history while retaining pending messages and invalidating previous fork points.
- `Enqueue` adds user messages to the pending inbox.
- `CommitTurn` appends a complete turn, applies pending messages, and clears the inbox.
- `SettleRun` records a terminal run outcome and optionally appends the final answer.
- `Fork` creates a new context from the latest valid settled run snapshot. Fork points are not inherited.
- `Delete` removes a context and its stored messages.

`Store` implementations must isolate returned values, preserve ascending sequence order, and provide atomic head version checks. The RAM store is intended for tests and short-lived processes. MongoDB stores heads and messages in separate collections and creates the `{uid: 1, lane: 1, seq: 1}` message index when initialized. MySQL stores heads and messages in separate tables; `(uid, lane, seq)` is the composite primary key of the message table and supports the same range-read pattern.

## Store Contract

```go
type Store interface {
    LoadHead(context.Context, common.ContextUID) (*Head, error)
    CommitAppend(context.Context, []MessageRow, *Head, uint64) error
    ReadMessages(context.Context, common.ContextUID, Lane, uint64, uint64) ([]MessageRow, error)
    ReplaceCommitted(context.Context, common.ContextUID, []MessageRow, *Head, uint64) error
    DeleteContext(context.Context, common.ContextUID) error
}
```

`CommitAppend` atomically appends messages and publishes a new head using the expected version. An expected version of zero creates a new context; a version conflict returns `ErrCASConflict`, and a missing existing context returns `ErrContextNotFound`. `ReplaceCommitted` atomically replaces committed history while preserving pending messages. `DeleteContext` is idempotent.

The head stores committed and pending watermarks, finalization state, and the latest valid settled run metadata. `Replace` invalidates previous fork points. Message rows are addressed by context UID, lane, and sequence. Pending rows become visible to `Load` only after `CommitTurn` or a completed `SettleRun` advances the committed watermark.

MongoDB configuration supports `URI`, `Database`, `ContextCollection`, and `MessageCollection`. `Collection` remains a shorthand for the context collection; its message collection is `<collection>_messages`. MySQL accepts either a complete `DSN` or `Host`, `Port`, `User`, `Password`, and `Database`.

### DynamoDB snapshots

DynamoDB reads all pages with strong consistency. New contexts and replacements use generation-specific committed sort keys; pending keys are unchanged. Replacement stages a fresh range before conditionally publishing the head. The manager uses the optional `ReadMessagesAtHead` method to pin reads to the loaded generation. Direct store users should reload the head after creation or replacement before issuing another update.

Existing unprefixed `MSG#...` histories remain readable without a migration. **Stop old DynamoDB clients before upgrading**: they do not understand the new keys and must not access upgraded contexts. Retired ranges are cleaned up on a best-effort basis after five minutes. A process exit, ambiguous write result or cleanup failure can leave invisible rows until `DeleteContext` sweeps the partition. Do not recreate the same UID while deletion is in progress.
