---
name: verify-item-lifecycle
description: Model-check that deedles.dev/tray's Item lifecycle closes the bus connection when New fails after connecting, never calls RegisterStatusNotifierItem before the item and menu are exported, tears the connection down on Close, stays registered if the StatusNotifierWatcher disappears and comes back or another watcher is still up, and joins its watcher goroutine on Close, using a TLA+ model whose code facts are read from item.go, menu.go, and statusnotifieritem.go. Use when a change touches New, initProtoData, export, exportProps, exportIntrospect, createMenu, Menu.export, SetProps, emit, Close, the StatusNotifierItem host methods, watcher registration, watchWatcher, serveWatcherWatch, onWatcherNameOwnerChanged, watcherDone, watcherWG, or the connection options in New, or when running /verify-item-lifecycle.
---

# Verify item lifecycle

`New` opens a session bus connection, takes a name, exports the item and its menu, may emit property signals, and only then registers with a StatusNotifierWatcher. After a successful register, `watchWatcher` adds a `NameOwnerChanged` match for both watcher names and starts `serveWatcherWatch`, which re-registers when a watcher name gets a new owner. `Close` closes `watcherDone`, closes the connection, and waits for that goroutine. The model in `model/ItemLifecycle.tla` checks that a failed `New` does not leave the connection or a requested name open, that registration never starts before the exports, that `Close` tears the connection down and joins the goroutine, and that a live item stays registered while a watcher is up, including after the watcher that accepted it disappears and comes back. TLC, the TLA+ model checker, tries every order of those steps within the bounds below. Tests only cover the orders someone wrote down.

## Run it

From the repo root:

```bash
.cursor/skills/verify-item-lifecycle/scripts/check-item-lifecycle
```

It needs Java 11 or newer, `perl`, and `curl`. Without a system Java, `mise exec java@temurin-21 -- <command>` works. The first run downloads `tla2tools.jar` 1.8.0 to `~/.cache/deedles-tray/` and checks its sha256 (`28db9aefb82351b746c3d87cfab58a9c82ae704ebcc9ee7544b79e68462d6f1b`, the digest GitHub currently shows for the v1.8.0 asset). 1.8.0 is a prerelease, and upstream sometimes replaces its jar. If a fresh download fails the check, compare its sha256 with the digest GitHub shows for the release asset, then update `TLA_SHA256` in this skill's script, in `verify-menu-locks`'s script, and in `.cursor/fv/tlc.sh`, which the other TLA+ skills share. All of them use the same cache path. Set `TLA2TOOLS_JAR` to use another copy. A run takes a few seconds. `TLC_WORKERS=2` limits the cores it uses. Formal checks are not part of CI. Run the script locally after changing the covered code.

To check one property alone, skipping the known findings and the control runs:

```bash
.cursor/skills/verify-item-lifecycle/scripts/check-item-lifecycle --only ExportBeforeRegister
```

Output and counterexamples go to `.cursor/skills/verify-item-lifecycle/out/`, which git ignores.

Read every TLC result with the pstack `/statechart` skill. It shows each invariant violation as its shortest path in plain words, and when the check passes it draws how the system moves between states.

## What it checks

Each property is an invariant over every reachable state.

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `FailedNewClosesConn` | If `New` returns an error after `ConnectSessionBus` succeeded, the session bus connection is closed and no well-known or unique name is still held. | The caller never gets an `*Item`, so it cannot call `Close`. The process keeps a session bus connection and may keep `org.freedesktop.StatusNotifierItem-<pid>-<n>`, and a half-exported item can stay on the bus. |
| `ExportBeforeRegister` | `RegisterStatusNotifierItem` is never called before the StatusNotifierItem interfaces, properties, and introspect data, and the dbusmenu, are exported. | A watcher or host finds the item, then looks up `/StatusNotifierItem` or `/StatusNotifierMenu` and finds nothing. |
| `CloseTearsDown` | After `Close()`, the bus connection is closed and no requested name is still held. | `Close` returns, the caller thinks the item is gone, and the name and icon stay on the bus. |
| `RegisteredSurvivesWatcherRestart` | When the watcher that accepted the item is on the bus, a live `Item` is in that watcher's registered list, including after that watcher has disappeared and come back. The only allowed gap is a `NameOwnerChanged` the goroutine has queued but not handled yet. | The tray icon vanishes when the watcher restarts and never comes back, even though the process is still running. Known finding, see below. |
| `StillRegisteredWhileAnyWatcherUp` | While either watcher name is on the bus, a live `Item` is registered with one that is up, after every watcher change the item was watching for. | The icon is gone while a watcher that would show it is running. Known finding, see below. |
| `CloseJoinsWatch` | `Close` returns only after `serveWatcherWatch` has exited. | A handler re-registers after `Close`, or the goroutine leaks. |
| `NoDeadlock` | Every state has a next step. Terminal states take a no-op `Done` step. | Not a product bug by itself; it means the model got stuck and a pass of the other properties no longer covers every path. |

`TypeOK` always runs with them.

## Bounds and assumptions

The script sets the bounds. Raise one with an environment variable when a change needs a deeper search.

- `MAX_PROP_SETS=1`: at most one `SetProps` after `New` returns.
- `MAX_HOST_CALLS=1`: at most one host call among `Activate`, `SecondaryActivate`, `ContextMenu`, and `Scroll`.
- `MAX_RESTARTS=1`: the watcher that accepted the item can disappear once and come back once, at any point from the register until `Close` returns.

The model starts with every combination of the two watcher names being on the bus or not, then runs one `New`. Watchers do not appear or disappear before the register. From the register on, including the window before `watchWatcher` adds its match, the watcher that accepted the item can drop and return. The other watcher, if it was also up, stays as it was.

The model assumes these, and the script stops with `MODEL STALE` when the code no longer matches one of them:

- `New` connects with `dbus.ConnectSessionBus(dbus.WithIncomingInterceptor(claimMenuReplies))`.
- `initProtoData` treats a failed `RequestName` as non-fatal, falls back to `item.conn.Names()[0]`, and returns nil.
- `export` tries `org.freedesktop.StatusNotifierWatcher` then `org.kde.StatusNotifierWatcher`, keeps the first success, and returns an error only if both fail.
- `createMenu` calls `Menu.export`.
- `watchWatcher` adds a `NameOwnerChanged` match per watcher name and starts `serveWatcherWatch`, and `New` calls it after `export`.
- `serveWatcherWatch` exits on `watcherDone` and handles each signal in turn, and the handler returns once `watcherDone` is closed.
- `Close` closes `watcherDone`, and does so before any `conn.Close`.

These are assumptions the script cannot read from the code:

- `ConnectSessionBus` is the only step that opens the connection, and `conn.Close()` releases every name the connection owned.
- A failed `conn.Export`, `prop.Export`, `createMenu`, or initial `SetProps` can happen after the connection is up, so each of those steps has a failure action.
- `initProtoData` cannot fail `New`. A `RequestName` error only chooses the unique name.
- Exporting both StatusNotifierItem interfaces is one step, and `createMenu` (dbusmenu methods, properties, and introspect) is one step. A failure part way through either call still takes the failure action.
- The initial `SetProps` in `export` emits at least one property signal, as it does when the caller passes a dirty property such as an ID or icon. Registration has not happened yet, so those signals can leave the item before any watcher knows about it.
- Host method calls run only after `New` returns. Behavior of `SetProps`, host methods, or a second `Close` after `Close` is undefined in the docs and is not modeled.
- When the watcher that accepted the item disappears, its replacement starts with an empty registered list.
- The bus delivers a `NameOwnerChanged` only once the match is added. One sent before that is never delivered, so the model records it as missed.
- A queued signal is handled as its own step, `HandleOwnerChange`, so the model covers a watcher change while the handler is still running and a `Close` that races with the handler.

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a new break. Open the `.out` file it names. Its `State N:` lines are the steps, and the variables under each step show what changed.
- `KNOWN FINDING still present` is expected for each entry in `KNOWN_FINDINGS` in the script. The check exits 0 when only those fail, and each one holds with its fix constant TRUE.
- `FIXED? <property> now passes` means the model no longer finds that break with the fact FALSE, or the code fact for the fix is already TRUE. Confirm the fix in the code with a test, since a code fact can flip without the bug being gone. Then remove the entry from `KNOWN_FINDINGS` in the script and from Findings below. The check exits 1 until you do.
- `PASS  ExportBeforeRegister fails with RegisterAfterExport FALSE, as it must`, `PASS  CloseTearsDown fails with CloseCallsConnClose FALSE, as it must`, `PASS  RegisteredSurvivesWatcherRestart fails with ReregistersOnWatcherRestart FALSE, as it must`, and `PASS  CloseJoinsWatch fails with CloseWaitsForWatch FALSE, as it must` are the control runs. They force those facts FALSE whatever the code says, so they show the model still finds those breaks. A `FAIL` on any of them means the model lost that path, and a pass of the main run no longer says anything about it.
- `MODEL STALE` means one of the assumptions above no longer matches the code. See the next section.
- `TOOL ERROR` means TLC did not finish. Read the `.out` file. It is usually a model syntax or type error.

## Real bug or modeling error

The script prints `code facts` first. Each is a model constant read from the code by a regex in `scripts/check-item-lifecycle`.

| Constant | TRUE when the code has | Property that fails when it flips |
|---|---|---|
| `NewClosesConnOnErr` | a close-on-error `defer` after `ConnectSessionBus` in `New`, or both post-connect error returns (`initProtoData` and `export`) calling `item.Close`, `item.conn.Close`, or `conn.Close` before they return. TRUE is the current code. | `FailedNewClosesConn` when FALSE |
| `RegisterAfterExport` | `export` calls `createMenu`, then `SetProps`, then `registerWithWatchers`, `registerWithWatchers` calls `RegisterStatusNotifierItem`, and `export` does not register before `createMenu` | `ExportBeforeRegister` when FALSE |
| `CloseCallsConnClose` | `Item.Close` calls `item.conn.Close()` | `CloseTearsDown` when FALSE |
| `ReregistersOnWatcherRestart` | `watcherOwnerMatch` matches `NameOwnerChanged`, and `onWatcherNameOwnerChanged` calls `registerWithWatchers`. TRUE is the current code. | `RegisteredSurvivesWatcherRestart` when FALSE |
| `WatchBeforeRegister` | `New` calls `watchWatcher` before `export`, or `export` calls it before `registerWithWatchers`. FALSE on the current code. | `RegisteredSurvivesWatcherRestart` |
| `ReregistersOnWatcherLoss` | `onWatcherNameOwnerChanged` does not return early on an empty new owner, so losing a watcher also re-registers. FALSE on the current code. | `StillRegisteredWhileAnyWatcherUp` |
| `CloseWaitsForWatch` | `Close` calls `item.watcherWG.Wait()`. TRUE is the current code. | `CloseJoinsWatch` when FALSE |

When a check fails or says `MODEL STALE`, compare the facts and assumptions with a run on `master`:

1. A fact flipped, and the change meant to add or remove that close, reorder, or re-register. The failure, or the `FIXED?` line, is real. Report the counterexample in the code's words, or update `KNOWN_FINDINGS` and Findings after confirming the fix with a test.
2. A fact flipped or an assumption broke by accident, for example after a rename or a reformat. Fix the regex so it matches the same code and rerun.
3. An assumption broke on purpose, for example `RequestName` became fatal or the watcher names changed. The model no longer describes the code. Change the matching step in the model, update the assumption and its regex, and rerun. Never loosen a property to make it pass.
4. No fact changed, but a property fails. The change altered a step the model describes. Find the action in the table below, compare it with the new code, and update the model to match.

A new way for `New` to fail after connecting, or a new path that re-registers with a watcher, has no fact and no action until you model it. Model it before trusting a pass.

## Where the model comes from

| Model action | Code |
|---|---|
| `ConnectOK`, `ConnectFail` | `New`: `dbus.ConnectSessionBus(dbus.WithIncomingInterceptor(claimMenuReplies))` |
| `RequestWellKnown`, `RequestFallback` | `initProtoData`: `RequestName`, or the fallback to `item.conn.Names()[0]` |
| `ExportIfacesOK`, `ExportIfacesFail` | `export`: `conn.Export` of both StatusNotifierItem interfaces |
| `ExportPropsOK`, `ExportPropsFail` | `exportProps` |
| `ExportIntrospectOK`, `ExportIntrospectFail` | `exportIntrospect` |
| `CreateMenuOK`, `CreateMenuFail` | `createMenu` → `Menu.export` of dbusmenu methods, properties, and introspect |
| `InitSetPropsOK`, `InitSetPropsFail` | the initial `SetProps` in `export`, which may emit property signals before registration |
| `RegisterFDWins`, `RegisterKDEWins`, `RegisterBothMiss` | `registerWithWatchers`, called from `export` after the initial `SetProps` |
| `WatchOK`, `WatchFail` | `watchWatcher` in `New` after `export`: the matches and the goroutine, or an `AddMatchSignal` error and `New`'s deferred `Close` |
| `FinishEarlyReg` | only with `RegisterAfterExport` FALSE: `New` finishes after a successful early register and the later export steps |
| `AppSetProps` | `Item.SetProps` and `emit` after `New` returns |
| `HostActivate`, `HostSecondaryActivate`, `HostContextMenu`, `HostScroll` | `statusnotifieritem.go` methods, which call the `Handler` if one is set |
| `WatcherDrops`, `WatcherReturns` | the watcher that accepted the item leaving the bus and its name being claimed again, each queuing a `NameOwnerChanged` when the match is on |
| `HandleOwnerChange` | `serveWatcherWatch` running `onWatcherNameOwnerChanged`: nothing when `watcherDone` is closed, else `registerWithWatchers` |
| `WatchExit` | `serveWatcherWatch` returning on `watcherDone` |
| `CloseItem` | `Item.Close`: `close(watcherDone)`, `RemoveSignal`, `conn.Close()` |
| `CloseReturns` | `Item.Close`: `watcherWG.Wait()`, then return |
| `Done` | no further product step; keeps terminal states from deadlocking the check |

The model leaves out a second `New` on the same process, `ReleaseName` without `Close`, and hosts other than a StatusNotifierWatcher that already accepted the item.

## Findings

The main run holds `FailedNewClosesConn`, `ExportBeforeRegister`, `CloseTearsDown`, `CloseJoinsWatch`, and `NoDeadlock`. Two properties are known findings. Both are narrow and leave the icon missing until the app restarts or another watcher change happens. The code is not changed here.

**`RegisteredSurvivesWatcherRestart`: a watcher restart between the register and `watchWatcher` is missed.** `New` registers inside `export` and only adds the `NameOwnerChanged` match afterward. TLC's shortest path, in the code's words:

1. `New` connects, takes its name, exports everything, and `registerWithWatchers` registers with `org.freedesktop.StatusNotifierWatcher`.
2. That watcher leaves the bus and its name is claimed again. The replacement's list is empty. The bus sends `NameOwnerChanged`, but the item has no match yet, so it never arrives.
3. `watchWatcher` adds the match. `New` returns a live `Item` that no watcher lists, and nothing re-registers it.

The fix the model checks, `WatchBeforeRegister`, starts the watch before the first register.

**`StillRegisteredWhileAnyWatcherUp`: losing the accepting watcher does not fall back to the other one.** With both watcher names up, the item registers with the freedesktop watcher. When that watcher leaves, `onWatcherNameOwnerChanged` returns early on the empty new owner, so the item stays registered nowhere while `org.kde.StatusNotifierWatcher` is still running. TLC's shortest path: `New` succeeds and registers with freedesktop, `watchWatcher` adds the match, then the freedesktop watcher drops with kde still up. On most desktops one process owns both names and they leave together, which makes this rare. The fix the model checks, `ReregistersOnWatcherLoss`, calls `registerWithWatchers` on a loss too.

`TestFailedNewClosesConn`, `TestItemReregistersWhenWatcherRestarts`, and `TestCloseStopsWatcherWatch` check the paths that hold on a real bus.

## Break tests

| Mutation | Fails |
|---|---|
| `New`'s deferred `item.Close()` removed | `FailedNewClosesConn` |
| `Close` stops calling `conn.Close()` | `CloseTearsDown` |
| `Close` drops `watcherWG.Wait()` | `CloseJoinsWatch` |
| the handler stops calling `registerWithWatchers` | `RegisteredSurvivesWatcherRestart` and `StillRegisteredWhileAnyWatcherUp`, with their fixes on |
| `export` registers before `createMenu` | `ExportBeforeRegister` |

## Keep it in step with the code

Sync commit: `22acd23` (the model was last confirmed to describe the covered code at this commit)

Covered code:

- `item.go`: `New`, `initProtoData`, `export`, `registerWithWatchers`, `watchWatcher`, `watcherOwnerMatch`, `serveWatcherWatch`, `onWatcherNameOwnerChanged`, `exportProps`, `exportIntrospect`, `SetProps`, `emit`, `Close`, `getName`
- `menu.go`: `createMenu`, `Menu.export`, `Menu.exportProps`, `Menu.exportIntrospect`
- `statusnotifieritem.go`: `ContextMenu`, `Activate`, `SecondaryActivate`, `Scroll`

The script prints the covered files that changed since the sync commit. After you confirm that the model still describes the code at a newer commit, move the sync commit forward to it. Never move it without that check.
