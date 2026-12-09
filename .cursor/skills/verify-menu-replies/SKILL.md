---
name: verify-menu-replies
description: Model-check how deedles.dev/tray answers one D-Bus method call through the claimReplies handoff, where godbus's incoming interceptor marks GetLayout, GetGroupProperties, GetProperty, AboutToShow, and Properties.Get and GetAll calls so the method writes its own reply under its lock, using a TLA+ model whose code facts are read from dbusmenu.go, a go/ast check of the replying methods, and the godbus source in the module cache. Checks that every call gets at most one answer, exactly one when the caller waits, none when it opted out, and that a reply always reaches the host before signals from later changes. Use when a change touches claimReplies, flagReplyOwed, replyingMethods, addMethodsTakingMessage, reply, reply2, sendReply, a *dbusmenu, *menuPropsStore, or *itemPropsStore method that takes a dbus.Message, the stores' commit, the connection options in New, or the godbus version, or when running /verify-menu-replies.
---

# Verify menu replies

godbus answers a method call after the method returns, on its own goroutine. For `GetLayout`, `GetGroupProperties`, `GetProperty`, and `Properties.Get` and `GetAll` that is too late: a `SetProps` that runs between the return and the reply sends its `ItemsPropertiesUpdated` or `PropertiesChanged` first, and the host then applies the older reply over it. `AboutToShow` has to send its reply before the `LayoutUpdated` that follows it. So the tray hands those replies off. `claimReplies`, the connection's incoming interceptor, looks the call's path and member up in `replyingMethods`, every exported method that takes a `dbus.Message` on the dbusmenu object and on both `Properties` objects, and checks the interface against the one that method is on. It then sets `FlagNoReplyExpected` and the tray's own `flagReplyOwed` before godbus dispatches the call. godbus skips its success reply, and the method writes the reply itself with `reply`, `reply2`, or `sendReply` while it still holds its lock: `Menu.m` for the dbusmenu methods and the store's `mu` for `Get` and `GetAll`.

The model in `model/MenuReplies.tla` covers one call, chosen from every combination of path, interface, member, the caller's `FlagNoReplyExpected`, and outcome (success, method error, or decode error), racing with `SetProps` calls that take the same lock and emit. One abstract lock stands for `Menu.m` or a store's `mu`, depending on the call. TLC, the TLA+ model checker, tries every order.

## Run it

From the repo root:

```bash
.cursor/skills/verify-menu-replies/scripts/check-menu-replies
```

It needs Java 11 or newer, Go, `perl`, and `curl`. Without a system Java, `mise exec java@temurin-21 -- <command>` works. `.cursor/fv/tlc.sh` downloads `tla2tools.jar` 1.8.0 to `~/.cache/deedles-tray/` on first use and checks its sha256. If upstream replaced the prerelease jar and the check fails, compare the sha256 with the digest GitHub shows for the release asset and update `TLA_SHA256` in `tlc.sh` and in the `verify-item-lifecycle` and `verify-menu-locks` scripts. Set `TLA2TOOLS_JAR` to use another copy. A run takes about 7 seconds. `TLC_WORKERS=2` limits the cores it uses.

To check one property alone, skipping the control runs:

```bash
.cursor/skills/verify-menu-replies/scripts/check-menu-replies --only ReplyPrecedesLaterSignals
```

Output and counterexamples go to `.cursor/skills/verify-menu-replies/out/`, which git ignores. Read every result with the `/statechart` skill.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `AtMostOneAnswer` | No call gets two answers. | The host gets an unexpected reply. Strict bus clients drop the connection. |
| `ExactlyOneAnswerWhenExpected` | A caller that waits for an answer gets exactly one, reply or error. | The host's call hangs until its timeout, and its menu stays empty or old meanwhile. |
| `NoReplyWhenCallerOptedOut` | A caller that set `FlagNoReplyExpected` gets no success reply. godbus still sends errors whatever the flags say, which is its behavior. | Wasted traffic, and a reply nobody reads. |
| `ReplyPrecedesLaterSignals` | The reply to a replying method is on the bus before every signal from a `SetProps` that took the method's lock after the method did: `ItemsPropertiesUpdated` under `Menu.m`, `PropertiesChanged` under a store's `mu`. | The host applies the older reply over the newer signal and shows a stale label until it changes again. |

## Bounds and assumptions

- `MAX_WRITES=2`: two `SetProps` calls race with the call.
- The call is any one of 108 combinations: path `/StatusNotifierMenu` or `/StatusNotifierItem`; interface dbusmenu, absent, or `org.freedesktop.DBus.Properties`; member a replying dbusmenu method, another dbusmenu method, or `Get` (standing for `Get` and `GetAll`, which reply themselves on both paths); caller flag set or not; and the outcome.

The script stops with `MODEL STALE` when one of these no longer matches the code:

- `New` connects with `dbus.WithIncomingInterceptor(claimReplies)`.
- `replyingMethods` is built by `addMethodsTakingMessage` from every exported method that takes a `dbus.Message` on `*dbusmenu` (menu path, dbusmenu interface), `*menuPropsStore` (menu path, `Properties`), and `*itemPropsStore` (item path, `Properties`).
- godbus sends decode and method errors with `sendError`, which ignores the flags.
- `SetProps` emits `ItemsPropertiesUpdated` while it holds `Menu.m`.
- Both stores' `commit` emits `PropertiesChanged` while it holds `p.mu`.

The model assumes, without a check, that messages from one connection reach the host in the order they were written, as D-Bus guarantees, and that `conn.Send` returns after the message is written.

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a new break. Open the `.out` file it names. Its `State N:` lines are the steps.
- `PASS  <property> fails with <fact>=FALSE, as it must` is a control run. It forces one code fact FALSE, so it shows the model still sees what that fact prevents. A `FAIL` on a control means the model lost that path, and a pass of the main run says nothing about it.
- `MODEL STALE` means one of the assumptions above no longer matches the code.
- `TOOL ERROR` means TLC did not finish. Read the `.out` file.

## Real bug or modeling error

The script prints `replying methods` and then `code facts`. Each fact is a model constant.

| Constant | TRUE when | Fails when FALSE |
|---|---|---|
| `ClaimSkipsNoReply` | `claimReplies` returns early when the caller set `FlagNoReplyExpected` | `NoReplyWhenCallerOptedOut` |
| `ClaimChecksMethod` | it returns unless the path and member are in `replyingMethods` | `ExactlyOneAnswerWhenExpected` |
| `ClaimChecksIface` | it returns for a present interface other than the one `replyingMethods` gives for that method | `ExactlyOneAnswerWhenExpected` |
| `ClaimSetsOwed` | it sets `FlagNoReplyExpected` and `flagReplyOwed` together | `ExactlyOneAnswerWhenExpected` |
| `SendChecksOwed` | `sendReply` returns unless `flagReplyOwed` is set, and `reply` and `reply2` send only through it | `NoReplyWhenCallerOptedOut` |
| `RepliesViaReply` | `scripts/reply-shapes` finds that every replying method's success goes through `reply`, `reply2`, or a top-level `sendReply` before the return | `ExactlyOneAnswerWhenExpected` |
| `ReplyUnderLock` | `scripts/reply-shapes` finds that every replying method takes its lock (`menu.m` or `p.mu`) and defers the unlock before any return that can succeed and before `sendReply` | `ReplyPrecedesLaterSignals` |
| `GodbusInterceptsFirst` | godbus's `conn.go` runs `inInt(msg)` before `go conn.handleCall(msg)` | `ExactlyOneAnswerWhenExpected` |
| `GodbusSuccessHonorsFlag` | godbus's `handleCall` skips the success reply when `FlagNoReplyExpected` is set | `AtMostOneAnswer` |

`scripts/reply-shapes` reads the package with `go/ast`, so it follows the methods' real return statements instead of a regex. A new replying method on one of the three receivers shows up in its list on its own. A new receiver needs an entry in its `lockFields` and an `addMethodsTakingMessage` line.

When a check fails:

1. A fact flipped, and the change meant it. The failure is real. Report the counterexample in the code's words.
2. A fact flipped by accident, for example after a rename. Fix the regex and rerun.
3. A godbus fact flipped after a godbus bump. Read the new `handleCall` and `inWorker`. If the order changed, the handoff no longer works, and the bump needs a code change, not a model change.
4. No fact changed, but a property fails. A step changed. Compare the model action with the code and update the model. Never loosen a property to make it pass.

## Where the model comes from

| Model action | Code |
|---|---|
| `Intercept` | godbus `inWorker` running `claimReplies` |
| `Dispatch` | only without `GodbusInterceptsFirst`: `go conn.handleCall(msg)` |
| `HandleCall` | godbus `handleCall`: lookup and `decodeArguments`, with errors through `sendError` |
| `CallLock`, `CallBody`, `CallUnlock` | a replying method: `menu.m.Lock` or `RLock`, or `p.mu.RLock` in `Get` and `GetAll`; its reply through `reply`, `reply2`, or `sendReply`; and the deferred unlock |
| `LateReply` | only without `ReplyUnderLock`: the reply written after the unlock |
| `GodbusReply` | godbus `handleCall` after `m.Call` returns: an error, or the success reply unless `FlagNoReplyExpected` |
| `WriterLock`, `WriterEmit` | `MenuItem.SetProps`: the menu lock, then `emitPropertiesUpdated`. For `Get`, a store's `commit`: `p.mu`, then `PropertiesChanged` |

## Break tests

| Mutation | Fails |
|---|---|
| `claimReplies` stops checking the caller's `FlagNoReplyExpected` | `NoReplyWhenCallerOptedOut` |
| `claimReplies` sets `FlagNoReplyExpected` without `flagReplyOwed` | `ExactlyOneAnswerWhenExpected` |
| `GetGroupProperties` returns its result without `reply` | `ExactlyOneAnswerWhenExpected` |
| `GetLayout` unlocks `Menu.m` before it returns | `ReplyPrecedesLaterSignals` |
| `sendReply`, `reply`, and `reply2` drop their `flagReplyOwed` checks | `NoReplyWhenCallerOptedOut` |
| `claimReplies` stops checking the interface | `ExactlyOneAnswerWhenExpected` |
| `itemPropsStore.Get` reads before taking `p.mu` | `ReplyPrecedesLaterSignals` |
| `AboutToShow` returns its result without `sendReply` | `ExactlyOneAnswerWhenExpected` |

## Findings

None. All four properties hold on the current code and godbus v5.2.4, and every control fails as it must. `TestSetPropsBeforeUnwrittenReply` and `TestPropsSetPropsBeforeUnwrittenReply` check the reply order on a real bus, and `TestRepliesOnce` checks that each replying method answers exactly once.

## Keep it in step with the code

Sync commit: `6b63b4d` (the model was last confirmed to describe the covered code at this commit)

Covered code:

- `dbusmenu.go`: `claimReplies`, `flagReplyOwed`, `replyingMethod`, `replyingMethods`, `addMethodsTakingMessage`, `reply`, `reply2`, `sendReply`, `GetLayout`, `GetGroupProperties`, `GetProperty`, `AboutToShow`
- `props.go`: `Get`, `GetAll`, and `commit` on both stores
- `item.go`: `New`, for the connection options
- `menuitem.go`: `MenuItem.SetProps`
- `go.mod`: the `github.com/godbus/dbus/v5` version, for `inWorker` and `handleCall`

The script prints the covered files that changed since the sync commit. After you confirm the model still describes the code at a newer commit, move the sync commit forward.
