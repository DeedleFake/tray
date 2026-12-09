---
name: verify-menu-sync
description: Model-check that a desktop tray host's copy of a deedles.dev/tray menu ends up matching the app's Menu after any mix of AddChild, Remove, AppendChild, MoveBefore, and SetProps calls racing with the host's GetLayout, GetGroupProperties, and AboutToShow calls, for three hosts: the GNOME AppIndicator extension with its menu open, the same extension with its menu closed, and Plasma's libdbusmenuqt. Uses a TLA+ model whose code facts are read from menu.go, menuitem.go, dbusmenu.go, and item.go. Use when a change touches updateLayout, emitPropertiesUpdated, Menu.revision, Menu.dirty, a Menu or MenuItem method that changes the menu, GetLayout, buildLayout, GetGroupProperties, AboutToShow, claimReplies, reply, sendReply, the connection options in New, or the godbus version, or when running /verify-menu-sync.
---

# Verify menu sync

A tray host never reads the app's `Menu` directly. It keeps its own copy, built from `GetLayout` and `GetGroupProperties` replies and patched by `LayoutUpdated` and `ItemsPropertiesUpdated` signals. The model in `model/MenuSync.tla` checks that the copy ends up matching the menu whenever the host's menu is open and nothing is in flight, and that the signals the item sends carry what a host needs. TLC, the TLA+ model checker, tries every order of app calls, signals, replies, and menu opens and closes within the bounds below, including a menu change that lands right after `GetLayout` or `GetGroupProperties` reads the menu. Tests only cover the orders someone wrote down.

The tree itself (`Menu.nodes`, parents, children, cycles) belongs to `verify-menu-tree`. The full-layout cache, `Menu.dirty`, and `AboutToShowGroup` belong to `verify-layout-cache`. How one call gets its reply belongs to `verify-menu-replies`. This skill takes those as given and checks what a host sees.

The model has three hosts, each checked in its own TLC run:

- `gnome-open`: the GNOME AppIndicator extension's `DBusClient` (`dbusMenu.js` in ubuntu/gnome-shell-extension-appindicator) with its menu open. `LayoutUpdated` cancels any layout update in flight and calls `GetLayout(0, -1)`. `ItemsPropertiesUpdated` patches items it already has. A `GetLayout` reply replaces its copy, properties included, and it calls `GetGroupProperties` for the items new to it.
- `gnome-closed`: the same client, starting with its menu closed. While closed with a non-empty root, it only flags `LayoutUpdated` and `ItemsPropertiesUpdated`. Opening refetches the layout if flagged, else every known item's properties, and calls `AboutToShow(0)`, which requests a layout when it returns true.
- `qt`: Plasma's libdbusmenuqt `DBusMenuImporter` for the root menu. Opening calls `AboutToShow(0)`. A true reply, or an empty menu, puts the root in `m_idsRefreshedByAboutToShow` and refreshes it. The next `LayoutUpdated` for the root only takes it out of that set. Other `LayoutUpdated` signals refresh. A refresh is modeled as `GetLayout(0, -1)`, which can only help the host converge.

## Run it

From the repo root:

```bash
.cursor/skills/verify-menu-sync/scripts/check-menu-sync
```

It needs Java 11 or newer, `perl`, and `curl`. Without a system Java, `mise exec java@temurin-21 -- <command>` works. `.cursor/fv/tlc.sh` downloads `tla2tools.jar` 1.8.0 to `~/.cache/deedles-tray/` on first use and checks its sha256. If upstream replaced the prerelease jar and the check fails, compare the sha256 with the digest GitHub shows for the release asset and update `TLA_SHA256` in `tlc.sh` and in the `verify-item-lifecycle` and `verify-menu-locks` scripts. Set `TLA2TOOLS_JAR` to use another copy. The script runs once per host. All three take about 50 seconds. `HOST=qt` runs one host. `TLC_WORKERS=2` limits the cores it uses.

To check one property alone, skipping the known findings and the control runs:

```bash
HOST=gnome-open .cursor/skills/verify-menu-sync/scripts/check-menu-sync --only LayoutConverges
```

Output and counterexamples go to `.cursor/skills/verify-menu-sync/out/<host>/`, which git ignores.

## What it checks

Each property is an invariant. The convergence properties are checked whenever the host's menu is open and nothing is in flight: no signal or reply on the wire, and no call the item has not answered.

| Property | Hosts | Plain meaning | Harm when broken |
|---|---|---|---|
| `LayoutConverges` | GNOME, open and closed | Once settled with the menu open, the host shows the same items under the same parents in the same order as the app's menu. | An added item never appears, a removed one stays clickable, or a moved one shows in its old place. |
| `QtLayoutConverges` | Plasma | The same, for libdbusmenuqt. | Same as above, on Plasma. |
| `PropsConverge` | all | Once settled with the menu open, every item the host shows has the app's label and `children-display`. | The menu shows an old label, or an item with children does not open as a submenu. |
| `RevisionsIncrease` | all | Every layout change sends `LayoutUpdated` with a revision newer than every earlier one. | A host that compares the revision with the one its last `GetLayout` returned, as the dbusmenu interface describes, ignores the change and keeps the old menu. |
| `LabelChangeKeepsMenuOpen` | all | `MenuItem.SetProps` never sends `LayoutUpdated`. | GNOME rebuilds an open menu on `LayoutUpdated`, so every label change closes the menu under the user's pointer. |

## Bounds and assumptions

The script sets the bounds per host. Raise one with an environment variable when a change needs a deeper search.

- `MAX_ITEMS=3`: at most 3 items are ever created, so an item can sit under another item and move between parents.
- `MAX_OPS`: app calls into the menu API. 3 for `gnome-open` and `qt`, 2 for `gnome-closed`, whose deferred signals multiply the states. A move takes three calls, so the closed host does not see one.
- `MAX_LABEL=2`: each item's label changes at most once after it is created.
- `MAX_OPENS`: times the host opens its menu. 2 for `gnome-closed`, 1 for `qt`. `gnome-open` starts open and stays open.
- The host's calls are not bounded. Each `LayoutUpdated` starts at most one.

The model assumes these, and the script stops with `MODEL STALE` when the code no longer matches one of them:

- Every method that changes the menu takes `Menu.m` first and emits its signals before it unlocks, so each method is one step.
- `GetLayout` holds `Menu.m` while it builds the layout.
- `buildLayout` copies every property into the reply, whatever names the host asked for.
- `updateLayout` emits one `LayoutUpdated` per node it is given.
- `getParent` returns the `Menu` when `item.parent == 0`.
- `AboutToShow` replies whether the id is in `menu.dirty`.
- `AboutToShow` sends its reply before its `LayoutUpdated`.

These are assumptions the script cannot read from the code:

- godbus serves each call on its own goroutine. `claimReplies` makes `GetLayout`, `GetGroupProperties`, and `AboutToShow` write their reply before they unlock `Menu.m`. `verify-menu-replies` checks the handoff itself.
- All messages from the item reach the host in the order the item sent them, as D-Bus guarantees for one connection.
- The hosts behave as described above. The GNOME code is `_onSignal`, `_onPropertiesUpdated`, `_layoutUpdateUpdateAsync`, `_doLayoutUpdate`, `_requestProperties`, and the menu open handler in `dbusMenu.js`. The Plasma code is `slotLayoutUpdated`, `slotAboutToShowDBusCallFinished`, and `refresh` in libdbusmenuqt's `dbusmenuimporter.cpp`.
- Every item gets a label when it is created. Other properties change the same way a label does.
- Only the root menu is modeled for Plasma. Submenus go through the same importer code with their own id.

## Read the result

- `PASS` lists every property that held in every reachable state for that host.
- `FAIL <property>` means a new break. Open the `.out` file it names. Its `State N:` lines are the steps, and the variables under each step show what changed.
- `PASS  <property> fails with <fact>=<value>, as it must` is a control run. It forces one code fact to its broken value, so it shows the model still sees what that fact prevents. A `FAIL` on a control means the model lost that path, and a pass of the main run no longer says anything about it.
- `KNOWN FINDING still present` is expected for a property listed in `KNOWN_FINDINGS` in the script. The check exits 0 when only those fail with the live code facts, and each listed property holds when its fix constant is set.
- `FIXED? <property> now passes` means the live code facts no longer make the model find a listed break. Confirm the fix in the code with a test, then remove the entry from `KNOWN_FINDINGS` and from Findings below. The check exits 1 until you do.
- `MODEL STALE` means one of the assumptions above no longer matches the code. See the next section.
- `TOOL ERROR` means TLC did not finish. Read the `.out` file. It is usually a model syntax or type error.

Read every result with the `/statechart` skill. It turns a violation into its shortest path in plain words. On a pass it draws how the host's copy moves between states.

## Real bug or modeling error

The script prints `code facts` first. Each is a model constant read from the code by a regex in `scripts/check-menu-sync`.

| Constant | TRUE when the code has | Property that fails when it flips |
|---|---|---|
| `LateReply` | not all of these: `New` connects with `dbus.WithIncomingInterceptor(claimReplies)`, `claimReplies` sets `dbus.FlagNoReplyExpected \| flagReplyOwed`, `sendReply` calls `conn.Send`, `GetLayout` and `GetGroupProperties` end with a top-level `return reply2(menu.item.conn, call, ...` and `return reply(menu.item.conn, call, ...`, and `AboutToShow` calls `sendReply(menu.item.conn, call, hdrSigBool, ...` under `menu.m.RLock`. FALSE is correct. | `PropsConverge` when TRUE |
| `RevisionBumps` | `menu.revision++` in `updateLayout` before the loop that emits `LayoutUpdated` | `RevisionsIncrease` |
| `AddChildSignalsLayout` | an unconditional call to `updateLayout` in both `Menu.AddChild` and `MenuItem.AddChild` | `LayoutConverges` |
| `RemoveSignalsLayout` | an unconditional call to `updateLayout` in `MenuItem.Remove` | `LayoutConverges` |
| `AppendSignalsLayout` | an unconditional call to `updateLayout` in `appendChild` | `LayoutConverges` |
| `MoveBeforeSignalsLayout` | an unconditional call to `updateLayout` in `MenuItem.MoveBefore` | `LayoutConverges` |
| `SetPropsSignalsProps` | an unconditional call to `emitPropertiesUpdated` in `MenuItem.SetProps` | `PropsConverge` |
| `SetPropsSignalsLayout` | any call to `updateLayout` in `MenuItem.SetProps`. FALSE is correct. | `LabelChangeKeepsMenuOpen` when TRUE |
| `ShowFollowsWithLayout` | `AboutToShow` emits `LayoutUpdated(menu.revision, id)` for a known node when it replies true or the node has no children. TRUE is the current code. | `QtLayoutConverges` when FALSE |
| `ShowAlwaysFollows` | that emit is under `if node != nil` alone, so it follows every reply. FALSE on the current code. | `QtLayoutConverges` stays broken while FALSE, see Findings |
| `RemoveLeavesOrphans`, `RemovedKeepsParent`, `ParentMustBeLive`, `RestoreRemovedToNodes`, `RejectCycleMoves` | the tree rules `verify-menu-tree` checks on the real code. They only shape which trees this model reaches. | none here |

An unconditional call is a statement at the top level of the method body, one tab deep. A call moved under an `if` turns the fact FALSE, and the model then treats the method as never sending the signal. When a condition is intended, model it as its own action instead of trusting the FALSE.

When a check fails or says `MODEL STALE`, compare the facts and assumptions with a run on `master`:

1. A fact flipped, and the change meant to remove that signal or bump, or to fix a known finding. The failure, or the `FIXED?` line, is real. Report the counterexample in the code's words.
2. A fact flipped or an assumption broke by accident, for example after a rename or a reformat. Fix the regex so it matches the same code and rerun.
3. An assumption broke on purpose, for example `GetLayout` no longer locks `Menu.m` or `buildLayout` starts honoring `propertyNames`. Change the matching step in the model, update the assumption and its regex, and rerun. Never loosen a property to make it pass.
4. No fact changed, but a property fails. The change altered a step the model describes. Find the action in the table below, compare it with the new code, and update the model to match.

A new method that changes the menu has no fact and no action. Model it before trusting a pass.

## Where the model comes from

| Model action | Code |
|---|---|
| `AddChild(Root)` | `Menu.AddChild`: `newItem`, `applyProps`, `updateLayout(menu)`, the child's `emitPropertiesUpdated`, `setChildren` |
| `AddChild(p)` | `MenuItem.AddChild`: `setChildren`, `updateLayout(item)`, the child's `emitPropertiesUpdated`, then the parent's `children-display` |
| `SetLabel` | `MenuItem.SetProps(MenuItemLabel(...))`: `applyProps`, `emitPropertiesUpdated` |
| `RemoveItem` | `MenuItem.Remove`: the parent's `setChildren`, `removeSubtree`, `updateLayout(parent)`, the parent's `children-display` |
| `AppendChild`, `MoveBefore` | `appendChild` and `MenuItem.MoveBefore`, including a rejected move under the item or a descendant |
| `Serve` of a layout call | `dbusmenu.GetLayout` under `Menu.m`, through `buildLayout` and `buildChildren`, which clear the walked ids from `Menu.dirty`, then `reply2` |
| `Serve` of a props call | `dbusmenu.GetGroupProperties` under `Menu.m`, then `reply` |
| `Serve` of a show call | `dbusmenu.AboutToShow` under `Menu.m`: `sendReply` with whether the root is in `Menu.dirty`, then `LayoutUpdated(rev, 0)` when `ShowFollow` holds |
| `Reply` | only with `LateReply`: godbus `handleCall` writing the reply after the method returns |
| `Host` | the signal and reply handlers of the chosen host, listed under assumptions |
| `HostOpens`, `HostCloses` | the user opening and closing the menu on `gnome-closed` and `qt` |

## Break tests

| Mutation | Fails |
|---|---|
| `updateLayout` drops `menu.revision++` | `RevisionsIncrease` on every host |
| `Menu.AddChild` drops its `updateLayout(menu)` call | `LayoutConverges` on both GNOME hosts, and `QtLayoutConverges` even with its fix on |
| `MenuItem.SetProps` drops its `emitPropertiesUpdated` call | `PropsConverge` on every host |
| `AboutToShow` drops its `LayoutUpdated` emit | `QtLayoutConverges` even with `ShowAlwaysFollows` TRUE |

## Findings

GNOME, open and closed, passes every property. Plasma has one known finding, narrower than the one an earlier run found.

The earlier finding: libdbusmenuqt drops the first `LayoutUpdated` for a menu after `AboutToShow` returns true or the menu was empty, because it expects that signal to answer its own refresh. The tray sent none, so a real change could be the one it dropped. `AboutToShow` now emits `LayoutUpdated(id)` after its reply when it replies true or the node has no children. The control with `ShowFollowsWithLayout` FALSE shows the old path, and `TestAboutToShowFollowsWithLayout` checks the signal on a real bus. The emit is conditional because GNOME refetches the whole layout on every `LayoutUpdated` and rebuilds each submenu item from its `children-display`, so an emit after every `AboutToShow` would close a GNOME submenu as it opens.

**`QtLayoutConverges`: Plasma can still miss a change when its menu is empty but the tray's is not.** libdbusmenuqt checks its own copy for emptiness. `Menu.dirty` is shared by every caller, so an earlier `GetLayout` can clear it before Plasma has a layout. TLC's shortest path, in the code's words:

1. Plasma opens the menu and calls `AboutToShow(0)`. Before the tray serves it, the app adds an item, and Plasma's `GetLayout(0, -1)` for that change is served first, which takes the root out of `Menu.dirty`.
2. `AboutToShow(0)` returns false, and the root has a child, so the tray sends no `LayoutUpdated`.
3. Plasma has not applied the `GetLayout` reply yet, so its menu is empty. It marks the root in `m_idsRefreshedByAboutToShow` and refreshes.
4. The app removes the item. Plasma applies the refresh, then takes 0 out of `m_idsRefreshedByAboutToShow` on the remove's `LayoutUpdated` and does nothing else. It shows the removed item until the layout changes again.

The same can happen when a new importer opens a menu whose `Menu.dirty` another caller already cleared, for example after plasmashell restarts. The fix the model checks, `ShowAlwaysFollows`, emits after every `AboutToShow`, which costs GNOME the submenu rebuild described above. The code is not changed for it here.

The control run with `LateReply` TRUE shows what `GetLayout` and `GetGroupProperties` writing their own reply prevents: a `GetGroupProperties` reply read before a `SetProps` but written after its `ItemsPropertiesUpdated`, so the host applies the newer label and then the older one. `TestSetPropsBeforeUnwrittenReply` checks the real order on a bus.

## Keep it in step with the code

Sync commit: `6b63b4d` (the model was last confirmed to describe the covered code at this commit)

Covered code:

- `menu.go`: `Menu.updateLayout`, `Menu.revision`, `Menu.lock`, `Menu.setChildren`, `Menu.dirty`
- `menuitem.go`: `Menu.AddChild`, `MenuItem.AddChild`, `MenuItem.Remove`, `removeSubtree`, `appendChild`, `MenuItem.MoveBefore`, `MenuItem.SetProps`, `MenuItem.emitPropertiesUpdated`, `MenuItem.setChildren`, `MenuItem.getParent`
- `dbusmenu.go`: `GetLayout`, `buildLayout`, `buildChildren`, `GetGroupProperties`, `AboutToShow`, `claimReplies`, `reply`, `reply2`, `sendReply`
- `item.go`: `New`, for the connection options
- `go.mod`: the `github.com/godbus/dbus/v5` version, for `handleCall`

The script prints the covered files that changed since the sync commit. After you confirm that the model still describes the code at a newer commit, move the sync commit forward to it. Never move it without that check.
