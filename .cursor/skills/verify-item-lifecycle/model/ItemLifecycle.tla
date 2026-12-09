---------------------------- MODULE ItemLifecycle ----------------------------
(***************************************************************************)
(* Item, watcher, and bus lifecycle for deedles.dev/tray.                  *)
(*                                                                         *)
(* New connects to the session bus with claimReplies, requests a           *)
(* well-known name (or falls back to the unique name), exports the         *)
(* StatusNotifierItem interfaces, properties, introspect data, and the     *)
(* dbusmenu, may emit property signals from the initial SetProps, then     *)
(* registers with org.freedesktop.StatusNotifierWatcher and, if that       *)
(* fails, org.kde.StatusNotifierWatcher. First success wins. If both       *)
(* fail, or any earlier export step fails, New returns an error and        *)
(* closes the connection. Right before the register, export subscribes to  *)
(* NameOwnerChanged for both watcher names (WatchBeforeRegister).          *)
(*                                                                         *)
(* After a successful New, the app can SetProps, the host can call         *)
(* Activate, SecondaryActivate, ContextMenu, and Scroll, the watcher that  *)
(* accepted the item can disappear and come back, and Close closes the     *)
(* connection. When a watcher name is claimed again or loses its owner,    *)
(* the current code calls registerWithWatchers again.                      *)
(*                                                                         *)
(* File references are to the repo root: item.go, menu.go, and             *)
(* statusnotifieritem.go. The constants other than the bounds are code     *)
(* facts that the check script reads from the code.                        *)
(***************************************************************************)
EXTENDS Naturals

CONSTANTS
  MaxPropSets,   \* SetProps calls after New returns
  MaxHostCalls,  \* host Activate / SecondaryActivate / ContextMenu / Scroll calls
  MaxRestarts,   \* times the watcher that accepted the item can disappear
  \* Code facts. scripts/check-item-lifecycle reads each one from the code.
  NewClosesConnOnErr,         \* New's post-connect error returns call conn.Close
  RegisterAfterExport,        \* export() registers only after interfaces, props,
                              \* introspect, menu, and the initial SetProps
  CloseCallsConnClose,        \* Item.Close returns item.conn.Close()
  ReregistersOnWatcherRestart,\* a watcher NameOwnerChanged / WatchName path
                              \* calls RegisterStatusNotifierItem again
  WatchBeforeRegister,        \* the NameOwnerChanged match is added before
                              \* RegisterStatusNotifierItem is first called
  ReregistersOnWatcherLoss,   \* the handler re-registers when a watcher name
                              \* loses its owner, not only when it gains one
  CloseWaitsForWatch          \* Close waits for the watch goroutine to exit

VARIABLES
  pc,                 \* New / Close progress
  connOpen,           \* the session bus connection is open
  nameKind,           \* none, wellknown, or unique
  exportedIfaces,     \* StatusNotifierItem methods are exported
  exportedProps,      \* item properties are exported
  exportedIntrospect, \* item introspect data is exported
  exportedMenu,       \* createMenu / Menu.export succeeded
  emittedBeforeReg,   \* initial SetProps emitted a property signal
  registerAttempted,  \* RegisterStatusNotifierItem was called
  registeredOn,       \* watcher that accepted the item: none, fd, or kde
  listed,             \* that watcher's current instance has the item
  fdUp,               \* org.freedesktop.StatusNotifierWatcher is on the bus
  kdeUp,              \* org.kde.StatusNotifierWatcher is on the bus
  restarts,           \* watcher drops so far after a successful New
  propSets,           \* SetProps calls after New returned
  hostCalls,          \* host method calls so far
  watching,           \* the NameOwnerChanged match for both watchers is on
  watchState,         \* the serveWatcherWatch goroutine: none, running,
                      \* handling (a NameOwnerChanged is queued), stopped
  doneClosed,         \* Close has closed watcherDone
  missedEvent         \* ghost: a watcher left or returned while unwatched

vars == <<
  pc, connOpen, nameKind, exportedIfaces, exportedProps,
  exportedIntrospect, exportedMenu, emittedBeforeReg, registerAttempted,
  registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls,
  watching, watchState, doneClosed, missedEvent
>>

watchVars == <<watching, watchState, doneClosed, missedEvent>>

PcOK ==
  pc \in {"start", "connected", "named", "ifaces", "props",
          "introspect", "menu", "inited", "earlyreg", "registered",
          "ready", "closing", "failed", "closed", "noconnect"}

NameOK == nameKind \in {"none", "wellknown", "unique"}

WatcherOK == registeredOn \in {"none", "fd", "kde"}

\* The item is in the current instance of the watcher that accepted it.
LiveReg ==
  \/ (listed /\ registeredOn = "fd" /\ fdUp)
  \/ (listed /\ registeredOn = "kde" /\ kdeUp)

ExportedAll ==
  exportedIfaces /\ exportedProps /\ exportedIntrospect /\ exportedMenu

(* New's error path after ConnectSessionBus. item.go New, the returns      *)
(* after initProtoData and export, and the deferred item.Close: it closes  *)
(* watcherDone if watchWatcher started the goroutine, which then exits on  *)
(* its own step, and closes the connection.                                *)
FailNew ==
  /\ pc' = "failed"
  /\ IF NewClosesConnOnErr
     THEN /\ connOpen' = FALSE
          /\ nameKind' = "none"
          /\ registeredOn' = "none"
          /\ listed' = FALSE
          /\ doneClosed' = watching
     ELSE UNCHANGED <<connOpen, nameKind, registeredOn, listed, doneClosed>>

\* ---------------- New (item.go) ----------------

\* item.go New: dbus.ConnectSessionBus(dbus.WithIncomingInterceptor(claimReplies))
ConnectOK ==
  /\ pc = "start"
  /\ pc' = "connected"
  /\ connOpen' = TRUE
  /\ UNCHANGED <<nameKind, exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

ConnectFail ==
  /\ pc = "start"
  /\ pc' = "noconnect"
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

\* item.go initProtoData: RequestName of org.freedesktop.StatusNotifierItem-<pid>-<n>
RequestWellKnown ==
  /\ pc = "connected"
  /\ pc' = "named"
  /\ nameKind' = "wellknown"
  /\ UNCHANGED <<connOpen, exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

\* initProtoData: RequestName fails or is not PrimaryOwner; fall back to
\* item.conn.Names()[0]. The error is non-fatal; initProtoData returns nil.
RequestFallback ==
  /\ pc = "connected"
  /\ pc' = "named"
  /\ nameKind' = "unique"
  /\ UNCHANGED <<connOpen, exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

\* When RegisterAfterExport is FALSE, export() calls
\* RegisterStatusNotifierItem before the export steps, right after the name
\* is acquired. After a successful early register, New continues exporting.
AfterName == IF RegisterAfterExport THEN "named" ELSE "earlyreg"

ExportIfacesOK ==
  /\ pc = AfterName
  /\ pc' = "ifaces"
  /\ exportedIfaces' = TRUE
  /\ UNCHANGED <<connOpen, nameKind, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

ExportIfacesFail ==
  /\ pc = AfterName
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

ExportPropsOK ==
  /\ pc = "ifaces"
  /\ pc' = "props"
  /\ exportedProps' = TRUE
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

ExportPropsFail ==
  /\ pc = "ifaces"
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

ExportIntrospectOK ==
  /\ pc = "props"
  /\ pc' = "introspect"
  /\ exportedIntrospect' = TRUE
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

ExportIntrospectFail ==
  /\ pc = "props"
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

\* menu.go createMenu: Menu.export of dbusmenu methods, props, and introspect.
CreateMenuOK ==
  /\ pc = "introspect"
  /\ pc' = "menu"
  /\ exportedMenu' = TRUE
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, emittedBeforeReg, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

CreateMenuFail ==
  /\ pc = "introspect"
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

\* item.go export: the initial SetProps, which may emit NewTitle / NewIcon
\* and the other property signals before any RegisterStatusNotifierItem call.
InitSetPropsOK ==
  /\ pc = "menu"
  /\ pc' = "inited"
  /\ emittedBeforeReg' = TRUE
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, registerAttempted,
                 registeredOn, listed, fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

InitSetPropsFail ==
  /\ pc = "menu"
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

\* After a successful early register, New finishes once the export steps have.
FinishEarlyReg ==
  /\ ~RegisterAfterExport
  /\ pc = "inited"
  /\ registerAttempted
  /\ registeredOn # "none"
  /\ pc' = "registered"
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls>>
  /\ UNCHANGED watchVars

\* RegisterStatusNotifierItem is tried after the initial SetProps when
\* RegisterAfterExport is TRUE, and right after the name is acquired when
\* it is FALSE.
RegisterPoint ==
  /\ ~registerAttempted
  /\ nameKind # "none"
  /\ IF RegisterAfterExport THEN pc = "inited" ELSE pc = "named"

\* With WatchBeforeRegister, watchWatcher has to succeed first.
CanRegister == RegisterPoint /\ (WatchBeforeRegister => watching)

(* item.go export with WatchBeforeRegister: watchWatcher right before      *)
(* registerWithWatchers adds the NameOwnerChanged match for both watcher   *)
(* names and starts serveWatcherWatch, so no watcher event after the       *)
(* register is unwatched.                                                  *)
WatchEarlyOK ==
  /\ WatchBeforeRegister
  /\ RegisterPoint
  /\ ~watching
  /\ watching' = TRUE
  /\ watchState' = "running"
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls, doneClosed, missedEvent>>

\* AddMatchSignal fails there: export returns the error, and New's
\* deferred Close runs. No goroutine was started.
WatchEarlyFail ==
  /\ WatchBeforeRegister
  /\ RegisterPoint
  /\ ~watching
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls,
                 watching, watchState, missedEvent>>

\* First success wins: freedesktop, then kde. registerWithWatchers' loop over spaces.
RegisterFDWins ==
  /\ CanRegister
  /\ fdUp
  /\ registerAttempted' = TRUE
  /\ registeredOn' = "fd"
  /\ listed' = TRUE
  /\ pc' = IF RegisterAfterExport THEN "registered" ELSE "earlyreg"
  /\ UNCHANGED watchVars
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>

RegisterKDEWins ==
  /\ CanRegister
  /\ ~fdUp
  /\ kdeUp
  /\ registerAttempted' = TRUE
  /\ registeredOn' = "kde"
  /\ listed' = TRUE
  /\ pc' = IF RegisterAfterExport THEN "registered" ELSE "earlyreg"
  /\ UNCHANGED watchVars
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 fdUp, kdeUp, restarts, propSets, hostCalls>>

\* Both watcher names fail. New returns errors.Join of the two register errors.
RegisterBothMiss ==
  /\ CanRegister
  /\ ~fdUp
  /\ ~kdeUp
  /\ registerAttempted' = TRUE
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, fdUp, kdeUp, restarts,
                 propSets, hostCalls>>
  /\ UNCHANGED <<watching, watchState, missedEvent>>

(* Without WatchBeforeRegister, item.go New calls watchWatcher after       *)
(* export: it adds the NameOwnerChanged match for both watcher names and   *)
(* starts serveWatcherWatch. With it, the watch already runs, and this     *)
(* step is New returning.                                                  *)
WatchOK ==
  /\ pc = "registered"
  /\ pc' = "ready"
  /\ watching' = TRUE
  /\ watchState' = IF watching THEN watchState ELSE "running"
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls, doneClosed, missedEvent>>

\* AddMatchSignal fails: New's deferred Close runs.
WatchFail ==
  /\ pc = "registered"
  /\ ~WatchBeforeRegister
  /\ FailNew
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls,
                 watching, watchState, missedEvent>>

\* ---------------- After New returns ----------------

\* item.go SetProps and emit, once the caller has a live Item.
AppSetProps ==
  /\ pc = "ready"
  /\ propSets < MaxPropSets
  /\ propSets' = propSets + 1
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, hostCalls>>
  /\ UNCHANGED watchVars

\* statusnotifieritem.go ContextMenu, Activate, SecondaryActivate, Scroll.
HostContextMenu ==
  /\ pc = "ready"
  /\ hostCalls < MaxHostCalls
  /\ hostCalls' = hostCalls + 1
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets>>
  /\ UNCHANGED watchVars

HostActivate ==
  /\ pc = "ready"
  /\ hostCalls < MaxHostCalls
  /\ hostCalls' = hostCalls + 1
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets>>
  /\ UNCHANGED watchVars

HostSecondaryActivate ==
  /\ pc = "ready"
  /\ hostCalls < MaxHostCalls
  /\ hostCalls' = hostCalls + 1
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets>>
  /\ UNCHANGED watchVars

HostScroll ==
  /\ pc = "ready"
  /\ hostCalls < MaxHostCalls
  /\ hostCalls' = hostCalls + 1
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets>>
  /\ UNCHANGED watchVars

ActiveUp ==
  \/ (registeredOn = "fd" /\ fdUp)
  \/ (registeredOn = "kde" /\ kdeUp)

Live == pc \in {"registered", "ready", "closing"}

(* registerWithWatchers from the handler: freedesktop first, then kde,     *)
(* first success wins, and nothing on a closed connection.                 *)
Reregister ==
  IF connOpen /\ (fdUp \/ kdeUp)
  THEN /\ registeredOn' = IF fdUp THEN "fd" ELSE "kde"
       /\ listed' = TRUE
  ELSE UNCHANGED <<registeredOn, listed>>

(* The watcher that accepted the item leaves the bus. Its replacement, if  *)
(* any, starts with an empty registered list. NameOwnerChanged with an     *)
(* empty new owner reaches the handler only when watching, and only        *)
(* ReregistersOnWatcherLoss acts on it.                                    *)
WatcherDrops ==
  /\ Live
  /\ listed
  /\ ActiveUp
  /\ restarts < MaxRestarts
  /\ restarts' = restarts + 1
  /\ listed' = FALSE
  /\ fdUp' = IF registeredOn = "fd" THEN FALSE ELSE fdUp
  /\ kdeUp' = IF registeredOn = "kde" THEN FALSE ELSE kdeUp
  /\ missedEvent' = (missedEvent \/ ~watching)
  /\ watchState' = IF watching /\ ReregistersOnWatcherLoss /\ watchState = "running"
                   THEN "handling" ELSE watchState
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, propSets, hostCalls,
                 watching, doneClosed>>

(* That watcher name is claimed again. The NameOwnerChanged signal queues  *)
(* for serveWatcherWatch when the match is on; a signal sent before        *)
(* watchWatcher added the match is never delivered.                        *)
WatcherReturns ==
  /\ Live
  /\ registeredOn # "none"
  /\ ~ActiveUp
  /\ fdUp' = IF registeredOn = "fd" THEN TRUE ELSE fdUp
  /\ kdeUp' = IF registeredOn = "kde" THEN TRUE ELSE kdeUp
  /\ missedEvent' = (missedEvent \/ ~watching)
  /\ watchState' = IF watching /\ ReregistersOnWatcherRestart /\ watchState = "running"
                   THEN "handling" ELSE watchState
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, restarts, propSets,
                 hostCalls, watching, doneClosed>>

(* serveWatcherWatch runs onWatcherNameOwnerChanged: it returns if         *)
(* watcherDone is closed, else calls registerWithWatchers.                 *)
HandleOwnerChange ==
  /\ watchState = "handling"
  /\ watchState' = "running"
  /\ IF doneClosed THEN UNCHANGED <<registeredOn, listed>> ELSE Reregister
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, fdUp, kdeUp, restarts, propSets,
                 hostCalls, watching, doneClosed, missedEvent>>

\* serveWatcherWatch returns once watcherDone is closed.
WatchExit ==
  /\ watchState = "running"
  /\ doneClosed
  /\ watchState' = "stopped"
  /\ UNCHANGED <<pc, connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls, watching, doneClosed, missedEvent>>

(* item.go Close, in closeOnce: close(watcherDone), RemoveSignal, then     *)
(* item.conn.Close(). Behavior of other calls after Close is undefined and *)
(* is not modeled.                                                         *)
CloseItem ==
  /\ pc = "ready"
  /\ pc' = "closing"
  /\ doneClosed' = TRUE
  /\ IF CloseCallsConnClose
     THEN /\ connOpen' = FALSE
          /\ nameKind' = "none"
          /\ listed' = FALSE
          /\ registeredOn' = "none"
     ELSE UNCHANGED <<connOpen, nameKind, listed, registeredOn>>
  /\ UNCHANGED <<exportedIfaces, exportedProps, exportedIntrospect,
                 exportedMenu, emittedBeforeReg, registerAttempted,
                 fdUp, kdeUp, restarts, propSets, hostCalls,
                 watching, watchState, missedEvent>>

\* Close: item.watcherWG.Wait(), then return.
CloseReturns ==
  /\ pc = "closing"
  /\ CloseWaitsForWatch => watchState \in {"none", "stopped"}
  /\ pc' = "closed"
  /\ UNCHANGED <<connOpen, nameKind, exportedIfaces, exportedProps,
                 exportedIntrospect, exportedMenu, emittedBeforeReg,
                 registerAttempted, registeredOn, listed, fdUp, kdeUp,
                 restarts, propSets, hostCalls, watchVars>>

Done ==
  /\ pc \in {"noconnect", "failed", "closed"}
  /\ watchState \in {"none", "stopped"}
  /\ UNCHANGED vars

Init ==
  /\ pc = "start"
  /\ connOpen = FALSE
  /\ nameKind = "none"
  /\ exportedIfaces = FALSE
  /\ exportedProps = FALSE
  /\ exportedIntrospect = FALSE
  /\ exportedMenu = FALSE
  /\ emittedBeforeReg = FALSE
  /\ registerAttempted = FALSE
  /\ registeredOn = "none"
  /\ listed = FALSE
  /\ fdUp \in BOOLEAN
  /\ kdeUp \in BOOLEAN
  /\ restarts = 0
  /\ propSets = 0
  /\ hostCalls = 0
  /\ watching = FALSE
  /\ watchState = "none"
  /\ doneClosed = FALSE
  /\ missedEvent = FALSE

Next ==
  \/ ConnectOK
  \/ ConnectFail
  \/ RequestWellKnown
  \/ RequestFallback
  \/ ExportIfacesOK
  \/ ExportIfacesFail
  \/ ExportPropsOK
  \/ ExportPropsFail
  \/ ExportIntrospectOK
  \/ ExportIntrospectFail
  \/ CreateMenuOK
  \/ CreateMenuFail
  \/ InitSetPropsOK
  \/ InitSetPropsFail
  \/ FinishEarlyReg
  \/ RegisterFDWins
  \/ RegisterKDEWins
  \/ RegisterBothMiss
  \/ WatchEarlyOK
  \/ WatchEarlyFail
  \/ WatchOK
  \/ WatchFail
  \/ AppSetProps
  \/ HostContextMenu
  \/ HostActivate
  \/ HostSecondaryActivate
  \/ HostScroll
  \/ WatcherDrops
  \/ WatcherReturns
  \/ CloseItem
  \/ CloseReturns
  \/ HandleOwnerChange
  \/ WatchExit
  \/ Done

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ PcOK
  /\ connOpen \in BOOLEAN
  /\ NameOK
  /\ exportedIfaces \in BOOLEAN
  /\ exportedProps \in BOOLEAN
  /\ exportedIntrospect \in BOOLEAN
  /\ exportedMenu \in BOOLEAN
  /\ emittedBeforeReg \in BOOLEAN
  /\ registerAttempted \in BOOLEAN
  /\ WatcherOK
  /\ listed \in BOOLEAN
  /\ fdUp \in BOOLEAN
  /\ kdeUp \in BOOLEAN
  /\ restarts \in 0..MaxRestarts
  /\ propSets \in 0..MaxPropSets
  /\ hostCalls \in 0..MaxHostCalls
  /\ watching \in BOOLEAN
  /\ watchState \in {"none", "running", "handling", "stopped"}
  /\ doneClosed \in BOOLEAN
  /\ missedEvent \in BOOLEAN

\* If New returns an error after connecting, no live bus connection or
\* requested name is left open.
FailedNewClosesConn ==
  pc = "failed" => (~connOpen /\ nameKind = "none")

\* RegisterStatusNotifierItem is never called before the interfaces,
\* properties, introspect data, and menu are exported.
ExportBeforeRegister ==
  registerAttempted => ExportedAll

\* After Close(), the bus connection is closed and can no longer hold a name.
CloseTearsDown ==
  pc = "closed" => (~connOpen /\ nameKind = "none")

\* When the watcher that accepted the item is on the bus, a live Item is
\* still in that watcher's registered list, including after the watcher
\* has disappeared and come back. A queued NameOwnerChanged the goroutine
\* has not handled yet is the only allowed gap.
RegisteredSurvivesWatcherRestart ==
  (pc = "ready" /\ ActiveUp /\ watchState # "handling") => listed

\* While any watcher is on the bus, a live Item is in one of them, after
\* any watcher change the item was watching for.
StillRegisteredWhileAnyWatcherUp ==
  (pc = "ready" /\ (fdUp \/ kdeUp) /\ watchState # "handling" /\ ~missedEvent)
    => LiveReg

\* Close returns only after the watch goroutine has exited, so no handler
\* runs after Close and the goroutine does not leak.
CloseJoinsWatch ==
  pc = "closed" => watchState \in {"none", "stopped"}

\* A terminal state still has a step (Done), and every other state has
\* at least one real step.
NoDeadlock == ENABLED(Next)

=============================================================================
