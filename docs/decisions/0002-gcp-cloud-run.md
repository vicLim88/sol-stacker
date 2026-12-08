# 0002: Deploy on Google Cloud (Cloud Run + Cloud Tasks + Firestore)

**Status:** Accepted (2026-12-08)

## Context

Orders rest for hours or days, so a once-a-minute level-triggered reconcile is enough. The design needs scheduled wake-ups, one worker per bucket at a time, small durable state, secrets storage and a public endpoint for Telegram approvals. A Singapore-region deployment is preferred. AWS (EventBridge, SQS FIFO, Lambda, DynamoDB) was the first sketch and is equivalent.

## Decision

Google Cloud, region `asia-southeast1`:

- Cloud Scheduler wakes the reconciler every minute.
- Cloud Tasks (`maxConcurrentDispatches = 1` per bucket queue) gives the single-writer guarantee.
- Cloud Run runs the Go reconciler (private) and a small public Telegram-callback service.
- Firestore holds spec, ledger, intents and staged plans.
- Secret Manager holds the Coinbase key and the Telegram token.

## Consequences

- Expected cost of about US$0-2 a month before any always-on WebSocket listener.
- The listener, when added, only enqueues "reconcile bucket X". It never trades.
- A fixed egress IP (to restrict the Coinbase key) needs Cloud NAT and is optional.
- Moving to AWS later is a deployment change only, because the planner and loop do not depend on the platform.
