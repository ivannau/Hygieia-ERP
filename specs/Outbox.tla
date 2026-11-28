------------------------------ MODULE Outbox -------------------------------
(**
 * Transactional outbox with at-least-once delivery and an idempotent consumer.
 *
 * AppliedOnce requires the effect count to equal the number of distinct events
 * applied. NoDedupe removes the consumer's deduplication; TLC must find the
 * double application.
 *)
EXTENDS Naturals, FiniteSets

CONSTANT Events, NoDedupe

VARIABLES outbox, delivered, applied, processed

vars == <<outbox, delivered, applied, processed>>

Init == /\ outbox = {}
        /\ delivered = [e \in Events |-> 0]
        /\ applied = 0
        /\ processed = {}

Produce(e) == /\ e \in Events
              /\ e \notin outbox
              /\ outbox' = outbox \cup {e}
              /\ UNCHANGED <<delivered, applied, processed>>

Deliver(e) == /\ e \in outbox
              /\ delivered[e] < 3
              /\ delivered' = [delivered EXCEPT ![e] = delivered[e] + 1]
              /\ UNCHANGED <<outbox, applied, processed>>

Consume(e) == /\ delivered[e] > 0
              /\ IF NoDedupe THEN TRUE ELSE e \notin processed
              /\ applied' = applied + 1
              /\ processed' = processed \cup {e}
              /\ UNCHANGED <<outbox, delivered>>

Next == \E e \in Events : Produce(e) \/ Deliver(e) \/ Consume(e)

Spec == Init /\ [][Next]_vars

AppliedOnce == applied = Cardinality(processed)
=============================================================================
