# Prxy

Prxy is my stripped-down fork of [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI). It gives me one local proxy for Claude Code and Codex, with OAuth login and routing across multiple accounts.

I cut the parts I don't use, including proxy support for other providers, direct translation between the Claude and Codex APIs, and the Docker setup.

Claude uses `/v1/messages`. Codex uses `/v1/responses` over HTTP or WebSocket. Both support `/v1/chat/completions`, streaming, tool calls, and image input.

## Run locally

Build Prxy from the repository root with Go 1.26.10 or later.

```sh
go build -o cli-proxy-api ./cmd/server
```

Copy [config.example.yaml](config.example.yaml) to `config.yaml`. Set `server.host` to `127.0.0.1` to keep the proxy local. Replace all three examples under `access.api-keys` with a single key of your own. Your client uses this key to connect to Prxy.

Run the matching login command once for each account you want to use.

```sh
./cli-proxy-api --claude-login
./cli-proxy-api --codex-login
```

Start the proxy with `./cli-proxy-api`. It listens at `http://127.0.0.1:8317` with the settings above.

## Dashboard

Set `management.secret-key` in `config.yaml` to a separate management key and restart Prxy. Keep `management.allow-remote` off for local use. Open [the dashboard](http://127.0.0.1:8317/management.html) and enter the original key. Prxy hashes the key in the file on startup. The dashboard keeps it in memory until you disconnect or reload the page.

**Weekly pool** gives Claude and Codex one panel each. Each panel adds up the weekly quota left on that provider's enabled OAuth accounts and lists the provider's accounts, beside its chart in a wide window and under it in a narrow one. A disabled account stays in the list and out of the sum. Each account's weekly window counts as 100% whatever its plan, so four untouched accounts read 400% under **Left**. The charts share one span of days, from up to a week back to a week ahead. The solid line follows the providers' readings. A weekly window starts empty seven days before it resets, so one reading is enough to draw an account's line back to the start of its window. The line begins where every account in the pool is known. The dashed line carries on from now at your **Pace** and steps up at every reset. Pace is the quota you spent over the last 24 hours, or since the earliest moment Prxy knows about if that is more recent. If that moment is under an hour ago, Prxy shows no pace, draws no dashed line and leaves out the headline. The dashed line spends first from the account that resets soonest, as the soonest-reset-first strategy does, so under another strategy read it as the best case. The panel's headline puts the dashed line in words: when the pool would run empty at this pace, or that it lasts the week. If it lasts, **Lowest** gives the lowest level it would reach and when. **Next reset** gives the first reset ahead and how much quota it returns. Point anywhere on a chart to read the level at that moment. Point at a reset, or reach it with the arrow keys, to see the account, its reset time and how much would return. Beside each provider's name, Prxy says how many accounts it can route to when some are unavailable, and how many have a reading when some have none.

When Claude reports a separate weekly **Fable** limit, the grey line shows how much of it remains. **Fable left** counts only the enabled accounts that report that limit, at 100% each. Its forecast follows Fable's own pace and resets. Point at the chart to compare the two allowances. The headline, pace and next reset still describe the overall pool when both lines are present.

Every ten minutes Prxy records changes to each account's weekly allowance and any separate Fable allowance. It keeps a week of readings in `quota.history` beside your account files, along with each account's last five-hour reading and its recent attempt counts. Prxy saves the file every ten minutes and again when it stops, so a restart brings back the weekly chart, the Activity chart and both usage columns. Routing uses each account's overall weekly reset time until a response or a usage check brings a newer one. Fable readings do not affect account selection. If Prxy is killed before it can stop, it loses what happened since the last save, which is ten minutes at most. The file holds usage percentages, reset times and attempt counts, with no tokens or account names.

**Antigravity** is optional. To show its quota, set `observability.usage.antigravity-enabled` to `true` in `config.yaml`. The user running Prxy needs Google’s [Antigravity CLI](https://antigravity.google/docs/cli/commands/usage/#checking-usage-from-your-shell) on their `PATH`, signed in with a Google account. You can check the sign-in with `agy usage`. Gemini API keys do not report subscription quota.

The panel shows the limits your plan reports. Gemini models share one allowance. Claude and GPT models in Antigravity share a separate allowance. Choose a group to chart its weekly quota and forecast.

Prxy runs `agy usage --json` when monitoring starts, every ten minutes even with the dashboard closed, and when you choose **Refresh Antigravity**. The CLI handles Google sign-in and quota checks. Prxy never reads the Google credentials or handles Antigravity model requests. These readings stay out of account selection, Activity, token counts and cost estimates. If a check fails, the panel shows the error alongside the last successful reading.

Prxy saves a week of weekly readings and the latest five-hour limits in `antigravity.history` beside your account files. It stores model group IDs, percentages and times. The history follows one local sign-in. Switching Google accounts in the CLI will mix their readings. Turning monitoring off stops the checks and hides the panel, leaving the saved file in place.

**Usage** shows how many tokens your accounts spent and what they would have cost at the providers' API list prices, over the last 24 hours, 7 days or 30 days. It is an estimate for comparison and never what a subscription costs. The period you choose applies to both of its cards. **Cost** charts the estimate and **Tokens** the tokens processed, each by provider, and each splits its total into input, cache reads and output. Cache writes count as input in both. Prxy reads the token counts from the usage each response already reports and sends nothing extra to a provider. Each kind of token has its own price: input, cache writes, cache reads and output. A response served in a faster tier, or a prompt long enough to raise a model's price, is priced at that higher rate, and what an advisor model spent inside a Claude request is priced as the advisor. The table lists each model, and a model Prxy has no price for shows its tokens with **No price** and stays out of the estimate. The prices are a list inside Prxy, in `internal/tokenusage/prices.go`, taken from the providers' pricing pages on the date noted there. Choose an account to see its share.

Counting follows `observability.usage.usage-statistics-enabled`, which is off until you turn it on in `config.yaml` or with **Turn them on** in the dashboard. Prxy counts nothing from before that. It keeps 30 days of hourly counts in `usage.history` beside your account files and saves them every ten minutes and again when it stops. The file holds token counts, model names and each account's index, with no prompts, replies, tokens or account names. An attempt that fails before the provider reports its usage adds nothing.

Antigravity's requests never pass through Prxy, so Prxy cannot count their tokens. [Lithium](https://github.com/john-ezra/lithium) counts them for the threads it runs. To add its counts to **Usage**, set `observability.usage.lithium-enabled` to `true` in `config.yaml`. The user running Prxy needs `lithium` on their `PATH`, in a version that has `lithium usage`. Antigravity then joins Claude and Codex in both charts, and the table marks each of its models **via Lithium**. Lithium prices these tokens from its own list, so a model it has no price for shows **No price**. The figures cover the work Lithium ran on the machines in its group. Antigravity used anywhere else is not in them, so read them as a floor. Prxy takes only Antigravity's counts from Lithium, because it has already counted the Claude and Codex requests it carried.

Prxy runs `lithium usage --json` when the dashboard asks for token counts, at most once a minute, and keeps the answer in memory only. If a check fails, **Usage** says why above its cards and keeps showing the last counts it read.

The Activity chart shows ten-minute intervals of Claude and Codex activity. Each retry or failover counts as another attempt. Account rows show usage and reset times reported by the providers. The five-hour column appears only while an account reports a five-hour window. A missing reading means Prxy has no current data for that window. Once a window's reset time passes, its row shows 0% and the time it reset until a new reading arrives.

Use the refresh icon on an account row to check its usage, or **Refresh Claude** or **Refresh Codex** at the top of a panel to check that provider's enabled OAuth accounts. These checks send no prompts and do not count as attempts. If a check fails, the row keeps its last reading and shows the error. The refresh button beside **Weekly pool** and the automatic update every 30 seconds only read local data.

Choose an account to name it, see its models, sign in again, or disable it. Names replace email addresses on the dashboard and stay with the account when you sign in again. Prxy saves each one as the account’s `note`, which other tools can read through the management API. **Add account** starts a new sign-in. **Routing** sets the account selection strategy and session affinity. **Client keys** manages the keys clients use to reach the proxy. Saving either setting uses the [v8 management API](docs/management-api-v8.md) and migrates legacy configuration files to the v8 layout.

The dashboard ships in the binary. Existing configurations that name the old default repository also use the bundled page. To serve a custom panel, point `MANAGEMENT_STATIC_PATH` at a directory containing `management.html` or set `management.panel-github-repository` to a custom GitHub repository. Set `management.disable-control-panel` to `true` to turn off the page.

## Account routing

Prxy rotates through eligible accounts by default (`round-robin`). You can also set `routing.strategy` to `weighted-round-robin`, `fill-first`, or `soonest-reset-first`.

### Route new sessions by weekly quota reset

To use quota before it resets and keep each conversation on the same account, update the existing `routing` section in `config.yaml`.

```yaml
routing:
  strategy: "soonest-reset-first"
  session-affinity: true
```

Prxy picks the earliest weekly reset among eligible Claude or Codex accounts with the same priority and transport preference. It learns reset times from normal responses and manual usage checks, and after a restart it starts from each account's last recorded reading. Accounts with unknown or expired reset times take turns with those tied for the earliest reset. Five-hour limits still affect availability.

An existing session stays on its account even when another account resets sooner. The default binding lasts one hour after the last use. If the account becomes unavailable, normal failover rules apply. Restarting Prxy or switching routing strategies clears the in-memory bindings.

## Reference

- [Management API](docs/management-api-v8.md)
- [Upstream updates and provider comparisons](test/parity/README.md)
- [MIT license](LICENSE)
