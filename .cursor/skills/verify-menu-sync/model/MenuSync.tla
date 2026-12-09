------------------------------ MODULE MenuSync ------------------------------
(***************************************************************************)
(* How a desktop tray host keeps its copy of a deedles.dev/tray menu in    *)
(* step with the app's Menu. The app changes the menu through the Menu and *)
(* MenuItem methods. Each of those runs under Menu.m and emits its         *)
(* signals before it unlocks, so each is one step here.                    *)
(*                                                                         *)
(* The host is one of three, chosen at the start:                          *)
(*  - "gnome-open": the GNOME AppIndicator extension's DBusClient          *)
(*    (dbusMenu.js) with its menu open. LayoutUpdated cancels any          *)
(*    GetLayout in flight and sends GetLayout(0, -1).                      *)
(*    ItemsPropertiesUpdated patches items it already knows. A GetLayout   *)
(*    reply replaces its whole copy, properties included, and asks         *)
(*    GetGroupProperties for the items that are new to it.                 *)
(*  - "gnome-closed": the same client with its menu closed. While closed   *)
(*    with a non-empty root, it only flags LayoutUpdated and               *)
(*    ItemsPropertiesUpdated. Opening refetches the layout if flagged,     *)
(*    else every known item's properties, and sends AboutToShow(0), which  *)
(*    requests a layout when it returns true.                              *)
(*  - "qt": Plasma's libdbusmenuqt DBusMenuImporter for the root menu.     *)
(*    Opening sends AboutToShow(0). A true reply, or an empty menu, marks  *)
(*    the root as refreshed by AboutToShow and refreshes it; the next      *)
(*    LayoutUpdated for the root only clears that mark. Other              *)
(*    LayoutUpdated signals refresh. It applies every GetLayout reply,     *)
(*    while GNOME drops one from a layout update it cancelled. A refresh   *)
(*    is modeled as GetLayout(0, -1), which can only help the host         *)
(*    converge; Plasma asks for GetLayout(id, 1).                          *)
(*                                                                         *)
(* Menu.dirty is modeled because AboutToShow returns whether it holds the  *)
(* id: updateLayout and emitPropertiesUpdated add the parent they name,    *)
(* GetLayout's buildChildren removes each node it walks, and               *)
(* removeSubtree removes removed items.                                    *)
(*                                                                         *)
(* App calls are allowed on a held *MenuItem pointer after Remove, as the  *)
(* Go API allows. The tree code-fact constants (RemoveLeavesOrphans,       *)
(* RemovedKeepsParent, ParentMustBeLive, RestoreRemovedToNodes,            *)
(* RejectCycleMoves) say how Remove, AddChild, AppendChild, and MoveBefore *)
(* treat removed items and cycle moves; verify-menu-tree checks those      *)
(* rules on the real code, so here they only shape the reachable trees.   *)
(*                                                                         *)
(* File references are to the repo root. "godbus" is                      *)
(* github.com/godbus/dbus/v5 at the version in go.mod.                     *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
  MaxItems,  \* ids Menu.newItem hands out
  MaxOps,    \* app calls into the Menu and MenuItem API
  MaxLabel,  \* label values per item
  MaxOpens,  \* times the host opens its menu (gnome-closed and qt)
  HostKinds, \* the hosts to check, a subset of {"gnome-open", "gnome-closed", "qt"}
  \* Code facts. scripts/check-menu-sync reads each one from the code.
  LateReply,               \* GetLayout, GetGroupProperties, and AboutToShow leave their
                           \* reply to godbus, which writes it after the deferred Menu.m unlock
  RevisionBumps,           \* updateLayout: menu.revision++ before its Emit loop
  AddChildSignalsLayout,   \* Menu.AddChild and MenuItem.AddChild call updateLayout
  RemoveSignalsLayout,     \* MenuItem.Remove calls updateLayout
  AppendSignalsLayout,     \* appendChild calls updateLayout
  MoveBeforeSignalsLayout, \* MoveBefore calls updateLayout
  SetPropsSignalsProps,    \* MenuItem.SetProps calls emitPropertiesUpdated
  SetPropsSignalsLayout,   \* MenuItem.SetProps calls updateLayout
  RemoveLeavesOrphans,     \* MenuItem.Remove deletes only that item from Menu.nodes
  RemovedKeepsParent,      \* getParent can return non-nil after Remove
  ParentMustBeLive,        \* AddChild/AppendChild refuse a receiver not in Menu.nodes
  RestoreRemovedToNodes,   \* AppendChild/MoveBefore put a removed child back in Menu.nodes
  RejectCycleMoves,        \* AppendChild/MoveBefore refuse a move under the item or a descendant
  ShowFollowsWithLayout    \* AboutToShow emits LayoutUpdated(id) after its reply when
                           \* it replies true or the node has no children

Root == 0
Ids == 1..MaxItems
NodeIds == {Root} \cup Ids

VARIABLES
  nodes,    \* ids in Menu.nodes
  kids,     \* Menu.children and each MenuItem.children
  par,      \* MenuItem.parent
  label,    \* MenuItem.props["label"]
  rev,      \* Menu.revision
  lastId,   \* Menu.id
  ops,      \* app calls made so far
  out,      \* messages on the item's connection to the host, in order
  calls,    \* calls the host sent that the item has not served
  served,   \* replies built under Menu.m but not yet written
  hv,       \* the host's copy of the menu
  want,     \* the host's latest layout update; older ones are cancelled
  revLog,   \* revision of each layout change, starting with the initial one
  menuShut, \* a label change sent LayoutUpdated, which closes an open GNOME menu
  dirty,    \* Menu.dirty
  host,     \* which host this behavior checks
  active,   \* the host's menu is open
  layoutFlag, \* gnome-closed: a LayoutUpdated arrived while closed
  propsFlag,  \* gnome-closed: an ItemsPropertiesUpdated arrived while closed
  rootShown,  \* qt: the root is in m_idsRefreshedByAboutToShow
  opens       \* times the host has opened its menu

vars == <<nodes, kids, par, label, rev, lastId, ops, out, calls, served,
          hv, want, revLog, menuShut, dirty, host, active, layoutFlag,
          propsFlag, rootShown, opens>>

hostVars == <<host, active, layoutFlag, propsFlag, rootShown, opens>>

Range(s) == {s[i] : i \in DOMAIN s}

Remove(s, x) == SelectSeq(s, LAMBDA y : y # x)

InsertBefore(s, x, sib) ==
  LET i == CHOOSE j \in 1..(Len(s) + 1) :
             j = Len(s) + 1 \/ s[j] = sib
  IN SubSeq(s, 1, i - 1) \o <<x>> \o SubSeq(s, i, Len(s))

\* Ids the app still holds a *MenuItem pointer to, including removed ones.
Created == 1..lastId

\* Nodes reachable from n through children that are in Menu.nodes, as
\* dbusmenu.buildChildren walks them.
Below(k, n) ==
  LET R[i \in 0..MaxItems] ==
        IF i = 0 THEN {n}
        ELSE R[i - 1] \cup UNION {Range(k[m]) \cap nodes : m \in R[i - 1]}
  IN R[MaxItems]

\* children-display: setChildren stores "submenu" for an item with
\* children and "" without. buildLayout gives the root "submenu".
CD(k, n) == n = Root \/ Len(k[n]) > 0

\* What GetLayout(0, -1) returns: dbusmenu.buildLayout copies every
\* property with mapSlice(item.props, nil), whatever names were asked for.
View(k, l) == [n \in Below(k, Root) |->
                 [k |-> SelectSeq(k[n], LAMBDA c: c \in nodes),
                  l |-> l[n], c |-> CD(k, n)]]

\* MenuItem.getParent is non-nil. When RemovedKeepsParent is FALSE, the
\* code also treats an item missing from Menu.nodes as having no parent.
HasParent(n) ==
  /\ RemovedKeepsParent \/ n \in nodes
  /\ par[n] = Root \/ par[n] \in nodes

\* A parent the AddChild and AppendChild receivers accept.
LiveDest(p) == p = Root \/ (p \in Created /\ (~ParentMustBeLive \/ p \in nodes))

LayoutMsg(r, p) == [t |-> "layout", rev |-> r, parent |-> p]
LabelMsg(n, v) == [t |-> "props", id |-> n, f |-> "l", v |-> v]
CDMsg(n, v) == [t |-> "props", id |-> n, f |-> "c", v |-> v]

\* updateLayout(ps): one revision, then one LayoutUpdated per node.
NewRev == IF RevisionBumps THEN rev + 1 ELSE rev
Layout(ps) == [i \in 1..Len(ps) |-> LayoutMsg(NewRev, ps[i])]
Relayout(on) ==
  IF on
  THEN /\ rev' = NewRev
       /\ revLog' = Append(revLog, NewRev)
  ELSE UNCHANGED <<rev, revLog>>
LayoutIf(on, ps) == IF on THEN Layout(ps) ELSE <<>>

\* emitPropertiesUpdated for a children-display change from setChildren.
CDIf(n, before, after) ==
  IF n # Root /\ CD(before, n) # CD(after, n) THEN <<CDMsg(n, CD(after, n))>>
  ELSE <<>>

Init ==
  /\ nodes = {}
  /\ kids = [n \in NodeIds |-> <<>>]
  /\ par = [n \in Ids |-> Root]
  /\ label = [n \in NodeIds |-> 0]
  /\ rev = 0
  /\ lastId = 0
  /\ ops = 0
  /\ out = <<>>
  /\ calls = {}
  /\ served = {}
  /\ hv = View(kids, label)
  /\ want = 0
  /\ revLog = <<0>>
  /\ menuShut = FALSE
  /\ dirty = {}
  /\ host \in HostKinds
  /\ active = (host = "gnome-open")
  /\ layoutFlag = FALSE
  /\ propsFlag = FALSE
  /\ rootShown = FALSE
  /\ opens = 0

-----------------------------------------------------------------------------
(* The app. Each action is one Menu or MenuItem method, menuitem.go.        *)

\* Menu.AddChild(MenuItemLabel(..)) for p = Root, MenuItem.AddChild for an
\* item p, including a held pointer to a removed item unless
\* ParentMustBeLive. newItem, applyProps, setChildren, updateLayout(p),
\* the child's emitPropertiesUpdated, then the parent's children-display.
AddChild(p) ==
  LET c == lastId + 1
      k2 == [kids EXCEPT ![p] = Append(@, c)]
  IN /\ lastId < MaxItems
     /\ LiveDest(p)
     /\ nodes' = nodes \cup {c}
     /\ par' = [par EXCEPT ![c] = p]
     /\ kids' = k2
     /\ label' = [label EXCEPT ![c] = 1]
     /\ lastId' = c
     /\ Relayout(AddChildSignalsLayout)
     /\ out' = out \o LayoutIf(AddChildSignalsLayout, <<p>>)
                   \o <<LabelMsg(c, 1)>> \o CDIf(p, kids, k2)
     /\ UNCHANGED menuShut

\* MenuItem.SetProps(MenuItemLabel(..)) with a new label. SetProps
\* returns an error when getParent is nil, including after Remove once
\* RemovedKeepsParent is FALSE. A held pointer to a removed root child
\* still has parent 0, so the current code applies the change.
SetLabel(n) ==
  /\ n \in Created /\ HasParent(n)
  /\ label[n] < MaxLabel
  /\ label' = [label EXCEPT ![n] = @ + 1]
  /\ Relayout(SetPropsSignalsLayout)
  /\ out' = out \o (IF SetPropsSignalsProps THEN <<LabelMsg(n, label[n] + 1)>> ELSE <<>>)
                \o LayoutIf(SetPropsSignalsLayout, <<par[n]>>)
  /\ menuShut' = (menuShut \/ SetPropsSignalsLayout)
  /\ UNCHANGED <<nodes, kids, par, lastId>>

\* MenuItem.Remove. When RemoveLeavesOrphans, only n is deleted from
\* Menu.nodes and its descendants stay. item.parent is left as it is
\* unless RemovedKeepsParent is FALSE.
RemoveItem(n) ==
  LET p == par[n]
      k2 == [kids EXCEPT ![p] = Remove(@, n)]
      drop == IF RemoveLeavesOrphans THEN {n} ELSE Below(kids, n)
  IN /\ n \in Created /\ HasParent(n)
     /\ nodes' = nodes \ drop
     /\ kids' = k2
     /\ par' = IF RemovedKeepsParent THEN par
               ELSE [i \in Ids |-> IF i \in drop THEN Root ELSE par[i]]
     \* par' = Root is only used when RemovedKeepsParent is FALSE, and
     \* HasParent then requires n \in nodes, so getParent is still nil.
     /\ Relayout(RemoveSignalsLayout)
     /\ out' = out \o LayoutIf(RemoveSignalsLayout, <<p>>) \o CDIf(p, kids, k2)
     /\ UNCHANGED <<label, lastId, menuShut>>

\* appendChild (Menu.AppendChild, MenuItem.AppendChild) when sib = 0, and
\* MoveBefore(sib) otherwise. A held pointer to a removed child is
\* accepted while getParent is non-nil. The current code then inserts
\* the id into dst's children and does not put it back into Menu.nodes
\* unless RestoreRemovedToNodes.
\* WouldCycle is true when dst is c or sits under c. With
\* RejectCycleMoves, those attempts are no-ops. Without it, the move
\* happens and can detach a cycle from the root, as the unfixed Go did.
WouldCycle(c, dst) == dst \in Below(kids, c)

Move(c, dst, sib, signals) ==
  LET src == par[c]
      k1 == [kids EXCEPT ![src] = Remove(@, c)]
      k2 == [k1 EXCEPT ![dst] = IF sib = 0 THEN Append(@, c)
                                ELSE InsertBefore(@, c, sib)]
      ups == IF dst = src THEN <<dst>> ELSE <<dst, src>>
  IN /\ c \in Created /\ HasParent(c)
     /\ LiveDest(dst)
     /\ (~WouldCycle(c, dst) \/ ~RejectCycleMoves)
     /\ kids' = k2
     /\ par' = [par EXCEPT ![c] = dst]
     /\ nodes' = IF RestoreRemovedToNodes THEN nodes \cup {c} ELSE nodes
     /\ Relayout(signals)
     /\ out' = out \o LayoutIf(signals, ups)
                   \o CDIf(src, kids, k1) \o CDIf(dst, k1, k2)
     /\ UNCHANGED <<label, lastId, menuShut>>

RejectMove(c, dst) ==
  /\ c \in Created /\ HasParent(c)
  /\ LiveDest(dst)
  /\ WouldCycle(c, dst)
  /\ RejectCycleMoves
  /\ UNCHANGED <<nodes, kids, par, label, lastId, rev, revLog, out, menuShut>>

AppendChild(c, dst) ==
  \/ Move(c, dst, 0, AppendSignalsLayout)
  \/ RejectMove(c, dst)

\* MoveBefore(item, item) is a no-op in the fixed code. Cycle moves of
\* item under a descendant go through RejectMove when the fact is TRUE.
MoveBefore(c, sib) ==
  \/ /\ sib = c
     /\ UNCHANGED <<nodes, kids, par, label, lastId, rev, revLog, out, menuShut>>
  \/ /\ sib \in Created /\ sib # c /\ HasParent(sib)
     /\ \/ Move(c, par[sib], sib, MoveBeforeSignalsLayout)
        \/ RejectMove(c, par[sib])

\* The parent each new signal adds to Menu.dirty: updateLayout adds the
\* node it names, and emitPropertiesUpdated adds the item's parent.
DirtyFrom(msgs) ==
  {msgs[i].parent : i \in {j \in DOMAIN msgs : msgs[j].t = "layout"}}
  \cup {par'[msgs[i].id] : i \in {j \in DOMAIN msgs : msgs[j].t = "props"}}

\* One app call. Each is its own definition so TLC names the step. It
\* comes after the method's own action, so out', par', and nodes' are set.
AppCall == /\ ops < MaxOps
           /\ ops' = ops + 1
           /\ dirty' = (dirty \cup DirtyFrom(SubSeq(out', Len(out) + 1, Len(out'))))
                       \ (nodes \ nodes')
           /\ UNCHANGED <<calls, served, hv, want, hostVars>>

AppAddsItem == (\E p \in {Root} \cup Created : AddChild(p)) /\ AppCall
AppSetsLabel == (\E n \in Created : SetLabel(n)) /\ AppCall
AppRemovesItem == (\E n \in Created : RemoveItem(n)) /\ AppCall
AppAppendsChild == (\E c \in Created, d \in {Root} \cup Created : AppendChild(c, d)) /\ AppCall
AppMovesBefore == (\E c, s \in Created : MoveBefore(c, s)) /\ AppCall

-----------------------------------------------------------------------------
(* The item's side of GetLayout, GetGroupProperties, and AboutToShow, in   *)
(* dbusmenu.go and godbus.                                                 *)

\* godbus runs each call on its own goroutine. GetLayout builds its reply
\* under Menu.m. GetGroupProperties reads every id in the call that is in
\* Menu.nodes under Menu.m. AboutToShow reads Menu.dirty under Menu.m.
\* Without LateReply, the method writes its reply with conn.Send before it
\* unlocks, so building and writing are one step. With LateReply, godbus
\* writes the reply as a later step.
ReplyTo(c) ==
  CASE c.kind = "layout" ->
         [t |-> "layout-reply", gen |-> c.gen, view |-> View(kids, label)]
    [] c.kind = "props" ->
         [t |-> "props-reply", gen |-> c.gen,
          vals |-> [n \in c.ids \cap nodes |-> [l |-> label[n], c |-> CD(kids, n)]]]
    [] c.kind = "show" ->
         [t |-> "show-reply", val |-> Root \in dirty]

(* With ShowFollowsWithLayout, AboutToShow emits LayoutUpdated(rev, id)    *)
(* after its reply, still under Menu.m, when it replies true or the node   *)
(* has no children: the cases where Plasma swallows the next LayoutUpdated *)
(* for that id. With LateReply the signal goes out first and godbus writes *)
(* the reply later.                                                        *)
ShowFollow(c) ==
  IF /\ c.kind = "show"
     /\ ShowFollowsWithLayout
     /\ (Root \in dirty \/ Len(kids[Root]) = 0)
  THEN <<LayoutMsg(rev, Root)>>
  ELSE <<>>

Serve(c) ==
  /\ calls' = calls \ {c}
  /\ IF LateReply
     THEN /\ served' = served \cup {ReplyTo(c)}
          /\ out' = out \o ShowFollow(c)
     ELSE /\ out' = out \o <<ReplyTo(c)>> \o ShowFollow(c)
          /\ UNCHANGED served
  \* buildChildren removes each node GetLayout(0, -1) walks from Menu.dirty.
  /\ dirty' = IF c.kind = "layout" THEN dirty \ Below(kids, Root) ELSE dirty
  /\ UNCHANGED <<nodes, kids, par, label, rev, lastId, ops, hv, want,
                 revLog, menuShut, hostVars>>

\* godbus writes a reply after the method returns, with LateReply.
Reply(r) ==
  /\ served' = served \ {r}
  /\ out' = Append(out, r)
  /\ UNCHANGED <<nodes, kids, par, label, rev, lastId, ops, calls, hv, want,
                 revLog, menuShut, dirty, hostVars>>

-----------------------------------------------------------------------------
(* The host: DBusClient._onSignal, _onPropertiesUpdated,                   *)
(* _layoutUpdateUpdateAsync, _doLayoutUpdate, and _requestProperties in     *)
(* the GNOME extension's dbusMenu.js. A new layout update cancels the       *)
(* previous one and the GetGroupProperties call it started.                 *)

RequestLayout ==
  /\ want' = want + 1
  /\ calls' = calls \cup {[kind |-> "layout", gen |-> want + 1]}

\* gnome-closed defers signals while its menu is closed and its root has
\* children.
Deferring == host = "gnome-closed" /\ ~active /\ Len(hv[Root].k) > 0

Host ==
  LET m == Head(out) IN
  /\ out # <<>>
  /\ out' = Tail(out)
  /\ CASE m.t = "layout" /\ Deferring ->
            /\ layoutFlag' = TRUE
            /\ UNCHANGED <<hv, want, calls, propsFlag, rootShown>>
       [] m.t = "layout" /\ host = "qt" /\ m.parent = Root /\ rootShown ->
            /\ rootShown' = FALSE
            /\ UNCHANGED <<hv, want, calls, layoutFlag, propsFlag>>
       [] m.t = "layout" ->
            /\ RequestLayout
            /\ UNCHANGED <<hv, layoutFlag, propsFlag, rootShown>>
       [] m.t = "props" /\ Deferring ->
            /\ propsFlag' = TRUE
            /\ UNCHANGED <<hv, want, calls, layoutFlag, rootShown>>
       [] m.t = "props" ->
            /\ hv' = IF m.id \in DOMAIN hv
                     THEN [hv EXCEPT ![m.id][m.f] = m.v] ELSE hv
            /\ UNCHANGED <<want, calls, layoutFlag, propsFlag, rootShown>>
       [] m.t = "layout-reply" ->
            LET new == DOMAIN m.view \ DOMAIN hv IN
            \* GNOME cancels a GetLayout in flight when a newer one starts,
            \* so a reply from an older one is dropped. Plasma applies every
            \* reply it gets.
            /\ hv' = IF m.gen = want \/ host = "qt" THEN m.view ELSE hv
            /\ calls' = IF m.gen = want /\ new # {} /\ host # "qt"
                        THEN calls \cup {[kind |-> "props", gen |-> want, ids |-> new]}
                        ELSE calls
            /\ UNCHANGED <<want, layoutFlag, propsFlag, rootShown>>
       [] m.t = "props-reply" ->
            /\ hv' = IF m.gen = want
                     THEN [n \in DOMAIN hv |->
                             IF n \in DOMAIN m.vals
                             THEN [hv[n] EXCEPT !.l = m.vals[n].l, !.c = m.vals[n].c]
                             ELSE hv[n]]
                     ELSE hv
            /\ UNCHANGED <<want, calls, layoutFlag, propsFlag, rootShown>>
       [] m.t = "show-reply" /\ host = "qt" ->
            IF m.val \/ Len(hv[Root].k) = 0
            THEN /\ rootShown' = TRUE
                 /\ RequestLayout
                 /\ UNCHANGED <<hv, layoutFlag, propsFlag>>
            ELSE UNCHANGED <<hv, want, calls, layoutFlag, propsFlag, rootShown>>
       [] m.t = "show-reply" ->
            IF m.val
            THEN /\ RequestLayout
                 /\ UNCHANGED <<hv, layoutFlag, propsFlag, rootShown>>
            ELSE UNCHANGED <<hv, want, calls, layoutFlag, propsFlag, rootShown>>
  /\ UNCHANGED <<nodes, kids, par, label, rev, lastId, ops, served, revLog,
                 menuShut, dirty, host, active, opens>>

(* The user opens the menu. gnome-closed refetches what it deferred:       *)
(* the layout if flagged, else every known item's properties. Both hosts   *)
(* send AboutToShow(0).                                                    *)
HostOpens ==
  /\ host # "gnome-open"
  /\ ~active
  /\ opens < MaxOpens
  /\ active' = TRUE
  /\ opens' = opens + 1
  /\ layoutFlag' = FALSE
  /\ propsFlag' = FALSE
  /\ LET show == [kind |-> "show"]
         props == [kind |-> "props", gen |-> want, ids |-> DOMAIN hv \ {Root}]
     IN IF host = "gnome-closed" /\ layoutFlag
        THEN /\ want' = want + 1
             /\ calls' = calls \cup {show, [kind |-> "layout", gen |-> want + 1]}
        ELSE IF host = "gnome-closed" /\ propsFlag
        THEN /\ calls' = calls \cup {show, props}
             /\ UNCHANGED want
        ELSE /\ calls' = calls \cup {show}
             /\ UNCHANGED want
  /\ UNCHANGED <<nodes, kids, par, label, rev, lastId, ops, out, served, hv,
                 revLog, menuShut, dirty, host, rootShown>>

\* The user closes the menu.
HostCloses ==
  /\ host # "gnome-open"
  /\ active
  /\ active' = FALSE
  /\ UNCHANGED <<nodes, kids, par, label, rev, lastId, ops, out, calls, served,
                 hv, want, revLog, menuShut, dirty, host, layoutFlag, propsFlag,
                 rootShown, opens>>

ItemServes == \E c \in calls : Serve(c)
ReplyWritten == \E r \in served : Reply(r)

\* End state: no call is in flight, and no further app call is possible.
Done ==
  /\ out = <<>> /\ calls = {} /\ served = {}
  /\ ops = MaxOps
  /\ (host = "gnome-open" \/ opens = MaxOpens)
  /\ UNCHANGED vars

Next ==
  \/ AppAddsItem
  \/ AppSetsLabel
  \/ AppRemovesItem
  \/ AppAppendsChild
  \/ AppMovesBefore
  \/ ItemServes
  \/ ReplyWritten
  \/ Host
  \/ HostOpens
  \/ HostCloses
  \/ Done

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* Properties.                                                              *)

TypeOK ==
  /\ nodes \subseteq Ids
  /\ rev \in Nat
  /\ want \in Nat
  /\ menuShut \in BOOLEAN
  /\ dirty \subseteq NodeIds
  /\ host \in {"gnome-open", "gnome-closed", "qt"}

\* Nothing is on its way between the item and the host.
Settled == out = <<>> /\ calls = {} /\ served = {}

Shown == View(kids, label)

\* What the host shows matters while its menu is open.
Watched == Settled /\ active

SameLayout ==
  [n \in DOMAIN hv |-> hv[n].k] = [n \in DOMAIN Shown |-> Shown[n].k]

\* Once settled with its menu open, a GNOME host shows the same items in
\* the same order.
LayoutConverges == (Watched /\ host # "qt") => SameLayout

\* The same for Plasma's libdbusmenuqt.
QtLayoutConverges == (Watched /\ host = "qt") => SameLayout

\* Once settled with its menu open, every item the host shows has the
\* app's label and children-display.
PropsConverge ==
  Watched => \A n \in DOMAIN hv \cap DOMAIN Shown :
               hv[n].l = Shown[n].l /\ hv[n].c = Shown[n].c

\* Every layout change carries a revision newer than every earlier one.
RevisionsIncrease ==
  \A i \in 1..(Len(revLog) - 1) : revLog[i] < revLog[i + 1]

\* A label change never sends LayoutUpdated.
LabelChangeKeepsMenuOpen == ~menuShut

=============================================================================
