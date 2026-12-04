# Promotion and Pricing Engine — Design

## Goal and hard core

The service prices carts for a multi-branch retailer while keeping each result explainable and replayable. The hard part is choosing the lowest valid combination of discounts without applying a non-stackable promotion to the same unit twice, and doing so consistently while rules change and customers redeem limited offers concurrently.

I keep rule evaluation in memory so a quote does not query PostgreSQL for rules. Rules are validated, compiled, and indexed by item and category when published or refreshed. Candidate discounts are sorted deterministically, then a bounded branch-and-bound search compares valid combinations. A greedy result seeds the search; a suffix-saving upper bound prunes branches that cannot beat it. Search visits at most 5,000 nodes and considers at most 12,000 offers. That keeps work bounded, but a difficult cart can hit the limit and return the best result found so far rather than a guaranteed global optimum. Tie-breaking uses priority, rule ID, and unit IDs so replicas produce a stable trace.

## Components

```mermaid
flowchart LR
  Client[Store or channel client] --> Nginx[nginx]
  Nginx --> A1[Go API replica 1]
  Nginx --> A2[Go API replica 2]
  A1 <--> DB[(PostgreSQL)]
  A2 <--> DB
  A1 --> R1[Compiled local rule registry]
  A2 --> R2[Compiled local rule registry]
  DB -. LISTEN/NOTIFY plus polling .-> R1
  DB -. LISTEN/NOTIFY plus polling .-> R2
  Harness[Generator, mock services, load and invariant checks] --> Nginx
  Harness --> Mock[Mock external services]
```

nginx routes HTTP traffic across two stateless API replicas. Each replica has an immutable active compiled rule set. PostgreSQL is the durable source for rule versions, quotes, line allocations, returns, and redemption claims. The separate harness generates carts and rules, supplies mock branch/till/customer services, and checks behavior against the live stack.

## Data model

- `rule_sets` stores each immutable version and its JSON rules. `active_rule_set` points to the currently published version.
- `quotes` stores the original cart, customer and branch IDs, rule version, total in integer minor units, pricing trace, per-line allocations, and visit/claim context needed for replay.
- `promotion_claims` stores a customer/rule/quote claim with `reserved`, `redeemed`, or `released` status and an expiry. A partial unique index permits only one active claim per customer and rule.
- `quote_returns` records returned line IDs and refund amounts; `(quote_id, line_id)` prevents a line from being refunded twice.

## Consistency and request flow

Publishing validates and compiles the rules first, then stores the new immutable version and updates the active pointer in one PostgreSQL transaction. A notification tells replicas to refresh; a two-second poll and reconnect loop recover missed notifications. Replicas can briefly serve adjacent versions during propagation, so each quote reads its local active pointer once and records that version. A quote never combines rules from two versions. Replay loads the quote’s recorded version, even after newer versions are active.

Pricing itself uses only the compiled rules and supplied context. Quote creation still reads active redemption claims and writes the resulting quote to PostgreSQL. It does not reserve a claim. Redemption takes transaction-scoped advisory locks keyed by customer and rule, then reserves all eligible claims in a database transaction. This serializes the same customer/rule across replicas. Reservations expire after 15 minutes; confirmation changes them to redeemed for 30 days. Clients can release abandoned reservations, and a minute-level sweeper releases expired claims.

Order-level discounts are apportioned in integer minor units with largest remainder; equal remainders go to the last cart line. Stored paid amounts drive partial-return refunds, avoiding a fresh allocation that could differ from the original quote.

## Failure handling and scope

If PostgreSQL is unavailable, health checks fail and quote persistence, publishing, replay, or redemption returns an error; the service does not acknowledge an unrecorded quote or claim. A listener outage is retried, with polling restoring the active rule cache. A claim transaction either commits as a whole or rolls back, making retries safe. Invalid rules and carts are rejected before pricing. The bounded-search fallback remains deterministic but may be suboptimal when its node budget is exhausted.

I deliberately left out a customer-facing storefront, cloud deployment, a message broker, real integrations to branch/till/customer systems, and a guarantee of globally optimal pricing for every adversarial cart. The mocks and local Docker Compose stack make the consistency and pricing behavior testable without those dependencies. The latest recorded no-restart benchmark did not meet the requested 200 rps and 50 ms p95 together, so I do not claim that target is satisfied; it needs a cleaner isolated-host measurement and further performance work.
