# Configuration

Application settings use ENV; each workflow is one Markdown file with YAML front
matter and agent instructions in the body. See [.env.dist](../.env.dist) and the
[example workflow](../workflows/assistant.md).

`orpheus-mattermost validate` checks settings, routes, limits, and workflow syntax
offline. `serve` also resolves credentials and checks bot identity and the server's
post-size limit. Unknown YAML fields, duplicate keys, invalid types, duplicate
workflow IDs, and overlapping routes are errors.

Before starting any reconciliation, `serve` checks each workflow's profile and
sandbox template against Orpheus v0.28.0 or later. Each `profile_by_tag` entry
uses its own template or inherits the workflow's `sandbox_template`. The profile,
its account and the template must be active. The template must support the
profile's harness. A configuration error stops the entire process and lists
the affected workflows and tags. During a temporary catalog outage the process
stays live but unready and retries after five seconds. Each pass looks up each
distinct profile and template pair once, with up to four concurrent requests.
Certificate verification failures require operator action and stop startup. A valid `SIGHUP` reload can replace
the configuration during this wait. Connections omitted from the accepted
startup configuration stay stopped. Adding them later requires a restart.

## Application environment

| Variable | Default | Purpose |
| --- | --- | --- |
| `ORPHEUS_BASE_URL` | Required | Orpheus API origin/base path |
| `ORPHEUS_API_KEY` | Required for serving | Orpheus bearer credential |
| `AGENTBOX_API_KEY` | Unset | Enables SDK preparation of attachment clarifications |
| `AGENTBOX_API_URL` | SDK default | Optional endpoint override; has no effect without the key |
| `AUTO_CONTINUE_FROM` | Required for implicit continuation | Fixed UTC RFC3339 time when the installation first enables implicit continuation |
| `WORKFLOWS_DIR` | `workflows` | Directory of workflow Markdown files |
| `LISTEN_ADDR` | `:8080` | Health/readiness/metrics listener |
| `HTTP_TIMEOUT` | `30s` | Timeout for each API request and for the entire workflow catalog check |
| `MAX_REQUEST_BYTES` | `1048576` | Orpheus request budget, 4096–1048576 bytes |
| `MAX_PARALLEL_THREADS` | `8` | Concurrent thread reconciliations per connection, 1–128 |

API URLs must be absolute HTTP(S) URLs without credentials, query, or fragment.
Credential-bearing requests do not follow redirects. File hooks use the Orpheus service
selected by [`files.service`](#attachments-and-links).

Files are loaded in filename order from `WORKFLOWS_DIR`, without recursion.
Hidden files, editor backups, and non-Markdown files are ignored. At least one
valid workflow is required. Deploy custom workflows outside the shipped example
directory to avoid accidentally loading both.

## Mattermost connection

Each workflow contains exactly two connection settings:

```yaml
mattermost:
  base_url: https://chat.example.com
  token_env: MATTERMOST_BOT_TOKEN
```

`token_env` names a secret in process ENV; it never contains the token itself.
The connector uses this token for its own requests to Mattermost.
The bot ID and username come from `/users/me`. Source identity is derived from
the normalized URL and bot ID; changing a token for the same bot preserves it.

Workflows using the same connection share routing. Different bots or servers can
have independent generic workflows and DM owners. Use one `token_env` reference
for workflows sharing a bot. Changing URL or bot identity creates a different
source; finish the old source's work before switching. Rename the bot with care:
mentions are matched against its current username, including REST replay.

Optional SDK credentials affect only attachments in active-run clarifications.
With `AGENTBOX_API_KEY`, files are installed before the clarification is submitted.
Without it, text-only clarifications are immediate; a batch with files remains in
Mattermost until the next run can download them through `before_run`. The whole
batch waits so that text and its attachments stay together. `AGENTBOX_API_URL`
alone does not enable SDK access. Normal hooks always handle first-run inputs and
output uploads; neither requires SDK credentials in the connector.

A run accepts at most 32 clarification batches containing files. Further file
batches wait intact for the next run. This fixed limit needs no ENV or workflow
setting; see [file limits and failure behavior](FILES.md).

## Message context

Each accepted input is an ordered `messages` array in Orpheus. Each Mattermost post
is a separate user message with YAML front matter and Markdown body. The last
element's `metadata` contains the connector's input contract. It records the chosen trigger/context posts, their versions,
file request and publication settings for restart recovery. The connector reads
it from history and checks it against the session and message external keys.
Changing either part changes the input fingerprint. Accepted messages retain their
saved text during recovery, even if a user's profile or channel name has changed.

Each post starts with front matter like this:

```yaml
---
kind: thread
post_id: post-id
root_id: root-id
channel: {"id":"channel-id","name":"dev-test-group"}
author: {"id":"user-id","username":"alice","nickname":"Alice","email":"alice@example.com"}
created_at: 2026-10-01T07:00:00Z
---
```

`author.email` comes from the Mattermost user API, never from the post body.
It is omitted for bot and webhook posts: their profiles do not identify a human
requester. `channel.name` is Mattermost's `name` field (`dev-test-group` in
`~dev-test-group`), not its display title. Direct and group messages use generated
names (user IDs joined with `__` or a hash), not readable slugs.
Linked posts carry their own author's email and channel. Empty or unavailable
optional fields (including email, nickname, username, and channel name) are omitted,
not rendered as `null`. The channel ID remains present. Channel lookup 403/404
omits the name; other errors abort submission so reconciliation can retry.
These fields describe each post and do not enforce access to external tools.
The text field `channel_id` is replaced by `channel`; internal metadata, attachment
manifests, external keys, and `MM_CHANNEL_ID` keep their existing contracts.

For email-based tools, the connector's token must be able to read other users'
email addresses. For an ordinary bot this requires Mattermost's
[`PrivacySettings.ShowEmailAddress`](https://docs.mattermost.com/administration-guide/configure/site-configuration-settings#show-email-address)
to be enabled (the default). Privileged accounts may still see email when it is
disabled. Check `GET /api/v4/users/{human-user-id}` with the connector token before
deployment; do not infer availability from the bot's own profile. If email is
absent, the agent must not guess the schedule owner.

New inputs use renderer version 6. Every deployment, including a rollback,
must read version 6 once a thread accepts such an input. An older binary reports
`foreign input in owned Orpheus session` before it can replay receipts or
accept later messages. This also applies after the run finishes.

Cancellation notices distinguish timeouts, stop requests and token limits.
A missing or unknown reason produces `Run cancelled.`

For new runs, failure notices include the error message returned by Orpheus as a
Markdown quote after `Run failed (<code>).` Multiline messages keep every line
inside the quote. Empty messages add no quote. Runs accepted with an earlier renderer retain
their original notice text so replay does not conflict with existing receipts.

## Workflow front matter

Required fields are `id`, `revision`, `reconcile_from`, `profile`, and
`sandbox_template`. Quote `revision` as a string. `reconcile_from` is a fixed UTC
time in RFC3339, not a moving lookback window. When transferring channel ownership,
set an explicit cutover for the new workflow to avoid replaying another owner's
old requests.

The first channel replay starts at `reconcile_from`; subsequent polls use a
seven-day window bounded by that date. This does not move the workflow's input
cutoff or truncate the context loaded for a selected thread.

The Markdown body is the complete set of connector-provided agent instructions;
the connector does not append hidden instructions. See the suggested Mattermost
file-handling paragraph in the [README](../README.md). Changes to instructions, profile,
template, or semantic policy change the effective revision: the next request
starts a new session after the current run finishes. If an Orpheus profile or
AgentBox template changes under the same name, increment `revision` explicitly.
Channel routing, trigger selection, and batching/polling settings do not change
revision. The embedded file-script hash is part of the effective revision; script
changes rotate sessions after active work finishes. Link expansion remains a
semantic setting.

| Field | Default | Behavior |
| --- | --- | --- |
| `profile_by_tag` | `{}` | Profiles and optional sandbox templates selectable in the opening request |
| `services` | `[]` | Unique catalog codes passed as `configuration.sandbox.services` to the agent session |
| `env_from` | `[]` | Worker ENV names passed as `configuration.sandbox.env_from` to the agent session |
| `include_ids`, `exclude_ids` | `[]` | Specialized workflows reserve their channels ahead of a generic workflow; they do not opt in to private or group channels |
| `direct_messages` | `false` | One DM owner; messages from other allowed authors need no mention |
| `private_channels`, `group_messages` | `false` | Explicit opt-in for private/group channels |
| `start_on_mention` | `true` | Require a mention or configured name to start a new channel thread |
| `auto_continue_single_human_threads` | `true` | Let the sole human author reply without an address after a published Orpheus answer in a public thread |
| `trigger_names` | `[]` | Literal names accepted at the beginning of a post |
| `trigger_name_regex` | `""` | Go regular expression for names at the beginning of a post |
| `trigger_bot_ids` | `[]` | Allow listed external bots/webhooks; the connector's own bot follows the self-trigger rule below |
| `send_commentary_messages` | `true` | Publish completed progress messages before the run finishes |
| `draining` | `false` | Deliver accepted results without admitting new requests |
| `message_batch_window` | `0` | Window from the first unaccepted trigger; `0` starts it immediately, so later posts are outside that batch |
| `poll_interval` | `30s` | Channel REST replay and known-thread reconciliation |
| `full_reconcile_interval` | `5m` | Rediscover sessions in each workflow namespace within the applicable latest-run creation window |
| `max_concurrent_runs` | `10` | Active-run limit per workflow |
| `run_timeout_seconds` | `3600` | Orpheus run timeout |
| `hook_timeout_seconds` | `120` | File preparation deadline |
| `max_session_tokens` | `100000000` | Session token budget |
| `max_post_chars` | `12000` | Unicode code points, also capped by the server limit |
| `initial_context_token_budget` | `100000` | Approximate context budget, with separate API/ENV byte checks |

### Select a model profile in the opening request

```yaml
profile: default
sandbox_template: orpheus-codex
profile_by_tag:
  fast:
    profile: codex-fast
  sl-deepseek:
    profile: selectel-deepseek
    sandbox_template: orpheus-opencode
```

With this workflow, `@orpheus investigate #sl-deepseek` uses the
`selectel-deepseek` profile and the `orpheus-opencode` template. With
`#fast` it uses `codex-fast` and inherits `orpheus-codex`. With no matching
tag it uses both workflow defaults.

Each entry requires `profile`. An optional `sandbox_template` selects the exact
template name in the Orpheus catalog. For workflows using the v0.7 string
syntax, replace entries such as `fast: codex-fast` with
`fast: {profile: codex-fast}` when upgrading the connector.

The first eligible post selects the profile and template. It can be a reply
that first mentions the bot in an existing discussion. In a batch, the earliest trigger
wins (post ID breaks timestamp ties). The usual author and mention rules apply.
Later posts, linked threads and attachments cannot change the choice.

Write a standalone tag in ordinary Markdown text. Matching ignores ASCII case
and allows trailing punctuation. Code spans, code blocks, quotes, links, images
and escaped tags are skipped. The agent receives the original message.
Keys must match `[a-z][a-z0-9_-]*` without the leading `#`. Multiple tags
may select the same profile and effective template. If either differs, the
bot asks the author to edit the opening post. Other triggers in the batch
remain eligible.

Explicit choices survive edits, restarts and sandbox replacement. Reloading
the tag map affects new threads. When a replacement session needs an inherited
profile or template, it takes the current workflow default. If two matching
aliases select the same template and one names it explicitly, it stays pinned.
An unavailable profile or template produces the usual Orpheus rejection notice.

### Trigger and channel policy

These settings let people address the bot by name in a channel.

```yaml
trigger_names: [Orpheus, Orphy]
trigger_name_regex: 'orpheus-[0-9]+'
```

`Orphy, check the logs` matches the list and `ORPHEUS-42: check the logs`
matches the expression. Either rule or an ordinary `@username` mention is
enough. One post is accepted once even if several rules match.

Mention the bot by its full username, including periods, hyphens and underscores.
For a bot named `orpheus_helper`, `@orpheus_helper. Please review` starts a task.
`@orpheus_helper.team` addresses a different account. The connector ignores mentions
inside bare URLs and Markdown link destinations. It accepts mentions in link
labels and in the text beside a link. Mentions in inline code and fenced code
blocks are ignored, even when the code immediately follows a URL.

A name must start the first line of an opening Markdown paragraph. Use plain
text for the name, with optional leading spaces. The name must end at the end
of the line or before whitespace or `,`, `:`, `!`, `?` or `…`. A period or a
series of periods can follow the name before whitespace or the end of the line.
For example, `Orpheus. Check the logs` is an address. `orpheus.example.com` is a hostname.
Literal names are case-insensitive and can contain spaces. The regular
expression is case-insensitive by default and must match nonempty text at the
start of the line.

An address can start a session from a channel post or a reply and can continue
an existing session. The channel's workflow and author policy still apply.
Following a reload, channel replay starts at `reconcile_from`. A previously
passive post can qualify under the new name rules. These fields are excluded
from the effective revision.

Posts containing only cards in `props.attachments` count as input when at least
one card has content. Content includes card text, pretext, fallback text, title,
author name, footer, title and author links, image and thumbnail URLs, field
titles and values, and visible action labels, tooltips, and option labels.
Numbers and booleans in field values count, including `0` and `false`. Blank
strings, `null`, and containers without meaningful values do not count. IDs,
colors, timestamps, decorative icons, field layout flags, action integration
metadata, and unknown card properties do not count on their own.

The empty-value rule applies to the JSON the connector receives in
`props.attachments`. Mattermost incoming webhooks convert non-null field values
to strings before delivery. An empty array becomes `"[]"` and an empty object
becomes `"map[]"`. Both count as text. To leave a field without content, omit
its `value` or send `null`.
[Mattermost webhook attachment processing](https://github.com/mattermost/mattermost/blob/c04cbd5d33c04daac7c733f997586e9df5b7b07f/server/channels/app/slack.go#L28-L39)

A card-only post can start a channel session when `start_on_mention` is `false`.
For cards from external bots or webhooks, include the author ID in
`trigger_bot_ids`. After a card has been accepted as input, edits to the same
post ID do not start another run.

The connector accepts its own bot's posts only when `root_id` is empty and the
message explicitly mentions the bot's current username. This rule applies in
every channel type, including DMs, regardless of `start_on_mention` or
`trigger_bot_ids`. Own replies inside threads never trigger a run. Accepted post
IDs remain deduplicated across reconnects, REST replay, and restarts.

A scheduled agent can post separate root messages such as `@orpheus Process task A`
and `@orpheus Process task B` under the connector's bot account. Each root starts
an independent session using the channel's workflow. Connector responses stay
inside the corresponding thread. Agents can deliberately continue the chain by
creating another root message with a mention; the root-only rule does not limit
the length of such chains.

The connector automatically leaves every joined private channel that is not
routed to a workflow. It checks membership at startup, after configuration reload,
on Mattermost membership events, and during polling. Set `private_channels: true`
and, for an allowlist, `include_ids` before adding the bot. Removal failures block
readiness and new runs until a retry succeeds; a `404` means the membership is
already gone.

These service instructions cover Orpheus v0.25.0. If you use file-based
services with v0.24.0, follow the [core upgrade guide](https://github.com/orpheus-agents/orpheus/blob/v0.25.0/docs/services.md#upgrading)
before replacing them. A new record gets a different UUID.

`services` contains unique codes from **Settings → Services** in Orpheus Web.
An unknown code prevents session creation. To pass an additional variable
through `env_from`, set it on the worker and include its name in
`HARNESS_ENV_ALLOWLIST` on both the Orpheus API and worker. Selecting a
service does not extend this list.

Changing either selection starts a new session. Reordering it does not.
If the code stays the same, increment `revision` when the agent needs
a fresh environment on the next request.

After correcting an unknown profile, template or service, increase `revision`
and reload workflows. Rejected input is retried under the new effective revision
without restarting the connector. Rejection notices are deduplicated by revision,
reason and input.

In a public thread, the sole human author can continue without an address after
Orpheus publishes its first answer. Text, uploaded files, and meaningful cards
all qualify as reply content. This counts authors of the root and visible
replies, excluding bots, webhooks and system posts. Bots and webhooks cannot
continue implicitly, including authors listed in `trigger_bot_ids`. A progress
post or a technical notice does not open this mode. If an answer reuses
a progress post, the first newly published answer chunk or verified file opens
this mode. Reclassifying existing text alone or skipping a conflicting answer
does not qualify. Renderers 1–5 shared progress and answer IDs. When commentary
was enabled, older text-only receipts without an explicit `legacy_answer` marker
cannot prove that an answer was published. Address the bot until it publishes
a verifiable answer, even when `start_on_mention=false`.

Set `AUTO_CONTINUE_FROM` once to the installation's activation time in UTC
RFC3339 and keep it stable across restarts and upgrades. Configuration validation
requires it whenever a workflow enables implicit continuation. The cutoff applies
in addition to `reconcile_from` and does not affect ordinary triggers.
Orpheus owns sandbox pauses and expires old paused sandboxes. Budget exhaustion,
sandbox deletion, lost sandbox/context, and revision changes can replace the
session on the next request. See [session continuation](CONTINUATION.md).

## Attachments and links

Set `files.service` to the Orpheus service code for the workflow's bot.
The connector selects this service for the first run and each subsequent
run. The file hooks read `MATTERMOST_URL` and `MATTERMOST_BOT_TOKEN`.
The preparation hook checks the bot ID even when there are no attachments.

```yaml
files:
  service: mattermost
services: [gitlab]
```

Here the agent can use GitLab and exchange files through the workspace.
To let it call Mattermost as well, add `mattermost` to `services`. For
multiple bots, configure one service per bot and select the matching code.
Changing the file service starts a new session on the next request.

In Orpheus Web v0.17.1, open **Settings → Services → Add service**.
For older editors, use the API example below.

1. Enter the name `Mattermost`, code `mattermost` and description
   `File transfer for the assistant bot`.
2. Set the endpoint to the bot's server URL. Choose **Direct** for this
   example or configure **Broker** with Bearer authentication as shown below.
3. Map `MATTERMOST_URL` to the endpoint. Under **Credentials**, click
   **Add credential** for Direct. Bearer already has one row.
4. Enter `MATTERMOST_BOT_TOKEN` in **ENV name**, paste the bot token in
   **Secret** and click **Add service**.

The connector reads its own token from the variable named by
`mattermost.token_env`. The two tokens can differ but must authenticate
the same bot on the same server.

Without the editor, send an authenticated `POST /api/v1/services` to
Orpheus with the following JSON. Substitute the endpoint and test
placeholder in your client. Never commit the bot token.

```json
{
  "code": "mattermost",
  "name": "Mattermost",
  "description": "File transfer for the assistant bot",
  "endpoint": "https://chat.example.com",
  "delivery": "direct",
  "environment": {"MATTERMOST_URL": {"from": "endpoint"}},
  "credentials": {"key": "MATTERMOST_BOT_TOKEN"},
  "secrets": {"key": "example-only"}
}
```

Choose direct delivery to supply the bot token to the hooks. For broker
delivery, [configure the HTTP broker](https://github.com/orpheus-agents/orpheus/blob/v0.25.0/docs/service-broker.md#setup)
and select Bearer authentication. In the JSON above, set `delivery` to
`broker` and add `"broker": {"auth": "bearer"}`. Use the same `BROKER_ENCRYPTION_KEY` on
the Orpheus API and broker. Keep it separate from the signing key shared
by the worker and broker.

**Planned token rotation.** This procedure requires two valid tokens for
the same bot. Create an additional token and keep the original valid
through verification. Check which file hooks, agents and connectors use
the original. In this example only the hooks use the `mattermost` service.

1. Before a drain or revision change, [finish interactive work](#reload-and-operation),
   including pending retries. If several services or a service and `env_from`
   set the same agent ENV, conflicting values prevent startup. In that case,
   set `draining: true` on each affected workflow and reload to pause new
   requests and retries. Wait for accepted runs and hooks to finish.
2. Replace the secret in each affected file or agent service in Web.
   For `env_from`, recreate all workers with the updated variable.
3. For each connector using the token, update the variable named by
   `mattermost.token_env` and recreate the container. In this repository's
   Compose setup, edit `.env` and run `make start`.
4. If the agent receives the token directly, increase `revision` for fresh
   sessions. Once all copies agree, clear any drain set for rotation and
   reload to resume requests and retries.
5. Verify replies, file transfers and any agent access. Before revoking the
   old token, wait for pending retries to settle and all affected runs, hooks
   and deliveries to finish. Include uploads already in progress and runs
   started by retries, which can reuse an agent with the old token.

The `files` mapping has these defaults:

| Field | Default |
| --- | --- |
| `service` | `mattermost` |
| `max_per_post` | `5` |
| `max_file_bytes` | `10485760` |
| `max_image_bytes` | `20971520` |
| `max_batch_bytes` | `104857600` |
| `max_output_files` | `5` |
| `max_output_bytes` | `31457280` |

`max_per_post` and `max_output_files` accept values from 1 to 100.
The Mattermost server must support the configured number of attachments per post.
`max_batch_bytes` cannot exceed 100 MiB. SDK import sends file metadata and raw
bytes sequentially; memory use is bounded by one file rather than the whole batch.
`max_output_bytes` applies to each outgoing file. Input errors and exceeded limits
are recorded explicitly in the manifest. Incomplete output snapshots are never
published.

The `link_expansion` mapping defaults to `enabled: true`, `max_links: 5`, and
`max_posts: 20`. Only links to the same Mattermost installation are expanded.
Selection includes the exact linked target, even far into a thread. Links within
the current thread do not expand it again. Repeated files reuse a path keyed by
file ID; missing or changed copies are restored. Linked images use the same local
image viewing path as images in the main thread.

## Reload and operation

`SIGHUP` reloads the workflow directory atomically. A bad file, incompatible selection or unavailable catalog leaves the active
configuration intact. Process ENV settings and credentials should be changed
through a restart. Adding a connection or changing its URL/token reference also
requires a restart; workflow policy changes on existing connections reload in place. Mount the directory when using containers so that atomic file
replacement is visible inside the container.

**Finish interactive work before a reload.** If runs can need clarification,
pause automated triggers and ask users to hold new requests through the
maintenance window. Keep the old workflow open for replies and pending
retries with `draining: false`. Let retries settle and all resulting and
active runs finish before changing `files.service`, increasing `revision`
or enabling `draining`.

A drain blocks clarifications. If a run still needs a reply, lift the drain
on the old revision and let it finish before changing credentials. After
an effective revision change, new replies cannot reach runs on the previous
revision, even if a retry starts them after the reload.

Pending submissions retry with their original workflow. Setting
`draining: true` pauses those retries until submissions resume.
Keep the previous file service, agent services and credentials available.
Preserve worker variables referenced by `env_from` and their allowlist entries.
Retire these resources only after pending submissions have settled and all
runs using them have finished their final hooks and delivery. Deleting a
service revokes its broker tokens. Recreating the same code does not restore them.

Before removing a workflow, set `draining: true` and wait for delivery to finish.
Removing it stops admission and cancels active work. During `finalizing`, the
connector waits for the worker and does not interrupt the sandbox through SDK.
Removed-workflow tracking is in memory only; after restart, the deleted
workflow's namespace will no longer be enumerated.

Run one connector replica per source with sequential replacement. One process can
serve several sources from workflow definitions. Its
`mattermost/<workflow>` namespaces must have no other run initiators or sandbox
controllers. There is no local database or persistent volume.

Orpheus namespace discovery selects sessions whose latest run was created in the
last 21 days on the first successful discovery of each workflow after startup or
configuration reload. Later discoveries use the last seven days. Both windows
are fixed connector policy, independent of sandbox retention and `reconcile_from`.
The lower bound is inclusive and the upper bound is the start of discovery,
exclusive; every page uses the same bounds. Failed discoveries do not advance
the workflow's last successful discovery time.

Each due discovery first lists unfinished runs through session summaries
(`activity=active`) in the same window. The connector restores occupied run slots
before queueing thread histories for delivery recovery. Each due workflow blocks
new runs only while its active-work accounting is incomplete; failures in another
workflow do not block it. Channel polls and delivery recovery do not gate
admission. Reload cancels the obsolete scan and starts fresh accounting.
`max_concurrent_runs` still applies.

Periodic discovery adds found work without clearing local reservations or tracked
runs outside the window. Subsequent thread observations release completed work
and resolve uncertain admissions. A slow or failed archive read cannot invalidate
already restored capacity.

Thread scheduling uses two classes in the same `MAX_PARALLEL_THREADS` pool:

- `live`: Mattermost events, Orpheus notifications, post-submit observation,
  active-run polling, batch deadlines, capacity wakeups, and changes found by
  subsequent channel replays.
- `recovery`: session history discovery and the first replay of a channel.

A live event promotes an already queued recovery thread. Repeated events coalesce;
notifications arriving during a pass remain pending for its next pass. Each class
preserves FIFO order. When both classes are runnable, the scheduler starts one
recovery pass after seven live passes. Either class can use all workers when the
other has no runnable work. This ratio counts starts, not execution time. Running
passes are never preempted, and retry delays and permanent suspensions still apply.

At most 4,096 threads are tracked per connection. Recovery admission waits once
3,584 threads are tracked, leaving 512 places for live work. Existing threads can
still be promoted at the overall limit; no queued recovery work is evicted. A new
live notification rejected at the overall limit increments
`orpheus_mattermost_schedule_rejections_total`. Persisted history can rediscover
that work. These limits and the 7:1 scheduling policy are fixed connector policy.
Priority applies only after discovery; it does not shorten channel/session scans.

The window applies only to finding threads. Each selected thread still loads all
session generations, runs and messages. An old session with a recent run is
included. Known active work and pending delivery or admission continue to be
reconciled even when absent from a later discovery. Older unknown work can remain
undiscovered regardless of run status; namespace discovery does not guarantee
recovery beyond these windows. Mattermost channel replay and thread events can
still discover such threads independently.

`/health` (`/healthz`) checks the process; `/ready` (`/readyz`) reports the latest
reconciliation. `/metrics` exposes Go runtime and process metrics alongside reconciliation/error/reconnect/retry counters,
duration, active runs, suspended threads (`orpheus_mattermost_suspended_threads`),
last success, replay lag, pending inputs/outputs, and age of the oldest uncertain
admission. Queue gauges describe the last reconciliation,
not an instantaneous Mattermost snapshot. JSON logs contain identifiers and error
classes, without message bodies or credentials.

Scheduler metrics supplement these existing observations:

- `orpheus_mattermost_ready_threads{class="live|recovery"}` counts runnable threads
  waiting for a worker, excluding running passes, future polls and retry backoff.
- `orpheus_mattermost_queue_wait_seconds{class="live|recovery"}` is a histogram of
  runnable waiting time, sampled at dispatch. Promotion starts a live wait;
  backoff and the remaining time of an in-flight pass are excluded. It does not
  measure the time between an Orpheus answer and its Mattermost publication.
- `orpheus_mattermost_schedule_rejections_total` counts live notifications for new
  threads that could not enter the full queue. Discovery waits instead of rejecting.

The manager adds the same `source` label as on existing connector metrics.

An empty answer with no files produces no Mattermost post. Failure and
attachment delivery notices still appear when applicable.

Published agent answers and progress messages may be edited in Mattermost.
The connector preserves the edited text, including across restarts, and continues
processing new requests in the thread. It uses the delivery receipt to recognize
the original publication instead of comparing the current text with the original
answer. Editing a bot reply does not trigger an agent run or update the agent's
existing conversation history. Explicit links or context rebuilt for a replacement
session can include the current Mattermost text.

This rule applies only to agent answers and progress messages published by the
connector. User and external-bot input handling, connector-generated notices,
attachment verification, and receipt integrity checks remain unchanged.

OpenCode can turn a progress message into an answer with the same ID.
Render version 6 gives progress its own delivery key. The connector reuses
a matching prefix of text chunks and posts the final files separately. Older runs keep
their keys. A matching text-only receipt can still receive a separate file post.

A conflicting output receipt blocks only that message. Each reconciliation
that encounters the conflict logs its reason and increments
`orpheus_mattermost_delivery_conflicts_total` once per skipped message.
Other answers and new inputs can proceed.

Permanent POST failures and conflicting input rejection receipts suspend retries
for that thread. The connector keeps observing runs to release capacity.
Inspect the thread and settings before reloading to reset retries. Deleted bot
answers may be recreated. Exactly-once delivery across Mattermost and Orpheus is
not guaranteed: `pending_post_id` supplements durable receipts but has a short TTL.

WebSocket events enqueue only the affected thread; SSE events enqueue the owning
session's thread. Duplicate hints coalesce. The worker pool processes threads
independently, with one history snapshot per attempt and no barrier between
unrelated threads. Discovery runs separately. At most 4096 threads are queued;
REST discovery waits for queue space, and event overflow requests a rescan.
Unchanged thread fingerprints suppress redundant processing during channel polls;
threads without possible triggers are skipped. Active and pending work retains
periodic reconciliation. SSE starts at the watermark of the fetched history.

The first successful replay of each channel after startup or configuration reload
reads from `reconcile_from`. Later polls read from the later of `reconcile_from`
and seven days before that channel's poll starts. Newly discovered channels also
start at `reconcile_from`. A failed replay does not record a successful scan:
initial failures retain the full startup range for retry. The boundary applies
to each post's creation time, including replies, rather than its edit time or the
thread root's age. Each selected thread is still fetched in full for context.

Periodic channel replay intentionally stops searching older posts. If channel
access is lost for longer than seven days, or an older post is edited while its
WebSocket event is missed, that work can remain undiscovered until another event
or a full startup/reload replay finds it. Known active and pending work continues
its normal reconciliation. Concurrent writes can shift offset pages; later polls
revisit posts still inside their window, while admission keys suppress duplicates.
Channel replay uses page/per-page, not `since` or `before`, which can truncate
results or lose posts sharing a timestamp at a page boundary.
