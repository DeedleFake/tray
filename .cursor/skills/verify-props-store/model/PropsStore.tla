----------------------------- MODULE PropsStore -----------------------------
(***************************************************************************)
(* itemPropsStore and menuPropsStore in props.go, behind Item.SetProps,    *)
(* with a host that reads properties with Get and follows                  *)
(* PropertiesChanged.                                                      *)
(*                                                                         *)
(* A store keeps one immutable snapshot in an atomic.Pointer. commit takes *)
(* mu, loads the snapshot, merges the masked fields into a new one, stores *)
(* it, and emits PropertiesChanged, in the order EmitUnderMu picks against *)
(* the unlock. SetProps emits its New* signals after commit. Get and       *)
(* GetAll load the snapshot, and GetAll fills the snapshot's allCache,     *)
(* which Get also reads. With RepliesOrdered they write the reply under    *)
(* mu.RLock; without it godbus writes the reply after Get returns.         *)
(*                                                                         *)
(* A value is the number of the commit that wrote it; 0 is the default.    *)
(* Each writer is one SetProps call setting the fields in Mask. Both       *)
(* stores have the same shape, so one model covers both, and every code    *)
(* fact must hold for both.                                                *)
(***************************************************************************)
EXTENDS Integers, Sequences, FiniteSets

CONSTANTS
    MaxWriters,         \* concurrent SetProps calls, at most 2
    MaxGets,            \* host Get calls
    \* Code facts.
    MergeUnderLock,     \* commit loads, merges, and stores while holding mu
    StoresMerged,       \* commit stores the merged snapshot
    FreshCachePerCommit,\* each commit's snapshot starts with an empty allCache
    EmitUnderMu,        \* commit emits PropertiesChanged before releasing mu
    RepliesOrdered,     \* a Get reply is written under mu as Get loads
    SignalAfterCommit   \* SetProps emits New* signals after commit

Fields == {"P", "Q"}
(* Both writers set P, so their PropertiesChanged signals can race. Only  *)
(* the second sets Q, so a merge from an old snapshot can drop it.         *)
Mask == <<{"P"}, {"P", "Q"}>>
Writers == 1..MaxWriters
Gets == 1..MaxGets
None == 0

VARIABLES
    state,      \* the stored snapshot's values
    cache,      \* the snapshot's allCache, or NoCache when empty
    want,       \* ghost: each field's value from the last commit that set it
    mu,         \* None or the writer holding mu
    nextSeq,    \* commit numbers handed out
    wpc,        \* writer steps
    wcur,       \* the snapshot each writer merged from
    wseq,       \* each writer's commit number
    gpc,        \* Get steps
    gfield,     \* the field each Get asks for
    gwriter,    \* for a Get the host sent on a New* signal, the SetProps that sent it
    gval,       \* the value each Get loaded
    wire,       \* messages written to the bus, in order
    seen,       \* how many wire messages the host has read
    hostPC,     \* the host's values from PropertiesChanged alone
    hostMaxPC,  \* the newest value PropertiesChanged has told the host per field
    staleReply, \* the host applied a Get reply older than a signal it had read
    staleRead,  \* a Get loaded a value other than the stored snapshot's
    missedCommit\* a Get sent on a New* signal loaded a value older than that commit

vars == <<state, cache, want, mu, nextSeq, wpc, wcur, wseq, gpc, gfield, gwriter, gval,
          wire, seen, hostPC, hostMaxPC, staleReply, staleRead, missedCommit>>

Zero == [f \in Fields |-> 0]
NoCache == [f \in Fields |-> -1]

Init ==
    /\ state = Zero
    /\ cache = NoCache
    /\ want = Zero
    /\ mu = None
    /\ nextSeq = 0
    /\ wpc = [w \in Writers |-> IF SignalAfterCommit THEN "lock" ELSE "early"]
    /\ wcur = [w \in Writers |-> Zero]
    /\ wseq = [w \in Writers |-> 0]
    /\ gpc = [g \in Gets |-> "idle"]
    /\ gfield = [g \in Gets |-> "P"]
    /\ gwriter = [g \in Gets |-> 0]
    /\ gval = [g \in Gets |-> 0]
    /\ wire = <<>>
    /\ seen = 0
    /\ hostPC = Zero
    /\ hostMaxPC = Zero
    /\ staleReply = FALSE
    /\ staleRead = FALSE
    /\ missedCommit = FALSE

GetVars == <<gpc, gfield, gwriter, gval>>
HostVars == <<seen, hostPC, hostMaxPC, staleReply, staleRead, missedCommit>>

\* SetProps emitting New* before commit, when SignalAfterCommit is FALSE.
EarlySignal(w) ==
    /\ wpc[w] = "early"
    /\ wire' = Append(wire, [k |-> "new", w |-> w, f |-> Mask[w], v |-> 0])
    /\ wpc' = [wpc EXCEPT ![w] = "lock"]
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wcur, wseq, GetVars, HostVars>>

\* commit: p.mu.Lock().
Lock(w) ==
    /\ wpc[w] = "lock"
    /\ IF MergeUnderLock THEN mu = None /\ mu' = w ELSE UNCHANGED mu
    /\ wpc' = [wpc EXCEPT ![w] = "merge"]
    /\ UNCHANGED <<state, cache, want, nextSeq, wcur, wseq, wire, GetVars, HostVars>>

\* cur := p.state.Load(), then merged := &itemState{...} from cur.
Merge(w) ==
    /\ wpc[w] = "merge"
    /\ wcur' = [wcur EXCEPT ![w] = state]
    /\ nextSeq' = nextSeq + 1
    /\ wseq' = [wseq EXCEPT ![w] = nextSeq + 1]
    /\ wpc' = [wpc EXCEPT ![w] = "store"]
    /\ UNCHANGED <<state, cache, want, mu, wire, GetVars, HostVars>>

\* p.state.Store(merged).
Store(w) ==
    /\ wpc[w] = "store"
    /\ IF StoresMerged
       THEN /\ state' = [f \in Fields |-> IF f \in Mask[w] THEN wseq[w] ELSE wcur[w][f]]
            /\ cache' = IF FreshCachePerCommit THEN NoCache ELSE cache
       ELSE UNCHANGED <<state, cache>>
    /\ want' = [f \in Fields |-> IF f \in Mask[w] THEN wseq[w] ELSE want[f]]
    /\ wpc' = [wpc EXCEPT ![w] = IF EmitUnderMu THEN "emit" ELSE "unlock"]
    /\ UNCHANGED <<mu, nextSeq, wcur, wseq, wire, GetVars, HostVars>>

\* p.mu.Unlock().
Unlock(w) ==
    /\ wpc[w] = "unlock"
    /\ mu' = IF MergeUnderLock THEN None ELSE mu
    /\ wpc' = [wpc EXCEPT ![w] = IF EmitUnderMu THEN "signal" ELSE "emit"]
    /\ UNCHANGED <<state, cache, want, nextSeq, wcur, wseq, wire, GetVars, HostVars>>

\* p.conn.Emit(... PropertiesChanged ...) with the merged values.
Emit(w) ==
    /\ wpc[w] = "emit"
    /\ wire' = Append(wire, [k |-> "changed", w |-> w, f |-> Mask[w], v |-> wseq[w]])
    /\ wpc' = [wpc EXCEPT ![w] = IF EmitUnderMu THEN "unlock" ELSE "signal"]
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wcur, wseq, GetVars, HostVars>>

\* SetProps: item.emitSignal(...) for each dirty signal, after commit.
Signal(w) ==
    /\ wpc[w] = "signal"
    /\ IF SignalAfterCommit
       THEN wire' = Append(wire, [k |-> "new", w |-> w, f |-> Mask[w], v |-> 0])
       ELSE UNCHANGED wire
    /\ wpc' = [wpc EXCEPT ![w] = "done"]
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wcur, wseq, GetVars, HostVars>>

\* The host sends Get on its own, for example when the item registers.
HostGet(g, f) ==
    /\ gpc[g] = "idle"
    /\ gpc' = [gpc EXCEPT ![g] = "load"]
    /\ gfield' = [gfield EXCEPT ![g] = f]
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wpc, wcur, wseq, gwriter, gval, wire, HostVars>>

(* Get: s := p.state.Load(), then the allCache entry if the snapshot has   *)
(* one. GetAll fills allCache from the same snapshot. With RepliesOrdered  *)
(* the reply is written here, under mu.                                    *)
Load(g) ==
    /\ gpc[g] = "load"
    /\ RepliesOrdered => mu = None
    /\ LET v == IF cache # NoCache THEN cache[gfield[g]] ELSE state[gfield[g]]
       IN /\ gval' = [gval EXCEPT ![g] = v]
          /\ staleRead' = (staleRead \/ v # state[gfield[g]])
          /\ missedCommit' = (missedCommit \/
                (gwriter[g] # 0 /\ (wpc[gwriter[g]] \in {"lock", "merge", "store"} \/ v < wseq[gwriter[g]])))
          /\ IF RepliesOrdered
             THEN /\ wire' = Append(wire, [k |-> "reply", w |-> 0, f |-> {gfield[g]}, v |-> v])
                  /\ gpc' = [gpc EXCEPT ![g] = "done"]
             ELSE /\ gpc' = [gpc EXCEPT ![g] = "reply"]
                  /\ UNCHANGED wire
    /\ cache' = IF cache = NoCache THEN state ELSE cache
    /\ UNCHANGED <<state, want, mu, nextSeq, wpc, wcur, wseq, gfield, gwriter,
                   seen, hostPC, hostMaxPC, staleReply>>

\* godbus handleCall writes the reply after Get returns.
Reply(g) ==
    /\ gpc[g] = "reply"
    /\ wire' = Append(wire, [k |-> "reply", w |-> 0, f |-> {gfield[g]}, v |-> gval[g]])
    /\ gpc' = [gpc EXCEPT ![g] = "done"]
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wpc, wcur, wseq, gfield, gwriter, gval, HostVars>>

(* The host reads the next message. PropertiesChanged sets the fields it   *)
(* names. A reply sets its field. A New* signal makes the host Get the     *)
(* field, when it has a Get left, and that Get must see the commit.        *)
HostRead ==
    /\ seen < Len(wire)
    /\ LET m == wire[seen + 1] IN
       /\ seen' = seen + 1
       /\ CASE m.k = "changed" ->
                 /\ hostPC' = [f \in Fields |-> IF f \in m.f THEN m.v ELSE hostPC[f]]
                 /\ hostMaxPC' = [f \in Fields |->
                        IF f \in m.f /\ m.v > hostMaxPC[f] THEN m.v ELSE hostMaxPC[f]]
                 /\ UNCHANGED <<staleReply, GetVars>>
            [] m.k = "reply" ->
                 /\ staleReply' = (staleReply \/ \E f \in m.f : m.v < hostMaxPC[f])
                 /\ UNCHANGED <<hostPC, hostMaxPC, GetVars>>
            [] m.k = "new" ->
                 /\ IF \E g \in Gets : gpc[g] = "idle"
                    THEN LET g == CHOOSE g \in Gets : gpc[g] = "idle" IN
                         /\ gpc' = [gpc EXCEPT ![g] = "load"]
                         /\ gfield' = [gfield EXCEPT ![g] = CHOOSE f \in m.f : TRUE]
                         /\ gwriter' = [gwriter EXCEPT ![g] = m.w]
                         /\ UNCHANGED gval
                    ELSE UNCHANGED GetVars
                 /\ UNCHANGED <<hostPC, hostMaxPC, staleReply>>
    /\ UNCHANGED <<state, cache, want, mu, nextSeq, wpc, wcur, wseq, wire, staleRead, missedCommit>>

Done ==
    /\ \A w \in Writers : wpc[w] = "done"
    /\ \A g \in Gets : gpc[g] \in {"idle", "done"}
    /\ seen = Len(wire)

Next ==
    \/ \E w \in Writers :
         EarlySignal(w) \/ Lock(w) \/ Merge(w) \/ Store(w) \/ Unlock(w) \/ Emit(w) \/ Signal(w)
    \/ \E g \in Gets : (\E f \in Fields : HostGet(g, f)) \/ Load(g) \/ Reply(g)
    \/ HostRead
    \/ (Done /\ UNCHANGED vars)

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------
TypeOK ==
    /\ state \in [Fields -> 0..MaxWriters]
    /\ mu \in {None} \cup Writers
    /\ seen \in 0..Len(wire)

\* Every commit's fields survive later commits to other fields.
NoLostUpdate ==
    (\A w \in Writers : wpc[w] \notin {"merge", "store"}) => state = want

\* A Get loads the snapshot's current value, never an older snapshot's cache.
GetSeesCurrentSnapshot == ~staleRead

(* A host that follows PropertiesChanged alone ends with the stored        *)
(* values once every SetProps has finished and it has read every signal.   *)
ChangedSignalsConverge == Done => hostPC = state

\* The host never applies a Get reply older than a PropertiesChanged it read.
GetReplyNotStale == ~staleReply

(* A Get the host sends on a New* signal sees the commit that signal       *)
(* announced.                                                              *)
SignalGetSeesCommit == ~missedCommit

=============================================================================
