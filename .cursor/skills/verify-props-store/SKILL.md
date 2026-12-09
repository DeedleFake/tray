---
name: verify-props-store
description: Model-check deedles.dev/tray's item and menu property stores (itemPropsStore and menuPropsStore in props.go) behind Item.SetProps, with concurrent SetProps calls and a host that reads properties with Get and follows PropertiesChanged and New* signals, using a TLA+ model whose code facts are read from props.go and item.go. Checks for lost updates, stale allCache reads, signals out of commit order, stale Get replies, and Gets that miss the commit a signal announced. Use when a change touches commit, Get, GetAll, all, allCache, the state snapshots, defaultItemState, defaultMenuState, Item.SetProps, or emitSignal, or when running /verify-props-store.
---

# Verify props store

`Item.SetProps` writes through two stores, one for the StatusNotifierItem properties and one for the dbusmenu properties. Each keeps an immutable snapshot in an `atomic.Pointer`. `commit` takes the store's `mu`, loads the snapshot, merges the masked fields into a new one, stores it, releases `mu`, and then emits `PropertiesChanged`. `SetProps` then emits its `New*` signals. `Get` and `GetAll` load the snapshot with no lock, and `GetAll` fills the snapshot's `allCache`, which `Get` also reads. godbus writes the `Get` reply after `Get` returns.

The model in `model/PropsStore.tla` runs two `SetProps` calls and a host's `Get` calls in every order. Both stores have the same shape, so one model covers both, and each code fact must hold for both.

## Run it

From the repo root:

```bash
.cursor/skills/verify-props-store/scripts/check-props-store
```

It needs Java 11 or newer, `perl`, and `curl`. Without a system Java, `mise exec java@temurin-21 -- <command>` works. `.cursor/fv/tlc.sh` downloads and checks `tla2tools.jar` as described in `verify-menu-replies`. A run takes about 12 seconds. `TLC_WORKERS=2` limits the cores it uses.

To check one property alone, skipping the known findings and the control runs:

```bash
.cursor/skills/verify-props-store/scripts/check-props-store --only NoLostUpdate
```

Output and counterexamples go to `.cursor/skills/verify-props-store/out/`, which git ignores. Read every result with the `/statechart` skill.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `NoLostUpdate` | Once no commit is between load and store, every field holds the value of the last commit that set it. | Two `SetProps` calls on different properties race, and one change is silently undone. |
| `GetSeesCurrentSnapshot` | A `Get` returns the stored snapshot's value, never an older snapshot's `allCache`. | The host reads an old title or icon after a change. |
| `ChangedSignalsConverge` | A host that follows `PropertiesChanged` alone ends with the stored values once every `SetProps` has finished. | Known finding, see below. |
| `GetReplyNotStale` | The host never applies a `Get` reply older than a `PropertiesChanged` it already read. | Known finding, see below. |
| `SignalGetSeesCommit` | A `Get` the host sends on a `New*` signal sees the commit that signal announced. | The host refetches on `NewIcon` and gets the old icon. |

## Bounds and assumptions

- `MAX_WRITERS=2`: two concurrent `SetProps` calls. Both set field `P`, so their signals can race. Only the second sets `Q`, so a merge from an old snapshot can drop it.
- `MAX_GETS=2`: two host `Get` calls, sent on their own or in answer to a `New*` signal. Two are needed for one to fill `allCache` and the other to read it.

The script stops with `MODEL STALE` when one of these no longer matches the code:

- `Get` and `GetAll` load the snapshot and read `allCache` from it.
- `all()` fills `allCache` from its own snapshot.
- `commit` and the getters are the only writers and readers of `state`.
- `Item.SetProps` is the only caller of `commit`.

The model assumes, without a check, that messages reach the host in the order they were written and that the host applies them in that order.

Not modeled: `ItemHandler` and `ItemMenuHandler` do not stage into `itemProps`. They store the handler while `SetProps` runs its props, before `commit`, so a host call can reach the new handler while the store still holds the old properties, and a `SetProps` that later returns an error has still swapped the handler. Neither the doc comments nor the tests promise that a handler and the other properties in one `SetProps` change together, so there is no property to check. `verify-values-and-handlers` checks that each host call runs exactly the handlers that are set.

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a new break. Open the `.out` file it names.
- `KNOWN FINDING still present` is expected for each entry in `KNOWN_FINDINGS`. The check also confirms that the property holds with the fix constant TRUE.
- `FIXED?` means a listed finding no longer reproduces, or its fix constant is already TRUE in the code. Confirm the fix with a test, then remove the entry from `KNOWN_FINDINGS` and from Findings below. The check exits 1 until you do.
- `PASS  <property> fails with <fact>=FALSE, as it must` is a control run, as in the other TLA+ skills.
- `MODEL STALE` and `TOOL ERROR` mean what they mean in the other TLA+ skills.

## Real bug or modeling error

| Constant | TRUE when | Property it guards |
|---|---|---|
| `MergeUnderLock` | both `commit` bodies lock `mu`, load, merge, store, and unlock in that order | `NoLostUpdate` |
| `StoresMerged` | both `commit` bodies store the merged snapshot | `NoLostUpdate` |
| `FreshCachePerCommit` | both `commit` bodies build a new snapshot and neither copies `allCache` into it | `GetSeesCurrentSnapshot` |
| `EmitUnderMu` | both `commit` bodies emit `PropertiesChanged` before `mu.Unlock()`. FALSE on the current code. | `ChangedSignalsConverge` |
| `RepliesOrdered` | both stores' `Get` take a `dbus.Message`, so they could write their own reply. FALSE on the current code. | `GetReplyNotStale` |
| `SignalAfterCommit` | `Item.SetProps` commits both stores before its `emitSignal` loop | `SignalGetSeesCommit` |

When a check fails, follow the same four cases as `verify-menu-replies`: an intended fact change, an accidental regex miss, an assumption that broke on purpose, or a step that changed with no fact. Never loosen a property to make it pass.

## Where the model comes from

| Model action | Code |
|---|---|
| `Lock`, `Merge`, `Store`, `Unlock`, `Emit` | `itemPropsStore.commit` and `menuPropsStore.commit` |
| `Signal`, `EarlySignal` | the `emitSignal` loop in `Item.SetProps`, after or (without `SignalAfterCommit`) before the commits |
| `HostGet`, `Load` | a host's `Get`, and `Get` loading the snapshot and its `allCache` |
| `Reply` | godbus `handleCall` writing the `Get` reply after `Get` returns |
| `HostRead` | the host applying `PropertiesChanged`, a `Get` reply, or a `New*` signal, which makes it send a `Get` |

## Break tests

| Mutation | Fails |
|---|---|
| `commit` drops `p.mu.Lock()` and `Unlock()` | `NoLostUpdate` |
| `commit` drops `p.state.Store(merged)` | `NoLostUpdate` |
| `itemPropsStore.commit` copies the old `allCache` into the merged snapshot | `GetSeesCurrentSnapshot` |
| `Item.SetProps` runs its `emitSignal` loop before the commits | `SignalGetSeesCommit` |

## Findings

Both findings are interop issues with low harm. A host shows a stale value until the next change to the same property. The code is not changed here.

**`ChangedSignalsConverge`: concurrent `SetProps` can emit `PropertiesChanged` out of commit order.** `commit` emits after it releases `mu`, so two goroutines setting the same property can send their signals in the opposite order from their commits. TLC's shortest path, in the code's words:

1. Goroutine 1 calls `SetProps(ItemTitle("1"))`. `commit` locks `mu`, merges, stores title 1, and unlocks.
2. Goroutine 2 calls `SetProps(ItemTitle("2"), ...)`. `commit` locks, merges, stores title 2, unlocks, and emits `PropertiesChanged` with title 2.
3. Goroutine 1 now emits its `PropertiesChanged` with title 1.
4. A host that follows `PropertiesChanged` shows title 1. The store holds title 2.

The fix the model checks, `EmitUnderMu`, emits before `mu.Unlock()`.

**`GetReplyNotStale`: a `Get` reply can overtake a newer `PropertiesChanged`.** godbus writes the `Get` reply after `Get` returns, with no lock. TLC's shortest path:

1. Goroutine 1 calls `SetProps` and `commit` locks `mu`.
2. The host calls `Get` for the same property. `Get` loads the old snapshot and returns, but godbus has not written the reply yet.
3. `commit` stores the new value, unlocks, and emits `PropertiesChanged` with it.
4. godbus writes the `Get` reply with the old value. The host applies the new value, then the old one.

The fix the model checks, `RepliesOrdered`, has `Get` write its own reply under `mu`, the way `verify-menu-replies` checks for the dbusmenu methods.

## Keep it in step with the code

Sync commit: `22acd23` (the model was last confirmed to describe the covered code at this commit)

Covered code:

- `props.go`: `itemPropsStore`, `menuPropsStore`, `commit`, `Get`, `GetAll`, `itemState.all`, `menuState.all`, `allCache`, `defaultItemState`, `defaultMenuState`
- `item.go`: `Item.SetProps`, `emitSignal`

The script prints the covered files that changed since the sync commit. After you confirm the model still describes the code at a newer commit, move the sync commit forward.
