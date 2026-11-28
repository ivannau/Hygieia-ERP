------------------------------ MODULE Stock --------------------------------
(**
 * Batch stock under concurrent dispensing.
 *
 * NoNegative guards the quantity. StaleQty models a read-then-write
 * implementation that observes quantities in one step and writes from that
 * stale view; TLC must find the negative quantity.
 *)
EXTENDS Naturals

CONSTANT StaleQty

Batches == {"b1", "b2"}
Orders == {"o1", "o2", "o3", "o4"}

VARIABLES qty, served, view

vars == <<qty, served, view>>

Init == /\ qty = [b \in Batches |-> 2]
        /\ served = {}
        /\ view = [b \in Batches |-> 2]

ReadQty == /\ view' = qty
           /\ UNCHANGED <<qty, served>>

Dispense(o, b) ==
    LET available == IF StaleQty THEN view[b] ELSE qty[b]
    IN /\ o \in Orders
       /\ o \notin served
       /\ b \in Batches
       /\ available > 0
       /\ qty' = [qty EXCEPT ![b] = qty[b] - 1]
       /\ served' = served \cup {o}
       /\ UNCHANGED view

Next == ReadQty \/ \E o \in Orders, b \in Batches : Dispense(o, b)

Spec == Init /\ [][Next]_vars

NoNegative == \A b \in Batches : qty[b] >= 0
=============================================================================
