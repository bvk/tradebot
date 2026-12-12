# Tradebot MCP

The `tradebot-mcp` command provides read-only Tradebot analytics to an
MCP-compatible coding agent. It runs over standard input/output and calls the
private analytics API owned by the running Tradebot process.

PURPOSE

The MCP provides portfolio and operational visualization without giving the
coding agent access to Tradebot's legacy HTTP API, Badger database, exchange
clients, or `secrets.json` credentials.

IMPLEMENTATION

`cmd/tradebot-mcp` is an MCP stdio client. `analyticsapi` provides the private
API contract: bearer authentication, loopback-only HTTP, bounded JSON, and an
explicit analytics route allow-list. The private handler runs inside Tradebot;
it uses `analytics.Provider` internally, so only Tradebot accesses its
datastore and services.

The MCP accepts `TRADEBOT_ANALYTICS_ENDPOINT` and
`TRADEBOT_ANALYTICS_TOKEN_FILE`, or equivalent command-line flags. The
endpoint must be a bare `http://` loopback URL with a port, for example
`http://127.0.0.1:10001`. The token stays in the Tradebot/MCP processes and is
never accepted from, logged for, or returned to the coding agent.

ANALYTICS

The MCP tools return portfolio health, holdings, portfolio time series,
performance, jobs, job health, execution health/quality, risk/exposure,
reconciliation, event timeline, strategy activity, service health, and market
candles.

Portfolio data uses persisted Coinbase balances and prices where available.
USD and USDC are valued at 1 USD; other assets require a fresh USD price and
remain explicitly unpriced when no such price exists. Every Tradebot run
records a snapshot at startup and every five minutes, job heartbeats every
minute, job-state events, and sanitized job order lifecycle updates. These
records are retained for 730 days; queries can request any bounded period in
that retained range. History is never fabricated.

The MCP only reports data Tradebot actually has. For example, reconciliation,
strategy-decision detail, or exchange-connection status remains explicitly
empty/not-collected until the corresponding Tradebot source records it.

CALCULATIONS

All monetary and quantity values are decimal strings and all timestamps are
UTC RFC 3339 values. The primary calculations are:

```text
fill percent          = filled quantity / requested quantity x 100
remaining quantity    = max(requested quantity - filled quantity, 0)
open buy reserve      = remaining quantity x limit price
gross priced exposure = priced positions + open buy reserve
job freshness         = current time - latest heartbeat
reconciliation delta  = reported quantity - expected quantity
```

Execution quality also reports terminal full/partial/cancelled/failed counts,
final-fill latency, and quantity-weighted adverse fill-versus-limit deviation.
Performance reuses Tradebot's existing job-summary calculations for profit,
fees, budget, return, and annualized return.

SECURITY

The MCP cannot create/cancel orders, resume/pause jobs, write the legacy
database, use an exchange credential, or proxy arbitrary HTTP. Tradebot's
private handler accepts only loopback POST requests for documented analytics
routes. The legacy Tradebot listener and `/db/` handler are not mounted on the
private analytics listener.

The private listener is disabled by default. Tradebot always retains its local
analytics, but it opens no MCP-accessible port unless both private-analytics
flags are supplied.

INSTALLATION

Build the existing Tradebot and MCP binaries from a clone:

```sh
go build -o /usr/local/bin/tradebot .
go build -o /usr/local/bin/tradebot-mcp ./cmd/tradebot-mcp
```

Create a directory and a private token file accessible only to the Tradebot
and MCP service account:

```sh
install -d -m 0700 /var/lib/tradebot-mcp
tradebot-mcp init-token --token-file /var/lib/tradebot-mcp/analytics.token
chmod 0600 /var/lib/tradebot-mcp/analytics.token
```

On Windows, create an equivalent random token file and restrict its ACL to the
local Tradebot and MCP service account.

PRIVATE API STARTUP

Add these two flags to the existing Tradebot service command. Both are
required; an explicit IP loopback address is required and the listener remains
disabled when both flags are absent:

```sh
tradebot run \
  --analytics-listen 127.0.0.1:10001 \
  --analytics-token-file /var/lib/tradebot-mcp/analytics.token
```

The handler is hosted by Tradebot itself. Do not open Tradebot's Badger
directory from the MCP process or another adapter process.

Verify the private API locally on the Tradebot host:

```sh
TOKEN="$(cat /var/lib/tradebot-mcp/analytics.token)"
curl --fail --silent --show-error \
  --request POST http://127.0.0.1:10001/analytics/v1/health \
  --header "Authorization: Bearer $TOKEN" \
  --header 'Content-Type: application/json' \
  --data '{}'
```

MCP STARTUP

The MCP is a stdio program, not a TCP service. A coding-agent host starts it
with the local private API endpoint and token file:

```sh
TRADEBOT_ANALYTICS_ENDPOINT=http://127.0.0.1:10001 \
TRADEBOT_ANALYTICS_TOKEN_FILE=/var/lib/tradebot-mcp/analytics.token \
tradebot-mcp serve
```

Its stdout contains MCP protocol messages only. Send diagnostics to stderr and
do not add a shell banner or wrapper output to the stdio stream.

HEADLESS DEPLOYMENT

Install Tradebot and `tradebot-mcp` on the headless host. The coding-agent host
starts the MCP through SSH stdio; both the private API endpoint and token stay
on the headless host:

```json
{
  "command": "ssh",
  "args": [
    "-T",
    "tradebot-mcp@tradebot.example",
    "TRADEBOT_ANALYTICS_ENDPOINT=http://127.0.0.1:10001 TRADEBOT_ANALYTICS_TOKEN_FILE=/var/lib/tradebot-mcp/analytics.token /usr/local/bin/tradebot-mcp serve"
  ]
}
```

The SSH account should have no shell, no port forwarding, no login banner, and
read access only to the MCP token file.

FUTURE CONTROL API

Job start/stop is not implemented in this MCP. When approved, it must be a
separate opt-in private Tradebot control API with a different credential and
explicit authorization/auditing. It must call Tradebot's job services, never
write the database directly.
