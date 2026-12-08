# sol-stacker

A declarative, maker-only spot trading agent for **Coinbase Advanced Trade**, built to **accumulate SOL**, not fiat profit.

> **Status: design phase.** See [`docs/DESIGN.md`](docs/DESIGN.md). No trading code exists yet.

## How it works

A level-triggered reconciler, in the style of a Kubernetes controller. You declare each bucket's policy in a spec, and the reconciler converges Coinbase's actual orders toward it. Fills only wake the reconciler. Every run re-reads the real state, so a missed event or a restart can't cause duplicate orders.

## Safety rules (non-negotiable)

- **Every order is post-only, limit GTC.** Taker fees are never paid.
- **Spot only.** No margin, derivatives or stop-losses, and no sale at a SOL loss.
- **Every cycle must end with more SOL than it started with**, after fees on both legs, checked again after rounding.
- **Buckets are isolated.** The staking reserve and manual deposits are never touched.
- **Approval mode first.** Orders are proposed on Telegram and placed only after a human approves them.
- **Trade-only API keys** (no withdraw or transfer scope), kept in a cloud secrets manager and never in this repo.
- **Fail closed.** On any inconsistency, pause and alert.
