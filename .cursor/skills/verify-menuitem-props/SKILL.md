---
name: verify-menuitem-props
description: Explore every sequence of deedles.dev/tray MenuItem.SetProps, AddChild, and Remove calls up to a bound against the real code, and check that each item's typed property fields, its item.props map, its cached variants, and the menu's shared propBuf stay in step, and that every ItemsPropertiesUpdated signal carries exactly what changed. Use when a change touches MenuItemProp constructors, applyProps, menuItemProps setters, item.props, snapshotVariants, variants, propBuf, buildUpdatedMap, emitPropertiesUpdated, makeMenuPropVariant, setChildren's children-display, or MenuItemIconData encoding, or when running /verify-menuitem-props.
---

# Verify menu item properties

Each `MenuItem` keeps its properties three ways: typed fields such as `label` and `enabled`, the `item.props` map that `GetLayout` and `GetGroupProperties` send, and a lazy `variants` cache built from `item.props`. `SetProps` applies its arguments through `Menu.propBuf`, a scratch value shared by every item, and then sends `ItemsPropertiesUpdated` for the properties that changed. The harness in `harness/fv_itemprops_test.go` calls `SetProps` with every argument in the table below, plus `AddChild` and `Remove`, in every order up to the bound, on the real code, and checks the three copies and the signals after every call.

This is a bounded exhaustive search over the real code. It covers one goroutine. Concurrent `SetProps` calls are serialized by the menu lock, which `verify-menu-locks` checks.

## Run it

From the repo root:

```bash
.cursor/skills/verify-menuitem-props/scripts/check-menuitem-props
```

It needs the Go version in `go.mod`. `.cursor/fv/fv-harness` adds `.cursor/fv/fv_explore_test.go` and this skill's harness to the package with `go test -overlay`, so `go test ./...` never builds them. A run takes about 15 seconds. To check one property alone:

```bash
.cursor/skills/verify-menuitem-props/scripts/check-menuitem-props --only SignalCarriesChange
```

Output goes to `.cursor/skills/verify-menuitem-props/out/`, which git ignores.

## What it checks

| Property | Kind | Plain meaning | Harm when broken |
|---|---|---|---|
| `VariantsMatchProps` | state | A filled `variants` cache equals the variants built fresh from `item.props`. | `GetLayout` and `GetGroupProperties` send an old label, icon, or toggle state. |
| `TypedFieldsMatchProps` | state | Each typed field equals `item.props[key]`, or the default when the key is absent, and `hasVendorProps` is true exactly when `item.props` has an `x-` key. | Setters compare against the wrong value, so a real change is skipped or a no-op is sent. |
| `PropBufReset` | state | After every call, `Menu.propBuf` holds no item, mask, vendor keys, or errors. | The next `SetProps`, on any item, inherits the last call's dirty bits or error. |
| `SignalCarriesChange` | step | Every property whose value changed is in an `ItemsPropertiesUpdated` row for that item, and every value a row sends equals `item.props` after the call. | The host keeps the old value, or shows a value the item does not have. |
| `NoSignalWithoutChange` | step | A `SetProps` with one setter that changes nothing sends nothing and leaves the item as it was. A handler is the exception: it is not a property. | Every no-op `SetProps`, such as one per timer tick, costs a signal and a host refresh. |
| `FailedPropIsNoop` | step | `SetProps(MenuItemIconData(...))` with an image that cannot be encoded returns an error, changes nothing, and sends nothing. | A failed call leaves a half-applied icon or tells the host about one. |
| `NoPanic` | built in | No call panics. | The app crashes from a call the API allows. |

`NoSignalWithoutChange` covers calls with one setter on purpose. `SetProps(MenuItemLabel("b"), MenuItemLabel("a"))` on an item labelled `a` sends `a` again, which is correct and harmless, and `SignalCarriesChange` still checks the value.

## Bounds

- `MAX_DEPTH=5`: sequences of up to 5 calls.
- At most 2 items. Calls: `AddChild` on the menu or the first item, `Remove`, and `SetProps` on any held item with one of: two labels, `enabled` and `visible` both ways, `type` `Separator` and `Standard`, each toggle type, toggle states `On`, `Off`, and -1, an icon name and the empty name, a shortcut and nil, a vendor property with two values, a handler and nil, a 1x1 icon, a 0x0 icon that fails to encode, and two calls with two setters each.

The default run explores 14,092 distinct states and checks about 79,000 calls. Raise `MAX_DEPTH` with an environment variable for a deeper search.

## Read the result

- `PASS` lists every property that held after every call.
- `FAIL <property>` gives the shortest call sequence that breaks it, written as Go calls, and the values that disagree.
- `KNOWN FINDING still present` and `FIXED?` work as in the other harness skills. There are no known findings.
- `TOOL ERROR` means the harness did not build or did not finish. Read `out/run.out`.

The harness builds its expected variants with `makeMenuPropVariant`, the code's own encoder for one value, so a wrong encoding of a single value is out of scope here. It does not reuse `snapshotVariants`, `buildUpdatedMap`, or `applyProps`. A new `MenuItemProp` constructor needs a row in `fvPropChoices`, and a new typed field needs a default in `fvPropDefaults` and a case in `fvTypedValue`, before a pass covers it.

## Break tests

| Mutation | Fails |
|---|---|
| `MenuItem.setChildren` stops clearing `variants` | `VariantsMatchProps` |
| `applyProps` stops clearing `variants` | `VariantsMatchProps`, `SignalCarriesChange` |
| `applyProps` stops resetting `propBuf` | `PropBufReset` |
| `MenuItemLabel` stops writing `item.props["label"]` | `TypedFieldsMatchProps`, `SignalCarriesChange` |
| `buildUpdatedMap` drops the label | `SignalCarriesChange` |
| `MenuItemIconData` keeps going after an encode error | `FailedPropIsNoop` |
| `setEnabled` drops its unchanged-value check | `NoSignalWithoutChange` |

`NoPanic` comes from the shared explorer in `.cursor/fv/fv_explore_test.go`. It fails in `verify-values-and-handlers` when `Activate` drops its nil-handler check.

## Findings

None. Every property holds in these bounds on the current code.

## Keep it in step with the code

Sync commit: `6b63b4d` (the harness was last confirmed to cover the code at this commit)

Covered code:

- `menuitem.go`: `menuItemProps` and its setters, every `MenuItem*` prop constructor, `applyProps`, `snapshotVariants`, `buildUpdatedMap`, `emitPropertiesUpdated`, `makeMenuPropVariant`, `MenuItem.SetProps`, `MenuItem.setChildren`, `Menu.newItem`, `Menu.emitUpdatedRows`
- `menu.go`: `Menu.propBuf`

The script prints the covered files that changed since the sync commit. After you confirm the harness still covers the code at a newer commit, move the sync commit forward.
