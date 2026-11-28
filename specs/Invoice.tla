------------------------------ MODULE Invoice -------------------------------
(**
 * Invoice lifecycle: draft, issued, partially paid, paid, void.
 *
 * Payments are indexed commands. A command is enabled once, so a repeated
 * command cannot be applied twice. Void is possible only while nothing has been
 * paid.
 *
 * StaleStatus models a check-then-act implementation: the lifecycle state is
 * observed in one step and the payment is written from that stale view. TLC
 * must find the overpayment, which proves the invariants are not vacuous.
 *)
EXTENDS Naturals, Sequences

CONSTANT Total, StaleStatus

Amounts == <<40, 60, 70>>
Cmds == 1..Len(Amounts)

VARIABLES status, paid, processed, view

vars == <<status, paid, processed, view>>

Init == /\ status = "draft"
        /\ paid = 0
        /\ processed = {}
        /\ view = "draft"

ReadStatus == /\ view' = status
              /\ UNCHANGED <<status, paid, processed>>

Issue == /\ status = "draft"
         /\ status' = "issued"
         /\ UNCHANGED <<paid, processed, view>>

Pay(i) ==
    LET visible == IF StaleStatus THEN view ELSE status
    IN /\ visible \in {"issued", "partiallyPaid"}
       /\ i \in Cmds
       /\ i \notin processed
       /\ (StaleStatus \/ paid + Amounts[i] <= Total)
       /\ paid' = paid + Amounts[i]
       /\ processed' = processed \cup {i}
       /\ status' = IF paid + Amounts[i] = Total
                    THEN "paid" ELSE "partiallyPaid"
       /\ UNCHANGED view

Void == /\ status \in {"draft", "issued"}
        /\ status' = "void"
        /\ UNCHANGED <<paid, processed, view>>

Next == Issue \/ Void \/ ReadStatus \/ \E i \in Cmds : Pay(i)

Spec == Init /\ [][Next]_vars

PaidWithinTotal == paid <= Total
PaidMeansFull == status = "paid" => paid = Total
VoidMeansUnpaid == status = "void" => paid = 0

Inv == PaidWithinTotal /\ PaidMeansFull /\ VoidMeansUnpaid
=============================================================================
