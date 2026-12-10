# Chat entrypoints: Slack, Teams, Google Chat

Field names are real keys for naming and recognition; full YAML shape and validation belong to `sam-declarative-config` (or pull a UI-created entrypoint). The builder UI form is generated from the same schema.

## Slack (GA)

**Socket Mode only** — the entrypoint opens an outbound WebSocket to Slack; no public URL, no Events-API webhook mode exists. Don't offer one.

**Slack-side setup (the user does this at https://api.slack.com):**
1. Create an app, **enable Socket Mode**, generate an app-level token (`xapp-…`) with `connections:write`.
2. Bot token scopes the entrypoint uses: `app_mentions:read`, `channels:history`, `chat:write`, `files:read`, `files:write`, `im:history`, `im:write`, `reactions:write`, `users:read`, `users:read.email`, `users.profile:read`.
3. Event subscriptions: `app_mention`, `message.channels`, `message.im` — delivered over the Socket Mode WebSocket; there is **no Request URL to configure**.
4. Install to workspace → bot token (`xoxb-…`); invite the bot to target channels.

**Agent Mesh-side fields:** `bot_token` (xoxb, required), `app_token` (xapp, required), `default_agent_name` (optional; the create form pre-fills the Orchestrator — see "Agent routing and refusals" for what an unset or unknown value does). Optional knobs exist for the initial status message, markdown correction, and feedback buttons.

**Routing:** `@AgentName` mention, else `default_agent_name` (Teams routes the same way) — see "Agent routing and refusals" below for the exact rule. A Slack thread maps to one Agent Mesh session, so follow-ups in-thread keep context; DMs work the same way. Replies stream back into the thread; artifacts upload as files. `!help` lists the agents the asker can actually invoke, by display name. **Silent no-response usually means the bot wasn't invited to the channel** or an event subscription is missing — check those before the tokens.

## Microsoft Teams (GA)

**Azure-side:** an Azure Bot Service registration provides `microsoft_app_id` (GUID) and `microsoft_app_password` (client secret); `microsoft_app_tenant_id` only for single-tenant bots. The Bot Framework delivers messages by **webhook**, so the entrypoint needs a public URL — the UI's **networking details** view shows the exact endpoint to register.

**Agent Mesh-side fields:** the three credentials above plus `default_agent_name` (optional, same behaviour as Slack), `initial_status_message`, `enable_typing_indicator`, `max_download_file_size_mb`.

## Google Chat (Early access)

Say Early access plainly; the configuration schema and behaviour may still change.

**Google-side setup (the user does this in the Google Cloud console):** a Google Cloud project with the Google Chat API enabled, the Chat app configured there, and a service account whose JSON key Agent Mesh holds. Leave **Build this Chat app as a Google Workspace add-on** selected — the supported configuration depends on it, and the add-on then signs its requests with a Google-managed account of its own.

**Agent Mesh-side fields:** `service_account_key` (the service account's JSON key — it authenticates the outbound calls that post replies; **required on the create form, optional in YAML**, where leaving it out makes the entrypoint use the deployment's own Google credentials, as on Workload Identity), `addon_service_account_email` (the add-on's Google-managed account, exactly `service-<project number>@gcp-sa-gsuiteaddons.iam.gserviceaccount.com`), `endpoint_url` with `auth_audience_type: endpoint_url` — **normally leave `endpoint_url` empty**: the platform builds it at deploy from the deployment's own external web address, and you set it by hand only when that address is missing or is not `https://`, `default_agent_name` (optional, same behaviour as Slack), `allowed_email_domains`, `run_as` / `use_user_identity_in_channels`, `thread_history_limit`, `artifact_drive_folder_id` with `artifact_drive_access_days` (default 30, max 365), `initial_status_message`, `feedback_enabled`. The add-on account and the endpoint URL go together: `addon_service_account_email` is rejected unless `auth_audience_type` is `endpoint_url`, because add-on requests are addressed to the endpoint rather than to the project.

Google delivers events by **HTTPS POST**, so the entrypoint needs a public URL — the UI's **networking details** view shows the exact endpoint to register as the app's URL.

**Identity is the Google Workspace email** on the Chat event, matched to an Agent Mesh user. A sender whose event carries no email is refused, so a deployment with no SSO — Desktop among them — cannot serve any sender, since there are no email claims to match. `allowed_email_domains`, when set, restricts which domains are served at all.

**Routing:** `@AgentName` mention, else `default_agent_name` — the same rule as Slack and Teams, below. A Chat thread maps to one Agent Mesh session. Every new top-level direct message starts its own thread, so it starts a **fresh** conversation; only a reply inside that thread continues one. **A Chat app cannot attach a file.** With `artifact_drive_folder_id` set, the entrypoint uploads each file the agent creates to that shared drive and shares it with the asker. Without it, nothing is attached: a Markdown or plain-text file up to 24 KiB is posted as text in the conversation, and every other file is only named, with a link to the web UI. Tell the user to set a Drive folder whenever they expect to receive real files.

**Commands get no reply.** The entrypoint acts on messages and on clicks of the buttons it posts, and on nothing else. Slash commands and quick commands configured on the Chat app are dropped silently, so never offer one as a way to reach an agent.

## Channel identity (Slack, Teams, Google Chat)

A 1:1 DM always runs as the asker. A message in a shared surface — a channel or group chat — does **not** by default: it runs as a service account, so an agent answering in front of others cannot use the asker's personal access. That service account is the one named by `run_as`, and an unset `run_as` means the built-in `system:default` (not the asker). Set `use_user_identity_in_channels: true` to opt out and run channel messages as the real asker; `run_as` is then ignored. The legacy `run_as: "channel-user"` still loads but is deprecated, mapped to the Orchestrator-only `system:channel` with a WARN.

## Agent routing and refusals (Slack, Teams, Google Chat)

One rule serves all three; there is no per-channel routing config.

- A mention matches an agent's broker name **or** its display name, and only among agents the message's run-as identity is allowed to invoke. In a DM that is the sender; in a channel it is the service account described in "Channel identity" above, not the sender's own access. An agent that identity cannot use is treated as though it were not there.
- A mention **at the start of the message** is the sender naming a target. If it matches nothing they can use, the message is refused rather than falling back to `default_agent_name` — answering as some other agent than the one named is worse than an error. A leading typo therefore now gets a refusal. Trailing `.`, `-` and `_` are read as sentence punctuation, so `@Reporter. what's the status` still reaches `Reporter`.
- A mention **later in the message** routes if it matches a usable agent and otherwise falls through to `default_agent_name`, so a stray `@` in prose is not an error.
- No mention: `default_agent_name`. Set it explicitly — left unset, the fallback is the alphabetically first discovered agent, which changes as agents come and go. A name that matches no running agent is not silently replaced: the sender gets a reply that the entrypoint is misconfigured, and the entrypoint logs a WARN.

Refusal wording is deliberate, so don't "improve" it per surface:

- A refusal never contains an agent's broker instance name (`agent_<uuid>` for anything platform-deployed) and never a raw Go error.
- "That agent exists but you're denied" and "no such agent" produce the **same** message. Differing replies would let anyone enumerate the mesh's agents from a chat client one mention at a time. Operators get the distinction from the entrypoint's logs; the sender never does.
- A permission boundary reads differently from a retryable fault, so a sender who can never succeed is not told to try again.
- Because the surface's identity is an email, a refusal may also offer a WebUI sign-in, since signing in once links that email to a Agent Mesh user.

## Custom chat apps on their own domain (web UI entrypoint)

An operator's own chat app on another domain logs users in with OAuth 2.0 authorization_code + PKCE against the web UI entrypoint, then calls `/api/v2/chat` with a Bearer token. It is configured on the web UI entrypoint's gateway config, not as an entrypoint type:

```yaml
chat_clients:
  - client_id: my-chat-app
    redirect_uris: ["https://chat.example.com/callback"]
```

- Redirect URIs match exactly: https only (localhost excepted), no wildcards. The origins of an app's redirect URIs are the only origins allowed to call `/api/v2/chat` from a browser; if the app's API calls come from a different site than its login callback, register a second redirect URI on that site. The entrypoint refuses to start on an invalid entry. It needs a gateway database and the OIDC login provider: with any other provider the gateway refuses to start. `chat_clients` is read from the web UI gateway's `app_config` (a self-hosted gateway YAML); the UI, `sam config`, declarative config and the Helm chart do not set it yet.
- The app sends the user to `GET /api/v2/chat/oauth/authorize` (`client_id`, `redirect_uri`, `response_type=code`, `state`, `code_challenge`, `code_challenge_method=S256`), receives `?code&state` at its redirect URI (no tokens in the URL), and posts the code with its `code_verifier` to `POST /api/v2/chat/oauth/token` (form-encoded). The response is `access_token`, `token_type`, `expires_in`, `refresh_token`; refresh tokens rotate on each use. Sending a refresh token that was already used revokes every token from that login, so the app keeps one refresh in flight at a time and stores the new token before using it. An unused refresh token expires after the web UI's idle timeout (`sam_access_token.idle_timeout_seconds`, 4 hours by default; 30 days when the timeout is off), so an app left closed longer than that sends the user through authorize again.
- Codes are single-use and expire after 1 minute. CORS for `/api/v2/chat` carries no credentials; the web UI keeps its own `cors_allowed_origins`. The chat token works only under `/api/v2/chat/`. `loginUrl` in `/api/v2/chat/config` is the web UI's cookie login, for clients on the gateway's own origin; a chat app on another origin starts at the authorize URL above.

## Common to all three

- Tokens/secrets are masked after save; `sam config pull` exports them as `${VAR}` placeholders.
- The entrypoint identifies the human (Slack/Teams profile email, Google Workspace email) — that identity is what RBAC and audit see, except where a service account carries authorization instead — a channel message by default (see "Channel identity" above) — and the human is then kept for audit only; identity/permission depth → `sam-operate`.
- Verify by sending a real message and watching the reply; auth failures surface in the entrypoint's logs and deployment status.
