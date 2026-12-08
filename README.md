# sol-stacker

A declarative, maker-only spot trading agent for **Coinbase Advanced Trade**, built to **accumulate SOL**, not fiat profit. Written in Go, designed for Google Cloud Run.

> **Status: early build.** Only read-only tooling exists. **Nothing in this repo can place an order yet.** See [`docs/DESIGN.md`](docs/DESIGN.md).

## How it works

A level-triggered reconciler, in the style of a Kubernetes controller. You declare each bucket's policy in a spec, and the reconciler converges Coinbase's actual orders toward it. Fills only wake the reconciler. Every run re-reads the real state, so a missed event or a restart can't cause duplicate orders.

## Safety rules (non-negotiable)

- **Every order is post-only, limit GTC.** Taker fees are never paid.
- **Spot only.** No margin, derivatives or stop-losses, and no sale at a SOL loss.
- **Every cycle must end with more SOL than it started with**, after fees on both legs, checked again after rounding (`internal/invariant`).
- **Buckets are isolated.** The staking reserve and manual deposits are never touched.
- **Approval mode first.** Orders are proposed on Telegram and placed only after a human approves them.
- **Trade-only API keys** (no withdraw or transfer scope) in a cloud secrets manager, never in this repo.
- **Fail closed.** On any inconsistency, pause and alert.

## What's here

| Path | What it is |
|---|---|
| `internal/invariant` | The fee-aware buy-back maths and rounding, with a property test |
| `internal/coinbase` | A **GET-only** Coinbase client. A test fails if a write method is ever added. |
| `internal/ledger` | Folds fills into per-product totals, deduplicated by trade ID |
| `cmd/inspect` | Read-only report of your account: fees, balances, open orders, fill history |
| `docs/` | Design and decision records |

## Run the read-only check

1. In Coinbase Developer Platform, create an API key with **View only** permission. Do not enable Trade or Transfer for this step.
2. Export the credentials (see `.env.example`). Never commit them or paste them into chat.
3. Run:

```sh
go run ./cmd/inspect --products SOL-BTC,SOL-USDC --reserve 1.113
```

It prints your fee tier, portfolios, balances, product increments, open orders (flagging any that are not post-only), and your fill history per product.

## Develop

```sh
go vet ./... && go test ./...
```
