# SOL Stacker: design exploration

*Status: exploration, no code yet. Last revised 2026-12-08.*

A spot-only, maker-only agent on Coinbase Advanced Trade. Its only goal is to **end each trading cycle holding more SOL than it started with**. The design is a level-triggered reconciler: a declarative spec states the desired state, and a pure planner converges Coinbase's actual orders toward it.

> **Before you build:** anything below marked **[verify]** is Coinbase API behaviour I am confident about but that you should confirm in the sandbox or with a tiny live order before relying on it.

---

## 0. Summary of the recommendations

| Question | Recommendation |
|---|---|
| Source of truth | **Coinbase is the truth for fills and orders.** The database holds the spec, the bucket ledger (derived from fills, and rebuildable from Coinbase history) and order intents. |
| Trigger model | **Level-triggered, not edge-triggered.** WebSocket events and Telegram callbacks only *wake* the reconciler. Every run re-reads actual state and recomputes the plan from scratch. A missed event costs latency, never correctness. |
| Idempotency | Deterministic `client_order_id` per (bucket, cycle, leg, revision), written to an intent log *before* submit. One writer at a time (serial queue + conditional writes). |
| Bucket isolation | Use **one Coinbase portfolio per bucket**, with an API key scoped to that portfolio, if your Singapore account supports portfolios **[verify]**. The staking reserve then sits where the key cannot reach it. Software ledgers are the fallback, not the main defence. |
| Stack | **AWS ap-southeast-1:** EventBridge Scheduler + SQS FIFO + one Lambda reconciler + DynamoDB + Secrets Manager + a Function URL for Telegram. Should cost a few US$ a month. Add the WebSocket listener later, as a small always-on container that only pokes the queue. |
| Phase 1 | `mode: approval` + `dry_run: true` until the planner's output has matched your manual decisions for a few weeks. |

---

## 1. Declarative schema and reconciliation model

### 1.1 Four kinds of state, kept apart

```
Spec (desired, human-authored, versioned)    ──┐
Ledger (per-bucket inventory, derived)       ──┼──► plan() ──► DesiredOrders ──► diff ──► Actions ──► gate ──► Coinbase
Observed (open orders, new fills, balances)  ──┘                                   ▲
Intents (what we said we'd do, write-ahead) ───────────────────────────────────────┘
```

* **Spec**: what you want. Pure configuration, in Git, loaded into the database with a version number.
* **Ledger**: what each bucket owns. It is an event-sourced fold over fills, deduplicated by Coinbase `trade_id`. It can be rebuilt from Coinbase fill history at any time, so the database is a cache and not a single point of truth.
* **Observed**: a fresh snapshot fetched at the start of every reconcile.
* **Intents**: a write-ahead log of the orders we decided to place or cancel. They make crash recovery deterministic.

`plan()` must be a **pure function** (no I/O, no clock reads except a `now` argument). That makes it unit-testable and property-testable, and replayable against historical fills.

### 1.2 Bucket spec (Pydantic sketch)

```python
from decimal import Decimal
from enum import Enum
from pydantic import BaseModel, Field, model_validator

class Mode(str, Enum):
    approval = "approval"      # stage the plan, ask on Telegram, execute on approve
    autonomous = "autonomous"  # execute the plan directly
    paused = "paused"          # observe and ledger only; place nothing, cancel nothing

class SwingPolicy(BaseModel):
    # SOL-denominated net gain per closed cycle, AFTER both maker fees.
    # This is the invariant; spreads are derived from it.
    min_net_gain: Decimal = Decimal("0.005")     # 0.5%: hard floor, the planner never goes below it
    target_net_gain: Decimal = Decimal("0.015")  # 1.5%: default buy-back target
    max_net_gain: Decimal = Decimal("0.035")     # 3.5%: ceiling, so the bucket isn't parked forever
    sell_anchor: str = "last_buy_price"          # or "manual" (use sell_price below)
    sell_markup: Decimal = Decimal("0.02")       # sell = anchor * (1 + markup)
    sell_price: Decimal | None = None            # only with sell_anchor = manual

class BucketSpec(BaseModel):
    id: str                                      # "sol-btc-swing"
    product_id: str                              # "SOL-BTC"
    portfolio_uuid: str | None = None            # Coinbase portfolio, if used for isolation
    mode: Mode = Mode.approval
    dry_run: bool = True
    policy: SwingPolicy
    min_counter_order_base: Decimal = Decimal("0.05")  # don't place counters smaller than this (SOL)
    adopt_order_ids: list[str] = []              # existing orders this bucket takes ownership of
    max_orders_per_day: int = 6                  # circuit breaker
    max_price_deviation: Decimal = Decimal("0.25")  # refuse orders >25% from mid (fat-finger guard)

    @model_validator(mode="after")
    def gains_ordered(self):
        p = self.policy
        assert 0 < p.min_net_gain <= p.target_net_gain <= p.max_net_gain
        return self

class Spec(BaseModel):
    version: int
    fee_rate_assumed: Decimal = Decimal("0.0009")   # planner halts if the live maker rate is higher
    reserve_sol: Decimal = Decimal("1.113")          # never touched; used only for the balance check
    buckets: list[BucketSpec]
```

As YAML, which lives in Git:

```yaml
version: 7
fee_rate_assumed: "0.0009"
reserve_sol: "1.113"
buckets:
  - id: sol-btc-swing
    product_id: SOL-BTC
    mode: approval
    dry_run: false
    adopt_order_ids: ["<existing SELL @ 0.0013750 order id>"]
    policy: { min_net_gain: "0.005", target_net_gain: "0.015", sell_anchor: last_buy_price, sell_markup: "0.02" }
  - id: sol-usdc-swing
    product_id: SOL-USDC
    mode: approval
    dry_run: false
    adopt_order_ids: ["<existing SELL @ 71.50 order id>"]
    policy: { min_net_gain: "0.005", target_net_gain: "0.02", sell_anchor: manual, sell_price: "71.50" }
```

**A note on your 0.25% minimum spread.** With 0.09% maker fees on both legs, the break-even price ratio is `(1+f)/(1−f) = 1.0018`. A 0.25% spread therefore nets only about **+0.07% SOL**, which a single rounding tick can wipe out. I'd express the invariant as *minimum net SOL gain* (for example 0.5%) and derive the spread from it, rather than the other way round.

Your own history shows why: `1.006 → 1.004` was a cycle that **lost** coin. The guardrail below would have refused to place that buy-back.

### 1.3 Bucket ledger and the cycle model

Each bucket alternates between two phases. A *cycle* always starts and ends in SOL, because SOL is the unit you measure success in.

```python
class Cycle(BaseModel):
    n: int                          # cycle number, monotonic per bucket
    sol_in: Decimal                 # SOL committed to the sell leg
    sol_sold: Decimal = 0           # cumulative SOL actually filled on the sell leg
    quote_received: Decimal = 0     # net of fees, from the fills (not computed from the rate)
    quote_spent: Decimal = 0        # gross incl. fees, on the buy leg
    sol_bought: Decimal = 0

class BucketLedger(BaseModel):
    bucket_id: str
    free_sol: Decimal               # owned by the bucket, not in an order
    free_quote: Decimal             # BTC or USDC owned by the bucket, not in an order
    cycle: Cycle
    seen_trade_ids: set[str]        # dedupe (or a DynamoDB item per trade_id with a conditional put)
    fills_cursor: str               # last processed fill time / sequence
    version: int                    # optimistic concurrency
```

**The core invariant (fees in quote, both legs).** Coinbase charges spot fees in the quote currency **[verify for SOL-BTC]**:

* A sell of `q` SOL at `Ps` yields `q·Ps·(1−f)` quote.
* A buy that spends quote `Q` at `Pb` must reserve the fee, so it buys `Q / (Pb·(1+f))` SOL.

The buy-back price for the **aggregate** cycle, which handles any number of partial fills without per-lot bookkeeping, is:

```
Pb_max(g) = quote_received / (sol_sold · (1+f) · (1+g))
```

Here `quote_received` is the actual net from fills. Every buy-back price must satisfy `Pb ≤ Pb_max(min_net_gain)`, after rounding.

Worked example on your SOL-BTC bucket: selling 1.051 SOL at 0.0013750 nets 0.00144382 BTC. A buy-back at `Pb = 0.0013546` (target +1.5%, rounded down to tick) returns **1.0649 SOL (+1.32% net)**. The pure break-even buy price is 0.0013725.

### 1.4 The reconcile loop

```python
def reconcile(bucket_id, trigger) -> None:
    with single_writer(bucket_id):                       # see 1.5
        spec     = load_spec(bucket_id)                  # pinned version
        ledger   = load_ledger(bucket_id)
        meta     = coinbase.get_product(spec.product_id) # increments, min sizes, trading status
        fee      = coinbase.get_transaction_summary().maker_fee_rate
        observed = observe(spec, ledger)                 # open orders tagged for this bucket + new fills + balances

        ledger = apply_fills(ledger, observed.new_fills) # idempotent fold, dedupe on trade_id
        resolve_intents(ledger, observed)                # PENDING intents → match by client_order_id

        if (halt := safety_checks(spec, ledger, observed, fee, meta)):
            alert(halt); persist(ledger); return         # fail closed

        desired = plan(spec, ledger, meta, fee, observed.book_top, now())   # PURE
        actions = diff(desired, observed.open_orders)    # with hysteresis, see 3.4
        for a in actions:
            assert_invariants(a, spec, ledger, meta, fee)  # independent second check before any submit

        if spec.dry_run:       log_plan(actions)
        elif spec.mode == "approval": stage(actions, plan_hash(desired)); notify_telegram(...)
        elif spec.mode == "autonomous": execute(actions)  # write-ahead intents, then submit
        persist(ledger)
```

`assert_invariants` is deliberately separate from `plan()`. It re-derives the guarantees from scratch, as a second, independent check:

* `post_only` is true and the order type is limit GTC.
* The side and size fit within the bucket's `free_*` balance.
* For a buy, `Pb ≤ Pb_max(min_net_gain)`, computed with the rounded price and size.
* The price is within `max_price_deviation` of mid.
* The order count is below `max_orders_per_day`.

A bug in the planner then cannot reach Coinbase on its own.

### 1.5 Why restarts and missed events can't cause duplicates or drift

| Mechanism | What it protects against |
|---|---|
| **Level-triggered reconcile.** Every run re-fetches open orders and fills since the cursor, regardless of what woke it. | Missed WebSocket messages, dropped connections, Lambda cold starts. A 1-minute sweep bounds the staleness. |
| **Deterministic `client_order_id`**, for example `sst-{bucket}-{cycle}-{leg}-{rev}`, hashed to a UUID if needed. | Retries after timeouts. Coinbase returns the existing order instead of creating a second one when a `client_order_id` is reused **[verify]**. |
| **Write-ahead intent.** Put `intent{client_order_id, status=PENDING}` with a conditional write *before* calling create_order, then mark it SUBMITTED. | A crash between submit and persist. The next run sees PENDING and looks the order up by `client_order_id` among open and recent orders: adopt it if found, re-submit with the same id if not. |
| **Single writer per bucket.** SQS FIFO with `MessageGroupId=bucket_id` feeding a Lambda with reserved concurrency, plus a `version` conditional write on the ledger. | The schedule, a WebSocket hint and a Telegram approval all firing at once. |
| **Fill dedupe by `trade_id`.** | Fills replayed by WebSocket and by REST. |
| **Ownership by tag.** The reconciler only ever sees or cancels orders whose `client_order_id` carries its prefix, or which are in `adopt_order_ids`. | Touching your manual orders. |
| **Balance conservation check** (see 3.6). | Drift between the ledger and the exchange. |

---

## 2. Cloud-native stack comparison

**What the workload actually needs.** Orders rest for hours or days, and a buy-back 30–60 s after a fill is as good as one 300 ms after it. So:

* WebSocket is a **latency and notification optimisation**, not a correctness requirement.
* Durable state is small, a few KB per bucket.
* Approval needs one public HTTPS endpoint.

This favours serverless plus a schedule, with the WebSocket bolted on as an optional "poke".

| | **A. AWS serverless** (recommended) | **B. GCP Cloud Run** | **C. Single container on Fly.io** (+ optional Temporal) |
|---|---|---|---|
| Reconciler | Lambda (Python, arm64), reserved concurrency | Cloud Run job or service | One asyncio process |
| Triggers | EventBridge Scheduler (1 min) → SQS FIFO → Lambda | Cloud Scheduler → Pub/Sub → Cloud Run | In-process timer + WebSocket |
| WebSocket ingest | Optional: Fargate Spot task or a tiny Fly machine that only enqueues "reconcile bucket X" | Cloud Run with min-instances=1 and CPU always allocated | Native, same process |
| State | DynamoDB (conditional writes give fencing) | Firestore transactions | SQLite on a volume, with Litestream backup to S3/R2 |
| Approval endpoint | Lambda Function URL (Telegram webhook) | Same Cloud Run service | Same process |
| Secrets | Secrets Manager / SSM SecureString | Secret Manager | Fly secrets (env vars) |
| Region | ap-southeast-1 | asia-southeast1 | `sin` |
| Rough cost / month | ~US$1–3 without WebSocket; +~US$4–10 with an always-on Fargate WebSocket task | ~US$0–2 without WebSocket; ~US$10–20 with an always-on instance | ~US$2–5 per machine. Temporal Cloud adds roughly US$100+ **[verify current pricing]** |
| Ops overhead | Low. Fully managed, with good IaC (CDK / SAM). | Low | Lowest moving parts, but you own uptime, the restart policy and backups |
| Single-writer guarantee | Strong: FIFO group + reserved concurrency + conditional writes | Medium: needs a transaction or lease | Trivial: one process (but one process is also one failure domain) |
| Static egress IP for a Coinbase key IP allowlist | Needs a NAT gateway (~US$35+/mo in SG). Usually skipped. | Needs Cloud NAT (paid) | Fly offers static egress IPs **[verify plan / cost]** |

**Recommendation: A.** It maps the controller pattern onto managed primitives:

* SQS FIFO is the work queue.
* Lambda is the stateless reconciler.
* DynamoDB is the status store.
* EventBridge is the resync period.

Its cost at idle is essentially zero, and it has nothing to patch.

* **Start without the WebSocket.** Polling `list_fills` once a minute keeps you within rate limits and is good enough for Phase 1.
* **Add the WebSocket listener in Phase 2** for instant Telegram fill alerts. It stays a dumb, restartable pipe: it subscribes to the `user` and `heartbeats` channels, and on any order event it enqueues `{bucket_id}`. It never computes or trades.
* **Temporal is attractive** (durable timers, an approval signal, built-in retries), but for a few buckets it costs more than everything else combined. A DynamoDB-backed staged plan with an expiry gives you the same human-in-the-loop semantics.
* **If you prefer one box**, option C is perfectly reasonable. Keep the *same* pure `plan()`, intents and level-triggered loop, so moving to A later is only a deployment change.

### Approval flow (any stack)

1. The reconciler stages `Plan{plan_id, plan_hash, actions, expires_at}` and sends a Telegram message with Approve and Reject buttons. `callback_data` is `plan_id`, and the plan itself lives server-side.
2. The webhook does three checks. It verifies Telegram's `X-Telegram-Bot-Api-Secret-Token` header, checks the chat id against an allowlist, and then enqueues `approve(plan_id)` on the bucket's FIFO group.
3. The reconciler runs a full reconcile and **executes only if the freshly computed `plan_hash` equals the approved one** and the plan has not expired. Otherwise it re-stages and re-asks.

Approval binds to a plan, not to a stale order.

---

## 3. Edge cases and failure modes

### 3.1 Partial fills

* The ledger folds every fill into the current cycle (`sol_sold`, `quote_received` from the actual fill commission). The resting remainder stays where it is.
* **Counter-order sizing is aggregate.** Desired buy size = `free_quote / (Pb·(1+f))`, at the cycle's `Pb_max`. As more of the sell fills, the desired counter grows.
* **Hysteresis.** Only cancel/replace (or `edit_order` **[verify edit semantics and queue priority]**) the counter when the desired size has grown by at least `max(base_min_size, min_counter_order_base)`. Until then, unfilled quote waits as `free_quote`.
* **Both legs live at once.** A partially filled sell can coexist with a partially filled buy-back. The cycle only *closes* when the sell leg is fully done (filled or cancelled) and the buy leg has consumed the quote down to dust. The next cycle opens with `sol_in = free_sol`.
* **Dust.** Quote below `quote_min_size` / `base_min_size` stays in the ledger and rolls into the next cycle. It is never force-traded.

### 3.2 `post_only` rejections

A post-only limit that would cross the book is rejected, not filled as taker (the error is `INVALID_LIMIT_PRICE_POST_ONLY` **[verify exact code and whether it comes back synchronously or as a REJECTED order]**).

For a counter-order, a cross means **the market is offering better than your target**:

* **Buy-back:** `Pb = min(Pb_target, best_ask − tick)`. A lower price means more SOL, so the invariant still holds.
* **Sell:** `Ps = max(Ps_target, best_bid + tick)`.

Then:

* Re-read the top of book and retry up to N times (for example 3, with jitter). After that, give up until the next sweep. **Never** fall back to market, IOC or a non-post-only order.
* Make clamped prices conservative by construction. `assert_invariants` must still pass after the clamp.
* Mark the intent `REJECTED_POST_ONLY`, and bump `rev` so the retry uses a fresh `client_order_id`.

### 3.3 Tick size and base increment rounding

Read `price_increment`, `base_increment`, `quote_increment`, `base_min_size`, `quote_min_size` and status flags (`trading_disabled`, `cancel_only`, `limit_only`, `post_only`) from `get_product` on **every** run. Coinbase changes them, so never hardcode them.

* Use `Decimal` everywhere, never `float`.
* **Round in the safe direction:**
  * Buy price: round **down** to `price_increment`.
  * Sell price: round **up**.
  * Sizes: round **down** to `base_increment`.
* **Re-check the invariant after rounding.** Rounding can push a near-break-even order over the line, and then it is refused.
* If a rounded size is below `base_min_size` (or the notional is below `quote_min_size`), place nothing and keep it as dust.

### 3.4 Avoid order churn

* Never reprice a resting order just because a newly computed target differs by a tick. Only act when it differs by more than `reprice_threshold` (for example 0.3%) **or** the spec version changed.
* Each cancel/replace loses queue priority and creates a partial-fill race (see 3.5).

### 3.5 Cancel/replace race

A fill can land between your cancel request and its acknowledgement. Rules:

* Never place the replacement until the cancel is confirmed (order status `CANCELLED`).
* After confirmation, re-fold fills (the cancelled order may have partially filled), *then* size the replacement from the ledger.

Because the loop is level-triggered, splitting this across two runs is fine: run 1 cancels, and run 2 sees no open order and places it.

### 3.6 Bucket drift and external activity

Coinbase balances are account-wide (or portfolio-wide). Every run checks:

```
actual_available_SOL + SOL_locked_in_tagged_sells  ≥  reserve_sol + Σ bucket SOL (free + in orders)
actual_available_Q   + Q_locked_in_tagged_buys     ≥  Σ bucket quote
```

* **Surplus** (your S$200/month USDC→SOL injections) is *unattributed* and simply ignored. Funds only enter a bucket through an explicit `allocate` spec change.
* **Deficit** means someone or something traded or withdrew bucket funds. **Halt the whole bot** (`mode: paused`), alert, and require a human to fix it.

Portfolio-scoped keys make this check nearly trivial, and they make the reserve physically unreachable.

### 3.7 Other failure modes

| Failure | Handling |
|---|---|
| Order disappears (expired, cancelled by Coinbase, delisting, `cancel_only` status) | The ledger is unaffected (no fill). The planner re-places it if the product is tradeable, otherwise it alerts and waits. |
| Live maker fee rate rises (volume tier drops) | `get_transaction_summary` on each run. If `fee > fee_rate_assumed`, buy-back prices are recomputed with the real fee. If the fee is above a hard ceiling, pause. |
| API 429 / 5xx / timeout on create | Retry with the **same** `client_order_id` (idempotent). Pending intents are resolved on the next run. |
| JWT / clock skew | CDP keys sign short-lived JWTs (roughly 2 minutes). Make one per request, and on the WebSocket per subscribe **[verify]**. Lambda clocks are NTP-synced. |
| WebSocket sequence gap or silent socket | Detect with `heartbeats` and the sequence numbers, then reconnect and enqueue a full reconcile. The snapshot on (re)subscribe is just another hint. |
| Telegram down | Approval mode simply doesn't progress. Nothing trades. That is fail-closed by design. |
| Bad spec pushed | Pydantic validation plus a `plan --dry-run` diff in CI before the spec version is activated. |
| Key compromise | Trade-only, no transfer or withdraw scope, portfolio-scoped. Residual risk: an attacker could trade your funds badly (for example into an illiquid book they control). An IP allowlist mitigates that if you pay for static egress. |

---

## 4. Things worth challenging

1. **The strategy's real risk is being stuck in quote, not losing coin.** Once the sell leg fills and SOL rallies without retracing, the bucket holds BTC or USDC indefinitely: no coin lost, but no SOL either. Decide now whether that is acceptable, or whether a bucket may re-buy at a *smaller* gain floor after N days (never below `min_net_gain`, and never at a loss).
2. **The SOL-USDC sell at 71.50 with spot at ~59.50 (+20%)** is a different strategy from a 1.5–3.5% swing. Model it as `sell_anchor: manual` rather than pretending the swing band covers it.
3. **The fee is always in quote**, so in SOL-BTC the bucket's BTC side, not its SOL, pays the fees. Size buy orders with the `(1+f)` reserve, or they will fail on insufficient funds.
4. **Singapore specifics [verify]:** check that portfolios, CDP API keys with portfolio scope, and SOL-BTC are all available to Coinbase Singapore accounts. If trading becomes frequent, check how IRAS may view it for tax, and keep the ledger exportable.

---

## 5. Suggested next steps

1. **Spike (1–2 evenings):** a read-only script that pulls products, open orders, fills and the fee tier, and prints the ledger for both buckets reconstructed from fill history. This verifies the **[verify]** items above.
2. Pure `plan()` + `assert_invariants()` with property tests. Example property: *for any fill sequence, a closed cycle never ends with less SOL than it started*.
3. A dry-run reconciler on AWS (schedule → FIFO → Lambda → DynamoDB) posting plans to Telegram.
4. Approval mode, live, on the SOL-BTC bucket only.
5. A WebSocket poker, then autonomous mode per bucket once the approval history looks boring.
