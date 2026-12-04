# Promotion and Pricing Engine

## What I optimized for

A promotion engine can return the right total and still be hard to trust. A cashier needs a clear reason for the price, and an auditor needs to reproduce it later. I designed this service around both needs: find a good valid price quickly, then save enough information to explain and replay that quote.

The hardest part is choosing discounts that work together. A greedy choice can look good on one item and leave the rest of the cart with a worse total. I use a greedy selection as an early answer, then a bounded branch-and-bound search to look for a better combination. The search sorts candidates in a stable order and prunes a branch when its best possible saving cannot beat the current answer. It checks at most 5,000 search nodes and keeps at most 12,000 offers. That cap protects response time; on a difficult cart, the answer is deterministic but may not be globally optimal.

## Components

```mermaid
flowchart LR
  Client[Store or channel client] --> Nginx[nginx]
  Nginx --> A1[Go API replica 1\ncompiled rule cache]
  Nginx --> A2[Go API replica 2\ncompiled rule cache]
  A1 <--> DB[(PostgreSQL)]
  A2 <--> DB
  DB -. publish notification and polling .-> A1
  DB -. publish notification and polling .-> A2
  Harness[Generator, load and invariant checks] --> Nginx
  Harness --> Mock[Mock branch, till and customer services]
```

nginx sends requests to either Go replica. Each replica keeps a compiled copy of the active rules so the pricing calculation does not fetch rules from the database. PostgreSQL stores the durable records and coordinates changes that must be safe across replicas. The harness is separate from the application; it creates test data, provides mock services, and checks the live API.

## Data model

| Record | What it keeps |
| --- | --- |
| `rule_sets` and `active_rule_set` | Immutable JSON rule versions and the version currently being published. |
| `quotes` | Cart, customer and branch, rule version, total, trace, line allocations, and visit/claim context for replay. |
| `promotion_claims` | Customer, rule and quote IDs, status, and expiry. A partial unique index allows one active claim per customer and rule. |
| `quote_returns` | Refunded line IDs and amounts. The quote/line key prevents refunding the same line twice. |

## Consistency choices

Publishing first validates and compiles a draft, then writes the immutable rule version and moves the active pointer in one PostgreSQL transaction. PostgreSQL sends a notification to both replicas. Each replica swaps its active rules pointer atomically; a two-second poll and reconnect loop catches missed notifications. During propagation, replicas can temporarily serve different active versions, so a quote reads the local pointer once and records that version. That keeps an individual quote internally consistent. Replay uses the saved version, not whichever rules happen to be active later.

Pricing itself uses only the compiled rules and the context supplied for the cart. Creating a quote still checks existing claims and stores the quote in PostgreSQL, but it does not reserve an offer. Redemption is the state-changing step. It takes transaction-scoped advisory locks for each customer/rule pair and writes reservations in one database transaction. This makes two branches competing for the same offer wait on the same lock. A reservation expires after 15 minutes; confirmation marks it redeemed for 30 days. The client can release an abandoned reservation, and a minute-level sweeper clears expired ones.

All amounts use integer minor units. Order-level discounts are split with the largest-remainder method; ties go to the last cart line. A return uses the stored amount paid for each line, so the refund is based on the original quote rather than a new calculation.

## Failure handling and limits

- **PostgreSQL is unavailable:** health checks report failure. Requests that need the database, such as publishing rules, checking claims, saving quotes, replaying, or redeeming, return an error rather than acknowledging work they could not complete.
- **A replica misses a publish notification:** it reconnects and polls PostgreSQL, then refreshes its compiled rules. Quotes still record whichever single version that replica used.
- **A redemption request races another branch:** the database lock serializes the customer/rule pair. The losing request is repriced without that offer. A failed transaction rolls back, and a retry for the same quote is idempotent.
- **An input rule or cart is invalid:** validation rejects it before pricing. If the search budget runs out, the best result found so far is returned with deterministic tie-breaking; it is not guaranteed to be the global best.

I left out a customer-facing storefront, cloud deployment, real branch/till/customer integrations, and a guarantee of globally optimal results for every adversarial cart. The local Compose stack and mocks keep the hard parts testable without those dependencies. The latest unprofiled run on this development machine did not meet the 200 rps and 50 ms p95 targets together. Other local containers were active, so the next performance step is to repeat the test on an isolated host before making a capacity claim.
