---------------------------- MODULE MenuReplies ----------------------------
(***************************************************************************)
(* How one D-Bus method call to the tray is answered, while app goroutines *)
(* change properties and emit ItemsPropertiesUpdated or PropertiesChanged. *)
(*                                                                         *)
(* godbus reads the call on its reading goroutine, runs the incoming       *)
(* interceptor claimReplies on it, and starts handleCall on a new          *)
(* goroutine. handleCall sends an error for a call it cannot decode or     *)
(* dispatch, or that the method fails; it sends the success reply after    *)
(* the method returns, unless FlagNoReplyExpected is set. A call that      *)
(* claimReplies claims gets FlagNoReplyExpected and flagReplyOwed, and the *)
(* method writes its own success reply with reply, reply2, or sendReply    *)
(* while it still holds its lock: menu.m for the dbusmenu methods, the     *)
(* store's mu for Properties.Get and GetAll. The writers stand for the     *)
(* SetProps calls that emit under that same lock.                          *)
(*                                                                         *)
(* The call is any one of every combination in Calls. Each constant below  *)
(* in the code-facts block is read from the code or the godbus source by   *)
(* scripts/check-menu-replies. Each step's comment names its code.         *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    MaxWrites,                  \* SetProps calls that emit while the call runs
    \* Code facts.
    ClaimSkipsNoReply,          \* claimReplies returns on FlagNoReplyExpected
    ClaimChecksMethod,          \* it returns unless path and member are in replyingMethods
    ClaimChecksIface,           \* it returns for a present interface other than the method's
    ClaimSetsOwed,              \* it sets FlagNoReplyExpected and flagReplyOwed together
    SendChecksOwed,             \* reply, reply2, and sendReply write only when flagReplyOwed is set
    RepliesViaReply,            \* every success of a replying method is written by reply, reply2, or sendReply
    ReplyUnderLock,             \* replying methods take their lock and defer its unlock before replying
    GodbusInterceptsFirst,      \* godbus runs the interceptor before go handleCall
    GodbusSuccessHonorsFlag     \* handleCall skips the success reply on FlagNoReplyExpected

(* A call. "replying" stands for GetLayout, GetGroupProperties,            *)
(* GetProperty, and AboutToShow, the dbusmenu methods that take a          *)
(* dbus.Message. "plain" is a dbusmenu method that does not, such as Event *)
(* or AboutToShowGroup. "Get" stands for Get and GetAll of                 *)
(* org.freedesktop.DBus.Properties, served by menuPropsStore on the menu   *)
(* path and itemPropsStore on the item path; both take a dbus.Message. On  *)
(* another path or interface, a member named like a replying dbusmenu      *)
(* method is some other object's method, answered by godbus.               *)
Calls == [path: {"menu", "sni"},
          iface: {"menu", "absent", "props"},
          member: {"replying", "plain", "Get"},
          noReply: BOOLEAN,
          outcome: {"ok", "fail", "decode"}]

\* Where godbus dispatches a call. LookupInterface("") returns the whole
\* object, so an absent interface finds the member on any interface.
Target(c) ==
    IF c.path = "menu" /\ c.iface \in {"menu", "absent"} /\ c.member \in {"replying", "plain"}
    THEN "dbusmenu"
    ELSE IF c.member = "Get" /\ c.iface \in {"props", "absent"}
    THEN "props"
    ELSE IF c.member = "replying"
    THEN "other"
    ELSE "none"

\* replyingMethods: (path, member) to the interface the method is on.
InTable(c) == (c.path = "menu" /\ c.member = "replying") \/ c.member = "Get"
TableIface(c) == IF c.member = "Get" THEN "props" ELSE "menu"

\* claimReplies.
Claims(c) ==
    /\ (ClaimSkipsNoReply => ~c.noReply)
    /\ (ClaimChecksMethod => InTable(c))
    /\ (ClaimChecksIface => c.iface \in {TableIface(c), "absent"})

\* Methods that take their lock and write their own success reply.
Replying(c) ==
    \/ Target(c) = "dbusmenu" /\ c.member = "replying"
    \/ Target(c) = "props"

VARIABLES
    call,       \* the call's record
    pc,         \* where the call is
    noReplyFlag,\* FlagNoReplyExpected on the message as handleCall sees it
    owed,       \* flagReplyOwed on the message
    claimed,    \* the interceptor has run
    held,       \* who holds the lock: NoOne, TheCall, or a writer number
    clock,      \* counts lock acquisitions
    callLock,   \* the clock value when the call took the lock, or 0
    wpc,        \* each writer's step
    wLock,      \* the clock value when each writer took the lock
    wire        \* messages written to the bus, in order

vars == <<call, pc, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock, wire>>

Writers == 1..MaxWrites
NoOne == 0
TheCall == MaxWrites + 1

Init ==
    /\ call \in Calls
    /\ pc = "read"
    /\ noReplyFlag = call.noReply
    /\ owed = FALSE
    /\ claimed = FALSE
    /\ held = NoOne
    /\ clock = 0
    /\ callLock = 0
    /\ wpc = [w \in Writers |-> "idle"]
    /\ wLock = [w \in Writers |-> 0]
    /\ wire = <<>>

Write(k, at) == wire' = Append(wire, [k |-> k, at |-> at])

(* conn.go inWorker: inInt(msg), then go conn.handleCall(msg). Without     *)
(* GodbusInterceptsFirst the interceptor can run at any point before the   *)
(* call finishes.                                                          *)
Intercept ==
    /\ ~claimed
    /\ IF GodbusInterceptsFirst THEN pc = "read" ELSE pc # "done"
    /\ claimed' = TRUE
    /\ IF Claims(call)
       THEN /\ noReplyFlag' = TRUE
            /\ owed' = ClaimSetsOwed
       ELSE UNCHANGED <<noReplyFlag, owed>>
    /\ pc' = IF pc = "read" THEN "dispatch" ELSE pc
    /\ UNCHANGED <<call, held, clock, callLock, wpc, wLock, wire>>

\* go conn.handleCall(msg), when the interceptor may run late.
Dispatch ==
    /\ pc = "read"
    /\ ~GodbusInterceptsFirst
    /\ pc' = "dispatch"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock, wire>>

\* export.go handleCall: lookup and decodeArguments errors go to sendError.
HandleCall ==
    /\ pc = "dispatch"
    /\ IF Target(call) = "none" \/ call.outcome = "decode"
       THEN /\ pc' = "done"
            /\ Write("error", 0)
       ELSE /\ pc' = IF Replying(call) THEN "lock" ELSE "return"
            /\ UNCHANGED wire
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock>>

\* menu.m.Lock() or RLock() in the dbusmenu replying methods, p.mu.RLock()
\* in Get and GetAll.
CallLock ==
    /\ pc = "lock"
    /\ held = NoOne
    /\ held' = TheCall
    /\ clock' = clock + 1
    /\ callLock' = clock + 1
    /\ pc' = "body"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, wpc, wLock, wire>>

(* The method's reply under the lock: a success returns reply or reply2,   *)
(* or calls sendReply first, which write the reply with conn.Send when     *)
(* flagReplyOwed is set.                                                   *)
SendsOwnReply == call.outcome = "ok" /\ RepliesViaReply /\ (owed \/ ~SendChecksOwed)

CallBody ==
    /\ pc = "body"
    /\ IF ReplyUnderLock /\ SendsOwnReply THEN Write("reply", callLock) ELSE UNCHANGED wire
    /\ pc' = "unlock"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock>>

\* The deferred unlock.
CallUnlock ==
    /\ pc = "unlock"
    /\ held' = NoOne
    /\ pc' = IF ReplyUnderLock THEN "return" ELSE "late"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, clock, callLock, wpc, wLock, wire>>

\* A method that does not hold its lock while it replies writes the reply
\* after the unlock, as a separate step.
LateReply ==
    /\ pc = "late"
    /\ IF SendsOwnReply THEN Write("reply", callLock) ELSE UNCHANGED wire
    /\ pc' = "return"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock>>

\* handleCall after m.Call returns.
GodbusReply ==
    /\ pc = "return"
    /\ IF call.outcome = "fail"
       THEN Write("error", 0)
       ELSE IF ~noReplyFlag \/ ~GodbusSuccessHonorsFlag
       THEN Write("reply", 0)
       ELSE UNCHANGED wire
    /\ pc' = "done"
    /\ UNCHANGED <<call, noReplyFlag, owed, claimed, held, clock, callLock, wpc, wLock>>

\* MenuItem.SetProps: defer item.menu.lock()(), then emitPropertiesUpdated
\* emits ItemsPropertiesUpdated, then the unlock. For Get, Item.SetProps:
\* commit takes p.mu and emits PropertiesChanged before its deferred unlock.
WriterLock(w) ==
    /\ wpc[w] = "idle"
    /\ held = NoOne
    /\ held' = w
    /\ clock' = clock + 1
    /\ wLock' = [wLock EXCEPT ![w] = clock + 1]
    /\ wpc' = [wpc EXCEPT ![w] = "emit"]
    /\ UNCHANGED <<call, pc, noReplyFlag, owed, claimed, callLock, wire>>

WriterEmit(w) ==
    /\ wpc[w] = "emit"
    /\ Write("signal", wLock[w])
    /\ held' = NoOne
    /\ wpc' = [wpc EXCEPT ![w] = "done"]
    /\ UNCHANGED <<call, pc, noReplyFlag, owed, claimed, clock, callLock, wLock>>

Done == pc = "done" /\ \A w \in Writers : wpc[w] = "done"

Next ==
    \/ Intercept \/ Dispatch \/ HandleCall
    \/ CallLock \/ CallBody \/ CallUnlock \/ LateReply \/ GodbusReply
    \/ \E w \in Writers : WriterLock(w) \/ WriterEmit(w)
    \/ (Done /\ UNCHANGED vars)

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------
Answers == {i \in 1..Len(wire) : wire[i].k \in {"reply", "error"}}
Replies == {i \in 1..Len(wire) : wire[i].k = "reply"}

TypeOK ==
    /\ call \in Calls
    /\ pc \in {"read", "dispatch", "lock", "body", "unlock", "late", "return", "done"}
    /\ held \in {NoOne, TheCall} \cup Writers
    /\ \A i \in 1..Len(wire) : wire[i].k \in {"reply", "error", "signal"}

\* No call is ever answered twice.
AtMostOneAnswer == Cardinality(Answers) <= 1

\* A caller waiting for an answer gets exactly one, reply or error.
ExactlyOneAnswerWhenExpected ==
    (pc = "done" /\ ~call.noReply) => Cardinality(Answers) = 1

(* A caller that set FlagNoReplyExpected gets no success reply. godbus     *)
(* still sends errors regardless of the flag, which is its behavior, not   *)
(* the tray's.                                                             *)
NoReplyWhenCallerOptedOut ==
    call.noReply => Replies = {}

(* The reply to a replying method is on the bus before every signal from   *)
(* a SetProps that took the method's lock after the method did, so the     *)
(* host never applies a stale reply over a newer signal.                   *)
ReplyPrecedesLaterSignals ==
    \A i, j \in 1..Len(wire) :
        (wire[i].k = "signal" /\ wire[j].k = "reply" /\ Replying(call)
         /\ callLock > 0 /\ wire[i].at > callLock) => j < i

=============================================================================
