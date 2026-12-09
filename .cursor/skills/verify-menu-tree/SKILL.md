---
name: verify-menu-tree
description: Explore every sequence of deedles.dev/tray menu tree calls up to a bound against the real Menu and MenuItem code, and check that Menu.nodes, Menu.children, each item's parent and children, and children-display stay well formed, including calls on a *MenuItem the app still holds after Remove and moves that would create a cycle. Use when a change touches Menu.AddChild, MenuItem.AddChild, Remove, removeSubtree, AppendChild, appendChild, MoveBefore, setChildren, getParent, getChildren, isAncestor, RequestActivation, or Menu.nodes, or when running /verify-menu-tree.
---

# Verify menu tree

The menu tree is the state behind every menu a host draws: `Menu.nodes` maps ids to live items, `Menu.children` lists the root's children, and each `MenuItem` keeps a `parent` id, a `children` list, and a `children-display` property. The harness in `harness/fv_menutree_test.go` calls the real API in every order up to the bound, starting from a fresh menu each time, and checks the tree after every call. It keeps the `*MenuItem` pointers the app was given, so it also calls methods on items that were already removed, and it tries every `AppendChild` and `MoveBefore`, including ones that would put an item under itself.

This is a bounded exhaustive search over the real code, not a model. Nothing here can drift from the code the way a model can, but it only sees what one goroutine can do. Races between these calls and the host belong to `verify-menu-sync` and `verify-menu-locks`.

## Run it

From the repo root:

```bash
.cursor/skills/verify-menu-tree/scripts/check-menu-tree
```

It needs the Go version in `go.mod`. `.cursor/fv/fv-harness` adds `.cursor/fv/fv_explore_test.go` and this skill's harness to the package with `go test -overlay`, so `go test ./...` never builds them. A run takes about 10 seconds. To check one property alone:

```bash
.cursor/skills/verify-menu-tree/scripts/check-menu-tree --only Acyclic
```

Output goes to `.cursor/skills/verify-menu-tree/out/`, which git ignores.

## What it checks

State properties hold after every call. Step properties look at one call with the tree before and after it.

| Property | Kind | Plain meaning | Harm when broken |
|---|---|---|---|
| `NodesReachable` | state | Every id in `Menu.nodes` is reachable from the root through live `children` lists. | A child of a removed item stays in `Menu.nodes` but is not in the tree the host can walk. |
| `NoDanglingChildIDs` | state | Every id in a live `children` list is in `Menu.nodes`. | `GetLayout` skips the id, so the host and the in-memory tree disagree about what is a child. |
| `RemovedHasNoParent` | state | A removed item has `getParent() == nil`. | Later calls on the held pointer run as if the item were still in the tree. |
| `Acyclic` | state | Walking `parent` ids from any live item reaches the root. | `buildLayout` recurses until the stack overflows. |
| `ParentChildAgree` | state | A live item's parent lists it exactly once. | The item shows twice, or `Remove` leaves it behind in one list. |
| `ChildrenDisplayMatchesChildren` | state | An item with children has `children-display` `submenu` in the typed field and in `props`; a childless one has neither. | A host does not open the item as a submenu, or shows an empty one. |
| `RemovedIsInert` | step | A call on a removed item changes nothing, sends nothing, and `AddChild` returns no child. | A removed item comes back, or the host gets signals about an id it was told is gone. |
| `CycleMoveRejected` | step | `AppendChild` and `MoveBefore` refuse a move under the item itself or a descendant, and leave the tree unchanged. | The cycle detaches the moved subtree from the root. |
| `RemovedNotActivated` | step | `RequestActivation` on a removed item sends no `ItemActivationRequested`. | The host is asked to activate an id it no longer has. Known finding, see below. |
| `NoPanic` | built in | No call panics. | The app crashes from a call the API allows. |

`Acyclic` and `CycleMoveRejected` walk `parent` ids with the harness's own helper, not the code's `isAncestor`, so a broken `isAncestor` cannot hide its own bug.

## Bounds

- `MAX_DEPTH=7`: sequences of up to 7 calls.
- `MAX_ITEMS=3`: at most 3 items are created, so an item can sit two levels deep and move between parents.
- Calls: `AddChild` on the menu or any held item, `Remove`, `SetProps(MenuItemLabel(...))` with two labels, `RequestActivation`, `AppendChild` on the menu or any held item, and `MoveBefore` of any held item before any other.

The default run explores 1,696 distinct states and checks about 32,000 calls. Two states are the same when they have the same tree and labels. Raise `MAX_DEPTH` or `MAX_ITEMS` with environment variables when a change needs a deeper search; `FV_TIMEOUT` raises the 10 minute test timeout.

## Read the result

- `PASS` lists every property that held after every call.
- `FAIL <property>` gives the shortest call sequence that breaks it, written as Go calls (`i1, _ := menu.AddChild(...)`), and what was wrong.
- `KNOWN FINDING still present` is expected for a property in the harness's `Known` map. The check exits 0 when only those fail.
- `FIXED? <property> now holds` means a known finding no longer reproduces. Confirm the fix with a test, then remove it from `Known` and from Findings below. The check exits 1 until you do.
- `TOOL ERROR` means the harness did not build or did not finish. Read `out/run.out`.

When a property fails, decide whether the code or the harness is wrong. The harness's property functions say what the tree must look like; they do not copy the code. If a change makes a new shape correct, for example items that may appear under two parents, change the property and say why in the commit. Never loosen a property only to make it pass.

## Break tests

Each property but `NoPanic` was shown to fail on a real mutation of the line it guards:

| Mutation | Fails |
|---|---|
| `getParent` stops checking `Menu.nodes` | `RemovedHasNoParent` |
| `MenuItem.AddChild` drops its `Menu.nodes` check on the receiver | `NodesReachable`, `ParentChildAgree`, `RemovedIsInert` |
| `Remove` stops taking the item out of its parent's children | `NoDanglingChildIDs` |
| `appendChild` drops its `isAncestor` guard | `NodesReachable`, `Acyclic`, `CycleMoveRejected` |
| `removeSubtree` stops recursing into children | `NodesReachable`, `ParentChildAgree` |
| `MenuItem.setChildren` stops setting `item.childrenDisplay` | `ChildrenDisplayMatchesChildren` |

`NoPanic` comes from the shared explorer in `.cursor/fv/fv_explore_test.go`. It fails in `verify-values-and-handlers` when `Activate` drops its nil-handler check.

## Findings

`RemovedNotActivated` is a known finding. `RequestActivation` takes no lock and does not look the item up in `Menu.nodes`, so a held pointer to a removed item still sends the signal:

```go
i1, _ := menu.AddChild(MenuItemLabel("a"))
i1.Remove()
i1.RequestActivation(0) // sends ItemActivationRequested(1, 0)
```

The harm is low. A host that no longer has id 1 ignores the request. The fix is for `RequestActivation` to return early when `getParent()` is nil.

## Keep it in step with the code

Sync commit: `22acd23` (the harness was last confirmed to cover the code at this commit)

Covered code:

- `menuitem.go`: `Menu.AddChild`, `MenuItem.AddChild`, `MenuItem.Remove`, `removeSubtree`, `Menu.AppendChild`, `MenuItem.AppendChild`, `appendChild`, `MenuItem.MoveBefore`, `MenuItem.setChildren`, `MenuItem.getParent`, `MenuItem.getChildren`, `isAncestor`, `MenuItem.RequestActivation`, `Menu.newItem`
- `menu.go`: `Menu.nodes`, `Menu.children`, `Menu.setChildren`

The script prints the covered files that changed since the sync commit. A new method that changes the tree is not explored until you add it to `Enabled` and `Apply` in the harness. After you confirm the harness still covers the code at a newer commit, move the sync commit forward.
