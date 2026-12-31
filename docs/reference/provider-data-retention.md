# Provider data retention

For operators choosing an agent and account. Sources read **2026-10-15**, and Google's **2026-12-27**; recheck them when the account, plan, client, or vendor terms change.

Peer's fence describes local permissions. It does not determine what a provider stores or uses for training. Training exclusion, a retention period, and zero data retention (ZDR) are separate properties.

**Labels:** **Vendor-documented** attributes a statement to the cited primary source. **Inference** applies those statements to this integration. **Unknown** identifies a claim the consulted sources do not establish. None of these labels certifies an individual account's configuration.

## Authentication in this integration

**Source-verified:** the Codex driver preserves the operator's `HOME`/`CODEX_HOME` for cached login; the Gemini driver gives `agy` a scoped home with the existing OAuth token; the Claude driver preserves its login configuration while filtering ambient API-key variables, and also passes Claude's own `CLAUDE_CODE_OAUTH_TOKEN`, a subscription sign-in.[^drivers] These paths do not identify the subscription tier or prove an organization's retention entitlement. The discussion below concerns those login paths, not an assumed API-key deployment.

## Codex through ChatGPT login

- **Vendor-documented:** OpenAI distinguishes ChatGPT sign-in, governed by the ChatGPT workspace's controls, from API-key sign-in, governed by the API organization's data settings.[^openai-auth]
- **Vendor-documented:** OpenAI lists no training on business data by default for Business, with Enterprise/Edu inheriting those protections and offering additional retention controls.[^openai-plans]
- **Vendor-documented, Enterprise/regulated context:** OpenAI's Codex HIPAA guide states that it does not train on ChatGPT Enterprise or Codex data and that ChatGPT-authenticated activity has audit records available for up to 30 days. That audit-record period is not a universal deletion deadline for every content category.[^openai-enterprise]
- **Unknown:** those sources do not establish one consumer ChatGPT-login retention period, a complete consumer training-policy statement, or automatic ZDR eligibility for this integration. Confirm the selected workspace and its applicable data controls; do not extrapolate the regulated guide into a consumer guarantee.
- **Inference:** API retention defaults and approved API ZDR controls cannot be inherited merely by signing into Codex with ChatGPT. OpenAI's API documentation describes separately approved retention controls and endpoint-specific exceptions; it does not grant this login path those controls.[^openai-api]

## Gemini through Antigravity (`agy`) OAuth

- **Vendor-documented:** Antigravity's terms describe storing interactions and metadata, using interactions for evaluation and improvement, potential employee/contractor review, a settings preference for that use, and deletion in Settings or by email. With telemetry off, Google still uses the data to provide the service, handle feedback and keep it safe. Access through Gemini for business or Google Cloud follows the terms the administrator accepted.[^google-terms]
- **Vendor-documented:** Google permits running the unmodified CLI in headless mode (`agy -p`), including "calling it as a tool or subagent from another harness". It prohibits using Antigravity credentials, such as OAuth tokens, directly in third-party software, using the harness as a raw model proxy for an external agent loop, and sharing or reselling an entitlement. A violation can suspend Antigravity access, with an appeal path.[^google-terms][^google-faq]
- **Vendor-documented:** some third-party models in Antigravity need telemetry on, are not eligible for ZDR, and are kept for 30 days by their provider.[^google-terms]
- **Inference:** peer starts the installed, unmodified `agy` in headless mode and never signs in to Google itself. In a sandboxed run it links or copies `agy`'s own sign-in into the private home that `agy` uses. We read this as the permitted use, but Google has not reviewed peer.
- **Unknown:** the consulted pages establish neither a fixed retention/deletion interval nor ZDR eligibility for this OAuth path. They do not establish that a paid consumer subscription acquires Cloud enterprise protections.
- **Inference:** OAuth alone is not a no-training or ZDR guarantee. Verify the actual account agreement and settings; this reference neither changes them nor establishes support for a particular wrapper deployment.

## Claude through Claude Code login

- **Vendor-documented:** for Free/Pro/Max accounts, Anthropic describes model-improvement training when the preference is enabled, with five-year retention; when disabled, it describes 30-day retention. For commercial Team/Enterprise/API users it describes no training by default, subject to explicit sharing choices, and a standard 30-day retention period. Feedback submissions have separate retention rules.[^claude-data]
- **Vendor-documented:** Claude Code ZDR is available to qualified Claude for Enterprise organizations through separate enablement; ordinary Enterprise membership is insufficient. Requests must authenticate into that enabled organization. Personal-account sessions are not covered. Legal/misuse exceptions and third-party integrations remain outside a blanket no-storage promise.[^claude-zdr]
- **Inference:** the existing login could belong to either a consumer or commercial account. Peer does not enroll it in ZDR. Confirm the selected organization rather than treating every Claude Code login as an API account or an enterprise entitlement.

## Validation

Policy statements above were checked against the linked vendor pages on the stated date; authentication statements were checked against driver source. No account settings, contracts, credentials, or live provider requests were inspected. Unknowns remain unknown rather than taking an API policy as a substitute.

## Sanity-check

Turning off training does not prove zero retention. ZDR on an inference service does not erase local transcripts, peer's registry/envelopes/blobs, feedback, or data sent to independent integrations. Peer makes no account-wide retention guarantee from a fence profile.

[^drivers]: Repository implementation: [Codex environment](../../internal/peer/driver/codex/env.go), [Gemini scoped authentication](../../internal/peer/driver/gemini/fenceconfig.go), [Claude environment](../../internal/peer/driver/claude/secrets.go).
[^openai-auth]: OpenAI, [Authentication](https://learn.chatgpt.com/docs/auth), read 2026-10-15.
[^openai-plans]: OpenAI, [Codex pricing](https://learn.chatgpt.com/docs/pricing), Business and Enterprise/Edu plan sections, read 2026-10-15.
[^openai-enterprise]: OpenAI, [HIPAA configuration guide for Codex](https://learn.chatgpt.com/docs/hipaa-configuration), shared-responsibility and sign-in sections, read 2026-10-15. Its regulated context is material to the scope above.
[^openai-api]: OpenAI, [Data controls in the OpenAI platform](https://developers.openai.com/api/docs/guides/your-data), read 2026-10-15. Cited to distinguish API controls, not to apply them to subscription login.
[^google-terms]: Google, [Antigravity Additional Terms of Service](https://antigravity.google/terms), terms 3, 5 and 6 and enterprise-access preamble, read 2026-12-27.
[^google-faq]: Google, [Antigravity FAQ](https://antigravity.google/docs/faq/), data-collection, third-party software and headless-mode questions, read 2026-12-27.
[^claude-data]: Anthropic, [Claude Code data usage](https://code.claude.com/docs/en/data-usage), training and retention sections, read 2026-10-15.
[^claude-zdr]: Anthropic, [Claude Code zero data retention](https://code.claude.com/docs/en/zero-data-retention), eligibility, organization scope, exclusions and policy-violation sections, read 2026-10-15.

Prepared by GPT-6, reasoning effort unavailable, Codex app, 2026-10-15.
