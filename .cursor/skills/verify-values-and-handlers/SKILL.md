---
name: verify-values-and-handlers
description: Check deedles.dev/tray's small value domains (Status, Category, MenuStatus, TextDirection, MenuType, MenuToggleType, MenuToggleState, MenuEventID) against the StatusNotifierItem and dbusmenu specs, and explore every sequence of handler changes and host calls up to a bound against the real code to check that Activate, SecondaryActivate, ContextMenu, Scroll, Event, and EventGroup call a handler exactly when one is set and report its error. Use when a change touches those types or their constants, ItemHandler, ItemMenuHandler, MenuItemHandler, Item.Handler, getHandler, the statusNotifierItem host methods, Event, EventGroup, ItemStatus, ItemCategory, ItemMenuStatus, ItemMenuTextDirection, MenuItemToggleState, MenuItemToggleType, defaultItemState, or defaultMenuState, or when running /verify-values-and-handlers.
---

# Verify values and handlers

The API has a few small value domains, each a set of spec strings or integers, and three handler slots that are either nil or set: `Item.handler`, `Menu.handler`, and each `MenuItem.handler`. The harness in `harness/fv_values_test.go` checks the constants against the specs once, and then runs handler changes, property changes, and host calls in every order up to the bound, on the real code, checking each call's effect.

## Why there is no formal model

These are not state machines with interleavings worth model checking. A value domain is a fixed list, and a handler slot has two states, nil or set, changed by one atomic store or under one lock. A TLA+ model would restate the code's `if handler == nil` branches, and the only way to keep it honest would be to read those branches back out of the code with regexes, which checks the regex more than the code. Calling the real code exhaustively over the small domains checks the same thing with nothing to drift. The concurrent part, handlers running without the menu lock held, is checked by `verify-menu-locks` (`HandlerRunsUnlocked`).

## Run it

From the repo root:

```bash
.cursor/skills/verify-values-and-handlers/scripts/check-values-and-handlers
```

It needs the Go version in `go.mod`. `.cursor/fv/fv-harness` adds `.cursor/fv/fv_explore_test.go` and this skill's harness to the package with `go test -overlay`, so `go test ./...` never builds them. A run takes about 12 seconds. To check one property alone:

```bash
.cursor/skills/verify-values-and-handlers/scripts/check-values-and-handlers --only HandlerCalledIffSet
```

Output goes to `.cursor/skills/verify-values-and-handlers/out/`, which git ignores.

## What it checks

| Property | Kind | Plain meaning | Harm when broken |
|---|---|---|---|
| `SpecValues` | first state | Each domain's constants are exactly the spec's strings, in order: Status, Category, MenuStatus, TextDirection, MenuType, MenuToggleType, MenuEventID. `Off` and `On` are 0 and 1, `Indeterminate` is true for every other state, and `ParseVendor` accepts vendor event ids and refuses standard ones. | Hosts ignore an unknown string, so the icon status, menu type, or event never takes effect. |
| `Defaults` | first state | A new item has Status `Active` and Category `ApplicationStatus`, its menu has Status `normal` and TextDirection `ltr`, and no handler is set. | A new item hides itself, or a host shows it in the wrong section. |
| `HandlerCalledIffSet` | step | Each host call runs exactly the handlers that are set: `Activate`, `SecondaryActivate`, `ContextMenu`, and `Scroll` the item's, `Event(0)` the menu's, `Event(id)` the item's for a live id, and none for an unknown id. A handler error comes back as the call's error, and `EventGroup` lists exactly the ids whose handler failed. | A click does nothing, runs the wrong handler, panics on a nil handler, or hides a failure from the host. |
| `ItemPropSignals` | step | Setting Status, Category, or a menu property stores it and sends `PropertiesChanged` with it on each interface that carries it. Status also sends `NewStatus` once on each item interface, and nothing else does. | The host keeps the old status or category until it reloads the item. |
| `ToggleStateIndependentOfType` | step | Setting toggle-state stores it whatever the toggle-type is, and does not change the toggle-type. | The dbusmenu spec lets toggle-state carry a value for any type; tying them drops a state the app set. |
| `NoPanic` | built in | No call panics. | The app crashes from a host call. |

## Bounds

- `MAX_DEPTH=5`: sequences of up to 5 calls.
- One menu item, added with `menu.AddChild` and removed with `Remove`.
- Handler slots set to nil, a handler that succeeds, or one that fails, through `ItemHandler`, `ItemMenuHandler`, and `MenuItemHandler`.
- Toggle states `Off`, `On`, and -1, and every toggle type.
- Host calls: the four `statusNotifierItem` methods, `Event` on 0, on the item, and on an id never handed out, and `EventGroup` on all three.
- Every Status, Category, MenuStatus, and TextDirection value.

The default run explores 5,996 distinct states and checks about 59,000 calls.

## Read the result

- `PASS` lists every property that held.
- `FAIL <property>` gives the shortest call sequence that breaks it, written as Go calls and host calls.
- `KNOWN FINDING still present` and `FIXED?` work as in the other harness skills. There are no known findings.
- `TOOL ERROR` means the harness did not build or did not finish. Read `out/run.out`.

The spec strings in the harness come from the StatusNotifierItem and dbusmenu specs, not from the code. A failing `SpecValues` after a constant change is a real break unless the spec changed. A new value or handler slot is not checked until you add it to the harness.

## Break tests

| Mutation | Fails |
|---|---|
| `Activate` drops its nil-handler check | `HandlerCalledIffSet`, `NoPanic` |
| `Activate` returns nil when the handler fails | `HandlerCalledIffSet` |
| `getHandler` drops its unknown-id check | `HandlerCalledIffSet`, `NoPanic` |
| `EventGroup` stops collecting failed ids | `HandlerCalledIffSet` |
| `Passive` no longer sends `NewStatus` | `ItemPropSignals` |
| `Passive` is spelled `passive` | `SpecValues` |
| `defaultItemState` starts as `Passive` | `Defaults` |
| `setToggleState` ignores a state while the type is `NonToggleable` | `ToggleStateIndependentOfType` |

## Findings

None. Every property holds in these bounds on the current code.

The harness does not cover a typed nil handler. `ItemHandler(ActivateHandler(nil))` stores a non-nil interface that holds a nil func, so `Activate` calls it and panics. That is the usual Go typed-nil behavior, and the API cannot tell it apart from a real handler without reflection.

## Keep it in step with the code

Sync commit: `22acd23` (the harness was last confirmed to cover the code at this commit)

Covered code:

- `item.go`: `Status`, `Category`, `ItemStatus`, `ItemCategory`, `ItemHandler`, `Item.Handler`, `Item.SetProps`
- `menu.go`: `ItemMenuStatus`, `ItemMenuTextDirection`, `ItemMenuHandler`
- `menuitem.go`: `MenuType`, `MenuToggleType`, `MenuToggleState`, `Indeterminate`, `MenuItemHandler`, `MenuItemToggleState`, `MenuItemToggleType`, `setToggleState`, `setToggleType`, `vendorPropName`
- `dbusmenu.go`: `MenuStatus`, `TextDirection`, `MenuEventID`, `ParseVendor`, `getHandler`, `Event`, `EventGroup`
- `statusnotifieritem.go`: `ActivateHandler`, `ContextMenu`, `Activate`, `SecondaryActivate`, `Scroll`
- `props.go`: `defaultItemState`, `defaultMenuState`

The script prints the covered files that changed since the sync commit. After you confirm the harness still covers the code at a newer commit, move the sync commit forward.
