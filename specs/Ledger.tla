------------------------------ MODULE Ledger -------------------------------
(**
 * Posting versus period close.
 *
 * The atomic model checks that no journal can be posted into a closed period.
 * The stale-read mutant models the same logic with the period state observed in
 * one step and used in a later step. TLC must find the violation there, which
 * proves the invariant is not vacuous.
 *)
EXTENDS Naturals

CONSTANTS Journals, StaleRead

VARIABLES period, posted, closedWith, readView

vars == <<period, posted, closedWith, readView>>

Init == /\ period = "open"
        /\ posted = {}
        /\ closedWith = {}
        /\ readView = "open"

\* One step that observes the period state, separate from the write.
ReadView == /\ readView' = period
            /\ UNCHANGED <<period, posted, closedWith>>

Post(j) ==
    LET allowed == IF StaleRead THEN readView = "open" ELSE period = "open"
    IN /\ allowed
       /\ j \in Journals
       /\ j \notin posted
       /\ posted' = posted \cup {j}
       /\ UNCHANGED <<period, closedWith, readView>>

Close == /\ period = "open"
         /\ closedWith' = posted
         /\ period' = "closed"
         /\ UNCHANGED <<posted, readView>>

Next == \/ ReadView
        \/ Close
        \/ \E j \in Journals : Post(j)

Spec == Init /\ [][Next]_vars

NoPostAfterClose == period = "closed" => posted = closedWith
=============================================================================
