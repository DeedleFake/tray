---
name: verify-layout-cache
description: Explore every sequence of deedles.dev/tray menu calls and host GetLayout calls up to a bound against the real code, and check that the full-layout cache (Menu.layoutCache, layoutCacheValid), the dirty set behind AboutToShow and AboutToShowGroup, and Menu.revision never let a host see or keep a stale menu. Use when a change touches GetLayout, buildLayout, buildChildren, layoutCache, layoutCacheValid, Menu.dirty, AboutToShow, AboutToShowGroup, updateLayout, applyProps, emitPropertiesUpdated, emitChildrenDisplayUpdated, or Menu.revision, or when running /verify-layout-cache.
---

# Verify layout cache

`GetLayout(0, -1)` can answer from `Menu.layoutCache` instead of walking the tree, as long as `layoutCacheValid` is set and `Menu.dirty` is empty. `Menu.dirty` also answers `AboutToShow(id)`: it holds the ids whose submenu changed since a `GetLayout` reply last carried it, so a host knows whether to refetch before it opens that submenu. `Menu.revision` goes up with every layout change. The harness in `harness/fv_layoutcache_test.go` runs menu changes and host `GetLayout` calls in every order up to the bound, on the real code, and after every call compares the cache, each reply, and each `AboutToShow` answer with a layout it builds itself from the tree.

This is a bounded exhaustive search over the real code. It covers one goroutine. Signal delivery to a real host and races with it belong to `verify-menu-sync`.

## Run it

From the repo root:

```bash
.cursor/skills/verify-layout-cache/scripts/check-layout-cache
```

It needs the Go version in `go.mod`. `.cursor/fv/fv-harness` adds `.cursor/fv/fv_explore_test.go` and this skill's harness to the package with `go test -overlay`, so `go test ./...` never builds them. A run takes about 25 seconds. To check one property alone:

```bash
.cursor/skills/verify-layout-cache/scripts/check-layout-cache --only NoMissedRefresh
```

Output goes to `.cursor/skills/verify-layout-cache/out/`, which git ignores.

## What it checks

| Property | Kind | Plain meaning | Harm when broken |
|---|---|---|---|
| `CacheHitIsFresh` | state | Whenever `GetLayout(0, -1)` would answer from the cache, the cache equals a fresh layout of the tree. | The host builds its whole menu from an old layout: a label, an added item, or a removal never shows. |
| `GetLayoutIsFresh` | step | Every `GetLayout(id, depth)` reply equals a fresh layout of the tree at that depth. | Same as above, for any id and depth. |
| `NoMissedRefresh` | state | If a submenu changed since a reply last carried it, `AboutToShow(id)` is true. | Plasma and other hosts that trust `AboutToShow` open the submenu with its old items or labels. |
| `AboutToShowGroupAcceptsRoot` | state | `AboutToShowGroup([0])` answers for the root like `AboutToShow(0)` and does not list 0 in `invalid`. | The host asks about the root, gets 0 back as invalid, and may skip a refresh. |
| `AboutToShowGroupMatchesAboutToShow` | state | For the root, every held item, and an id never handed out, `AboutToShowGroup` gives the same answer as `AboutToShow` per id, and lists exactly the ids missing from `Menu.nodes` as invalid. | The batched call and the single call disagree, so a host's choice of call changes what it shows. |
| `LayoutChangeBumpsRevision` | step | A call that changes any `children` list changes `Menu.revision`, and `SetProps` of a label does not. | A host that compares revisions ignores a real change, or refetches the layout on every label change. |
| `NoPanic` | built in | No call panics. | The app crashes from a call the API allows. |

## Bounds

- `MAX_DEPTH=6`: sequences of up to 6 calls.
- At most 3 items. App calls: `AddChild` on the menu or a held item, `Remove`, `SetProps(MenuItemLabel(...))` with two labels, `AppendChild`, and `MoveBefore`.
- Host calls: `GetLayout(0, d)` for depth -1, 1, and 0, and `GetLayout(id, 1)` and `GetLayout(id, 0)` for each held item. Depth 1 is what libdbusmenu-qt asks for when it opens a submenu.

The default run explores 18,317 distinct states and checks about 90,000 calls. A state is the tree plus, per id, the submenu the host last fetched. Raise `MAX_DEPTH` with an environment variable for a deeper search.

## Read the result

- `PASS` lists every property that held after every call.
- `FAIL <property>` gives the shortest call sequence that breaks it, written as Go calls and host calls, with the cached or returned layout next to the fresh one.
- `KNOWN FINDING still present` and `FIXED?` work as in the other harness skills. There are no known findings.
- `TOOL ERROR` means the harness did not build or did not finish. Read `out/run.out`.

The fresh layout in the harness is built from the tree and `item.props` with no cache, so it does not share code with `buildLayout`. When a property fails, either the code lets a stale answer out or the change made a new answer correct. Only in the second case change the property, and say why.

## Break tests

| Mutation | Fails |
|---|---|
| `applyProps` stops clearing `layoutCacheValid` | `CacheHitIsFresh` |
| `emitPropertiesUpdated` stops adding the parent to `Menu.dirty` | `NoMissedRefresh` |
| `AboutToShowGroup` drops its `id != 0` case, so the root is looked up in `Menu.nodes` | `AboutToShowGroupAcceptsRoot`, `AboutToShowGroupMatchesAboutToShow` |
| `updateLayout` drops `menu.revision++` | `LayoutChangeBumpsRevision` |

`NoPanic` comes from the shared explorer in `.cursor/fv/fv_explore_test.go`. It fails in `verify-values-and-handlers` when `Activate` drops its nil-handler check.

## Findings

None. Every property holds in these bounds on the current code.

## Keep it in step with the code

Sync commit: `6b63b4d` (the harness was last confirmed to cover the code at this commit)

Covered code:

- `dbusmenu.go`: `GetLayout`, `buildLayout`, `buildChildren`, `AboutToShow`, `AboutToShowGroup`
- `menu.go`: `Menu.layoutCache`, `Menu.layoutCacheValid`, `Menu.dirty`, `Menu.revision`, `Menu.updateLayout`, `Menu.setChildren`
- `menuitem.go`: `applyProps`, `emitPropertiesUpdated`, `emitChildrenDisplayUpdated`, `MenuItem.setChildren`, `MenuItem.Remove`, `removeSubtree`, `appendChild`, `MenuItem.MoveBefore`

The script prints the covered files that changed since the sync commit. A new way to change the tree or read the layout is not explored until you add it to the harness. After you confirm the harness still covers the code at a newer commit, move the sync commit forward.
