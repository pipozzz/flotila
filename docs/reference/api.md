# API

Authentication and roles: [Users and sign-in](/guide/sign-in). Any route
may answer `429` with `Retry-After` when a credential or address goes over
the [rate limits](/guide/sign-in#rate-limits).
A machine-readable [OpenAPI](#openapi) description of every route is at
`GET /api/openapi.json`. Apps, databases and projects carry an `ETag` for
[optimistic concurrency](#optimistic-concurrency-and-idempotency-keys), and
creating POSTs take an `Idempotency-Key`.

```
POST   /api/login                {"username","password","code"} → HttpOnly session cookie (12 h);
                                 code: 2FA code or recovery code, needed when the user has 2FA
                                 (401 {"totp_required":true} without it)
POST   /api/auth/ci-token    {"token","project"}: a CI job's OIDC ID token for a short-lived token
                                 limited to the project of the CI trust rule it matches →
                                 {"token","expires","project","role","rule","subject","scopes"}, see
                                 [Deploys from CI](/guide/ci)
GET    /api/projects/{p}/ci-trust  CI trust rules: {"name","issuer","audience","claims","role",
                                 "ttl_minutes","allow_ips","scopes","created","created_by","last_used",
                                 "last_subject","usage"} (usage: what its tokens used, like a
                                 token's, scopes only; [right-sizing](/guide/sign-in#right-sizing-token-scopes))
PUT    /api/projects/{p}/ci-trust/{name}  {"issuer":"github"|"gitlab"|URL,"audience","claims":
                                 {claim: pattern},"role","ttl_minutes","allow_ips":[CIDR…]}
                                 (admin of the project); allow_ips: the exchange and its tokens
                                 only from these addresses (403 elsewhere); "scopes": what its
                                 tokens are for ([token scopes](/guide/sign-in#token-scopes))
DELETE /api/projects/{p}/ci-trust/{name}  also revokes the tokens it gave
GET    /api/projects/{p}/access-review  (admin of the project) who has access to the project:
                                 {"rows":[{"kind":user|team|token|ci_trust|deploy_hook|invite|
                                 elevation,"id","name","role","via":[…],"owner","app","members",
                                 "teams","projects","scopes","allow_ips","created","expires",
                                 "last_used","detail","flags":[admin|unused_90d|never_expires|
                                 no_2fa|broad|disabled|sso_managed|expired],"revoke":{"label",
                                 "method","path","body"}}],"counts","kinds","last_review",
                                 "reviews","every_days","due_at","overdue"}; revoke is the
                                 existing request that takes the row's access away, present
                                 when the caller may send it; ?format=csv the rows as CSV,
                                 see [Access review](/guide/access#access-review)
POST   /api/projects/{p}/access-review/attest  {"note"} (admin of the project) marks the access
                                 as reviewed now (who, when, note; the last 20 are kept)
PUT    /api/projects/{p}/access-review/settings  {"every_days"} (admin of the project) remind
                                 (access_review_due, digest line) when no review in that many
                                 days: 7-730, 0 = off
POST   /api/login/passkey/options  start a passwordless sign-in → {"state","options"}
                                 (PublicKeyCredentialRequestOptions, base64url fields)
POST   /api/login/passkey        {"state","id","client_data_json","authenticator_data",
                                 "signature","user_handle"} → session cookie; the state from
                                 the options or from the "passkey" a password sign-in with 2FA
                                 returns next to totp_required
GET    /api/login/hint           no sign-in: {"no_users":true|false}, whether nobody has an
                                 account yet (the login screen then opens on the install
                                 token); nothing else, false when it cannot be read
POST   /api/cli-auth             no sign-in (rate class auth, 10 a 5 minutes per address):
                                 {"host","public_key" (the CLI's X25519 key, base64)} → 201
                                 {"code" (XXXX-XXXX),"secret" (the device secret, kept only as a
                                 hash),"url" (#/cli-auth?code=…),"name" (cli@<host>),"expires",
                                 "expires_in" (600 s),"interval"}; see [browser login](/guide/cli#browser-login)
POST   /api/cli-auth/poll        no sign-in: {"code","secret"} → 202 {"status":"pending"}; 200
                                 {"status":"approved","sealed_token" (sealed:v1:… to the CLI's
                                 key),"user","token_id","name","expires_at"} once (up to 2 minutes
                                 after the expiry), the request is deleted check-and-set; 403
                                 {"status":"denied"}; 404 unknown, expired, collected or another
                                 secret (an approved token nobody collected is revoked); 503
                                 read-only
GET    /api/cli-auth/{code}      a browser session (403 for tokens): the request to approve →
                                 {"code","host","name","addr","agent","created","expires",
                                 "status","max_days","default_days"}; 404 unknown or expired
POST   /api/cli-auth/{code}/approve  {"expires_in" (default 90d, at most the token policy's
                                 maximum),"projects","role","scopes"} (browser session): mints
                                 an API token named cli@<host> for the caller, sealed for the
                                 CLI; audited, event `cli_login`; 409 decided already
POST   /api/cli-auth/{code}/deny the CLI's next poll gets 403
GET    /api/setup                first-run setup (admin): {"steps":[{"id" (admin, first_app,
                                 backups, notifications, registry, apps_domain),"title","group"
                                 (start: admin, first_app; production: the rest),"state" (done:
                                 the cluster has it; skipped; todo),"detail","skipped":{"at","by"}}],
                                 "done" (done or skipped),"total","complete","dismissed":{"at",
                                 "by"},"no_users"}; done is read from the cluster every time,
                                 see [First-run setup](/guide/getting-started#first-run-setup)
PATCH  /api/setup                {"steps":{"<id>":"skipped"|"todo"},"dismissed":bool} (admin):
                                 skip a step or take the skip back, hide or show the
                                 Overview's checklist; written check-and-set in flotila/setup
                                 → the GET view; 422 unknown steps or states; `project` (the
                                 first-project step of earlier releases) is taken as first_app
POST   /api/setup/admin          {"username","password"} (admin, usually the install token):
                                 a new admin account → 201 {"name","role"}; 409 when the name
                                 is taken (an existing account is never changed here), 422
                                 invalid or reserved name (root, dev), password under 10 or
                                 over 256 characters; 403 for an admin limited to projects
POST   /api/logout               ends the session (its record too)
GET    /api/me                   name, role (account-wide), projects (visible; none = all),
                                 project_roles (the role per project where it differs), teams,
                                 scopes (a token's; none = all)
PUT    /api/me/password          {"current","new"}; signs out other sessions; the new one is
                                 checked against the [password rules](/guide/sign-in#passwords)
GET|POST /api/me/tokens          own API tokens ({"name","projects","role"}: optional limits,
                                 see [limited tokens](/guide/sign-in#limited-api-tokens);
                                 "expires_in" ("90d", "12h") or "expires_at": its
                                 [expiry](/guide/sign-in#token-expiry), required within the
                                 cluster's maximum when one is set; "allow_ips": up to 20
                                 CIDRs or addresses it may be used from, see
                                 [IP allowlists](/guide/sign-in#token-ip-allowlists); "scopes":
                                 read, deploy, env, logs, exec, addons, admin, routes outside them
                                 answer 403, see [token scopes](/guide/sign-in#token-scopes));
                                 the token is shown once; GET lists "last_used", "expires_at",
                                 "allow_ips", "scopes" and "usage" (used against granted, see
                                 GET /api/tokens/{id}/usage); a token limited to projects or a role
                                 below admin makes none (403), and one made by an expiring
                                 token expires no later than it (422 past it)
PATCH  /api/me/tokens/{id}       {"allow_ips":[…]} change the allowlist ([] = anywhere); not
                                 with a limited or allowlisted token (403); {"scopes":[…]},
                                 {"projects":[…]} narrow the token: each must be among what it
                                 has (422 widening, [] = all is widening); a limited or scoped
                                 token narrows only itself (403), with the admin scope; audited
DELETE /api/me/tokens/{id}
GET    /api/me/totp              {"enabled","recovery_left"}
POST   /api/me/totp              start 2FA setup → {"secret","url"} (otpauth:// for a QR code)
POST   /api/me/totp/confirm      {"code"} turns it on → {"recovery_codes"} (shown once)
POST   /api/me/totp/recovery     {"code"} new recovery codes
DELETE /api/me/totp              {"code"} turns it off
DELETE /api/users/{name}/totp    turn off a user's 2FA, e.g. a lost phone (admin)
GET    /api/me/passkeys          [{"id","name","synced","created","last_used"}] (browser session)
POST   /api/me/passkeys/options  start a registration → {"state","options"}
POST   /api/me/passkeys          {"state","name","id","client_data_json","authenticator_data",
                                 "public_key" (SPKI, getPublicKey()),"public_key_algorithm",
                                 "password" (when the sign-in is older than 15 min)} → 201
PATCH  /api/me/passkeys/{id}     {"name"}
DELETE /api/me/passkeys/{id}
DELETE /api/users/{name}/passkeys  remove all of a user's passkeys (admin)
GET    /api/me/sessions          browser sessions [{"id","created","last_seen","expires","ends",
                                 "ip","user_agent","method","current"}]; method: password, passkey,
                                 password+passkey, sso:<provider>; ends: when the session policy
                                 (idle timeout from last_seen, lifetime) or expires ends it
DELETE /api/me/sessions/{id}     revoke one
DELETE /api/me/sessions          revoke all (also those without a record: moves the user's
                                 session generation); ?others=true keeps the caller's own
GET|DELETE /api/users/{name}/sessions[/{id}]  the same for any user (admin)
GET    /api/sessions/policy      {"idle_minutes","max_hours","reauth_minutes"}: the cluster's
                                 session policy (0 = none; reauth_minutes default 10, 0 = off);
                                 see [session policy](/guide/sign-in#session-policy)
PUT    /api/sessions/policy      {"idle_minutes": 0 | 15-720, "max_hours": 0 | 1-12,
                                 "reauth_minutes": 0 | 1-720} (admin; reauth_minutes left out
                                 stays); a session past either of the first two gets 401 on its
                                 next request
GET    /api/me/reauth            step-up re-authentication: {"minutes","reauth_at","until",
                                 "password","totp","passkey","sso":[{"name","title"}]}: the
                                 window, the session's last sign-in or confirmation and how the
                                 caller can confirm; see [step-up](/guide/sign-in#step-up-re-authentication)
POST   /api/me/reauth            {"password","code"} or {"passkey":{"state","id",
                                 "client_data_json","authenticator_data","signature",
                                 "user_handle"}}: confirm who the session's user is (browser
                                 sessions only, 422 for tokens) → {"reauth_at","until","minutes"};
                                 401 wrong (with "totp_required": true when the code is missing),
                                 429 with the login limits; reauth:<method> in the sign-in
                                 history. Sensitive routes of a session without a sign-in or
                                 confirmation within reauth_minutes answer 403
                                 {"error":"reauth_required","code":"reauth_required","minutes"};
                                 API, CI tokens, deploy hooks and the root token are not affected.
                                 Single sign-on: GET /api/sso/{name}/login?reauth=1&return=#/…
                                 (prompt=login / ForceAuthn) comes back to /?reauth=ok#/…
POST   /api/me/reauth/passkey/options  {"state","options"}: a passkey request to confirm with
GET    /api/rate-limits          {"limits":{"read","write","exec","auth"},"defaults","custom",
                                 "recent":[{credential,class,at,count}]}: requests a minute per
                                 class (0 = none), which are set, this replica's latest refusals
                                 (admin); see [rate limits](/guide/sign-in#rate-limits)
PUT    /api/rate-limits          {"read","write","exec","auth": 0 | 10-100000 | null} (admin);
                                 left out or null = the default. Over a limit: 429 + Retry-After
GET    /api/hardening            {"root_token":"full"|"break_glass","root_token_restricted",
                                 "admins","admin_allow":[CIDR…]|["private"],"admin_domain",
                                 "edge_enforces","your_address","dev","open_paths",
                                 "outbound_private":[kind…],"outbound_classes":[kind…],
                                 "public_shares"} (admin); see [Hardening](/guide/hardening)
PUT    /api/hardening            {"root_token","admin_allow","outbound_private","public_shares",
                                 "confirm"} (admin; public_shares: share links may be opened
                                 without a sign-in ([share links](/guide/hardening#share-links));
                                 outbound_private: kinds of outbound requests allowed to reach
                                 private networks, of webhooks, checks, contacts, gitops,
                                 log_drains ([outbound requests](/guide/hardening#outbound-requests));
                                 a field left out stays): break_glass needs an enabled admin user (422); the
                                 root token then needs X-Flotila-Break-Glass: <reason> (3-200
                                 characters; websockets: subprotocol breakglass.<base64url>),
                                 else 401 {"code":"break_glass_required"}; uses are
                                 root_token_used events. admin_allow: up to 20 addresses/CIDRs
                                 or ["private"], [] = none, written to the edge variable's
                                 ADMIN_ALLOW; one without the caller's address: 409
                                 {"code":"admin_lockout"} unless "confirm": true
GET    /api/hardening/lockdown   {"on","scope","since","by","exempt","lifted_by","lifted_at"} + for
                                 cluster admins "reason","allow_tokens","revoked_sessions",
                                 "revoked_tokens" (viewer); see [lockdown](/guide/hardening#lockdown)
POST   /api/hardening/lockdown   {"reason","scope":"cluster"|<project>,"allow_tokens":["<user>/<token id>"|
                                 "ci:<project>/<rule>"],"revoke_sessions","revoke_tokens"} (cluster
                                 admin, step-up): turns the lockdown on (or changes the one in force);
                                 lockdown_enabled event to every channel. While on, writes of
                                 non-admins answer 423 {"code":"lockdown"}, non-admins' API/CI
                                 tokens 401 {"code":"lockdown"} unless allowed, terminals, file
                                 copies, proxies and temporary credentials need an admin and a
                                 reason (428 reason_required)
DELETE /api/hardening/lockdown   lifts it (cluster admin, step-up); lockdown_lifted event
GET    /api/announcements        the [announcements](/guide/ui#announcements) shown to the caller now:
                                 [{"id","title","body" (Markdown),"level" (info | warning |
                                 critical),"starts","ends","projects","dismissible","public",
                                 "active","dismissed"}], for everyone or a project the caller
                                 sees, not dismissed by them, the most severe first;
                                 ?all=true also the dismissed ones, and for cluster admins
                                 every record (scheduled and ended ones too, with "by" and
                                 "source") (viewer)
GET    /api/announcements/public  no sign-in: the public ones for the sign-in page
                                 [{"id","title","body","level","starts","ends"}]
POST   /api/announcements        {"title" (one line, 1-120),"body" (Markdown, 4 KiB),"level",
                                 "starts","ends" (RFC 3339; default now / until deleted),
                                 "projects" ([] = everyone),"dismissible" (default true),
                                 "public" (only without projects),"notify","channels" ([] =
                                 every channel)} → 201 (cluster admin); announcement_created
                                 event, sent to the channels with notify (none picked: every
                                 channel not kept for other projects). At most 50 and 56 KiB
                                 kept (409 beyond); ended ones go after 7 days, or first when
                                 full. In flotila/announcements
DELETE /api/announcements/{id}   remove one (cluster admin)
POST   /api/announcements/{id}/dismiss  hide a dismissible one for the caller on every browser
                                 and the CLI (kept in their preferences' "dismissed", the
                                 last 100); 422 for one that is not dismissible
GET    /api/admin-approval       {"enabled","actions":[…],"available":[{name,title,always}],"admins",
                                 "suspended","pending","updated_by","updated"} (admin): the
                                 [two-person rule](/guide/hardening#two-person-rule)
PUT    /api/admin-approval       {"enabled","actions":["users","projects","purge",
                                 "security_policies","hardening","backups"]} (admin); turning it on
                                 needs two enabled admins (422); while on, this change waits for
                                 another admin itself. A covered request answers 202
                                 {"admin_approval":{id,action,summary,…},"status":"pending admin approval"}
GET    /api/admin-approvals      [{id,action,route,summary,method,path,requested_by,via,requested,
                                 expires,status,decided_by,decided,comment,code,error}] (?status=);
                                 cluster admins see all, others their own; never the body
GET    /api/admin-approvals/{id} one request
POST   /api/admin-approvals/{id}/approve  {"comment"} (another cluster admin, never who asked):
                                 the request runs now through the API as the approver:
                                 {"admin_approval","result"} with the replayed status code
POST   /api/admin-approvals/{id}/reject   {"comment"}: another admin rejects it, or who asked
                                 withdraws it
GET    /api/password-policy      {"min_length","check_breached"}: the cluster's password policy;
                                 see [passwords](/guide/sign-in#passwords)
PUT    /api/password-policy      {"min_length": 10-64, "check_breached"} (admin); new passwords
                                 (users, own change, invites, first admin) that fail it answer 422
                                 naming the reason, never the password; check_breached asks Have
                                 I Been Pwned with the SHA-1's first 5 characters (off by default)
GET    /api/two-factor/policy    {"enabled","roles","grace_days","exempt_sso","since"}: the
                                 cluster's two-factor policy; see
                                 [two-factor policy](/guide/sign-in#two-factor-policy)
PUT    /api/two-factor/policy    {"enabled", "roles": [] (everyone) | ["admin","deployer",…],
                                 "grace_days": 0-90, "exempt_sso"} (admin); since is set when it
                                 is turned on and kept while it stays on. A browser session of a
                                 covered user without a second factor after the grace period gets
                                 403 {"error","code":"2fa_required"} on everything but GET /api/me,
                                 /api/me/totp*, /api/me/passkeys*, /api/me/sessions* and the GET
                                 above; GET /api/me has "two_factor": {"status","deadline"},
                                 GET /api/users "two_factor_policy" (status: ok, grace, blocked,
                                 exempt; omitted when not covered)
GET    /api/me/signins           sign-in history, 90 days, newest first [{"time","ip","agent",
                                 "method","result","reason","groups","synced","new_device"}]; method: password,
                                 password+totp, passkey, password+passkey, sso:<provider>,
                                 reauth:<one of those> (a step-up confirmation);
                                 result: ok, failed, refused
GET    /api/users/{name}/signins the same for any user (admin)
GET    /api/sso                  sign-in buttons (no auth)
GET|PUT|DELETE /api/sso/providers[/{name}]               (admin); kind oidc, github or saml
                                 (metadata_url or metadata, email/name/groups_attribute); views
                                 carry callback (SAML: the ACS URL), entity_id, scim, scim_url;
                                 group_mappings [{"group","team","project","role"}] (at most 100;
                                 a team and/or a project role; teams must exist, not SCIM's):
                                 applied at every sign-in, and to everyone from their last
                                 sign-in's groups when they change; DELETE takes back what they
                                 gave; see [Sign-in](/guide/sign-in#group-mappings)
GET    /api/sso/providers/{name}/groups  [{"user","key","groups","at","teams","bindings"}]: each
                                 linked user's groups at the last sign-in through the provider
                                 and the teams and project roles its mappings gave, newest first
                                 (admin)
GET    /api/sso/{name}/metadata  the SAML service provider's metadata (no auth)
GET    /api/sso/{name}/callback  OpenID Connect and GitHub: the provider redirects here after sign-in
POST   /api/sso/{name}/callback  SAML ACS (the IdP posts SAMLResponse here)
POST   /api/sso/providers/{name}/scim  turn SCIM on / new token → {"token","url"}, shown once (admin)
DELETE /api/sso/providers/{name}/scim  turn SCIM off (admin)
GET|POST /api/scim/{name}/v2/Users, GET|PUT|PATCH|DELETE …/Users/{id}, the same for
                                 …/Groups, GET …/ServiceProviderConfig, …/ResourceTypes: SCIM 2.0
                                 with the provider's SCIM token; see [SCIM](/guide/sign-in#scim-provisioning)
GET|PUT|DELETE /api/registries[/{host}]                  (admin), see [Private registries](/guide/registries)
GET    /api/edge                 edge nodes (health, Caddy allocation), image, https port and
                                 settings (credentials by name only) (admin); see
                                 [The Edge page](/guide/edge#the-edge-page)
GET    /api/edge/routes          {"routes":[{domain,path,strip_prefix,kind:app|redirect|status,app,service,…,conflict,
                                 headers (count set/removed),security_headers,cors (origins),
                                 redirects,rewrites,limits,cache,client_auth (mode),client_cas (count),geo}],"tcp":[{port,protocol:tcp|udp,app,
                                 service,target_port,allow_ips,running,count}]} (admin)
GET    /api/edge/certificates    ?refresh=true: each domain's certificate as served by a healthy
                                 edge node (status ok|expiring|expired|untrusted|mismatch|missing|
                                 pending, source acme|uploaded, certificate_id, fingerprint,
                                 issuer, not_after, acme_error); an uploaded one is judged by its
                                 expiry, and pending until the edge serves it; cached 2 min (admin)
GET    /api/certificates         every project's uploaded certificates (admin), as below
GET    /api/domains/expiry       registrations of every domain flotila serves (admin): {"warn_days",
                                 "domains":[{domain,names,projects,cluster,state:ok|unknown|
                                 not_found|error|pending,level:ok|warn|critical|unknown,days_left,
                                 registrar,expires,status,holds,nameservers,looked_up,error,
                                 checked}]}, see [Registration expiry](/guide/domains#registration-expiry)
POST   /api/domains/expiry/refresh  {"domain"?}: look the domains (or one) up over RDAP now (admin;
                                 names looked up in the last 5 minutes are skipped); answers the list
PUT    /api/domains/expiry/settings  {"warn_days":[30,14,7,1]} (admin): 1-6 days of 1-365 at which
                                 domain_expiring fires; [] = the defaults
GET    /api/projects/{p}/domains/expiry  the project's domains as above, its own names only (project
                                 admin)
POST   /api/projects/{p}/domains/expiry/refresh  {"domain"?}: as above, the project's domains
                                 (project admin)
GET    /api/edge/waf             ?domain=: what the WAF matched, from the end of each edge node's
                                 log: {"nodes","since","domains":[{domain,blocked,would_block,
                                 matched,top_rules:[{id,msg,count}]}],"recent":[{time,node,domain,
                                 uri,client,id,outcome:blocked|would_block|matched,score,
                                 rules:[{id,msg,severity,data}]}]} (newest 100; admin)
PUT    /api/edge/settings        {"acme_email","trusted_proxies","client_ip_headers","access_log":
                                 bool,"geo_db":"dbip" (DB-IP's free country database, kept
                                 current) or "geo_db_url","geo_db_sha256"} (admin; omitted = unchanged,
                                 "" = removed; the country database is downloaded and checked,
                                 then the edge job re-registered; GET /api/edge answers "geo":
                                 {geo,geo_db_url,geo_db_sha256,geo_db_month: DB-IP's file})
GET|PUT|DELETE /api/edge/dns  {"provider": cloudflare|route53|hetzner|digitalocean, "key_id"
                                 (Route 53), "token","names":[…],"ttl","enabled"} (admin);
                                 the credentials are checked with the provider (422) and never
                                 returned (token_set); GET adds status (nodes, records,
                                 checked, changed, error, kept); DELETE leaves the records,
                                 see [Edge DNS](/guide/edge#edge-dns)
POST   /api/edge/dns/sync        check the edge nodes and update the records now (admin)
GET|PUT /api/edge/pages         {"unknown_app":"<html>…"} (admin): the edge's page for hosts
                                 without an app ("" = the default); 422 for {$…}, {env.…},
                                 {file.…} or FLOTILA_PAGE; see [Edge](/guide/edge#maintenance-and-error-pages)
GET|PUT /api/crowdsec           {"enabled","community","enroll_key","allow"} (admin): CrowdSec at
                                 the edge; a PUT keeps what it omits; enroll_key is write-only
                                 ("-" removes it); allow: up to 20 addresses or CIDRs never
                                 blocked; GET adds your_address, edge_image(_ok), lapi, healthy, agents, edge_nodes,
                                 collections, decisions, scenarios (alerts of the last 24 h),
                                 see [CrowdSec](/guide/edge#crowdsec)
GET    /api/crowdsec/decisions   addresses blocked now (not the community blocklist) (admin)
POST   /api/crowdsec/decisions   {"value": IP or CIDR, "duration":"24h", "reason"} block by
                                 hand (admin); 422 for an address never blocked
DELETE /api/crowdsec/decisions/{id}  unblock: removes every decision on that
                                 decision's address (admin)
GET    /api/crowdsec/alerts?since=24h  what the scenarios reported (admin)
GET    /api/components           flotila's own jobs with health, image, instances, nodes,
                                 schedule, what needs them and an available update ("update":
                                 images running → in this release), "installer" (bootstrap.sh: the
                                 snapshot job in flotila-ops, not changed here: 409), "warning";
                                 the snapshot job also "encryption" ("age" or "none") and
                                 "recipient" (the age public key its snapshots are encrypted
                                 to) (admin), see [Components](/guide/components)
GET    /api/components/{key}     one of them
DELETE /api/components/{key}     stops and purges an optional one → 204
GET    /api/components/{key}/install  the job file's variables (defaults, current values with this
                                 release's images) and "updates" [{variable,from,to}]
POST   /api/components/{key}/plan     {"variables"} → Nomad's plan: type, changes, failed placements
PUT    /api/components/{key}     {"variables"}: install, change or update from the embedded job file
GET    /api/registry             the managed build registry (zot): domain, private "address" (set by
                                 bootstrap.sh/install.sh), push login user, S3 endpoint, region,
                                 bucket, whether keys are set, where builds push, "backup_bucket"
                                 (the images are in the backups' bucket), "backup_bucket_name" (the
                                 one it could use) or "backup_bucket_unavailable" (why none),
                                 "project_users" {enabled, reason, projects}, "survive" (it may start on another
                                 machine) and, while that is being switched, "move" {step registry
                                 or apps, left, error: what it waits for} (admin)
PUT    /api/registry             {"domain","endpoint","region","bucket","access_key","secret_key",
                                 "backup_bucket","survive"}: storage and domain (optional with an address); generates
                                 the push and read-only pull logins once (keys and passwords
                                 write-only). An installed registry is registered again with them.
                                 "backup_bucket": true takes the bucket and keys of the backup
                                 repository (422 when it has none; the storage fields are ignored).
                                 "survive" needs a bucket and a domain (422); omitted keeps it. 409
                                 while a build runs and the bucket changes
POST   /api/registry/test        same body → write and delete a test object in the bucket
GET    /api/registry/retention   build image retention: keep_images (0 = default_keep_images, 20),
                                 off, registry, last_run {last, apps, deleted, freed, total_deleted,
                                 error} (admin); see [Build images](/guide/builds#build-images)
PUT    /api/registry/retention   {"keep_images": 1-1000 or 0, "off": bool}
POST   /api/registry/retention/run  prune every app's repository now → the run (409 while another
                                 replica runs or without a build registry)
GET    /api/projects/{project}/registry  the project's logins in the managed build registry:
                                 enabled (per-project users on), reason when off, host,
                                 repositories (globs), push_user, pull_user, created, rotated,
                                 rotated_by; never passwords (every role in the project)
POST   /api/projects/{project}/registry/rotate  new passwords for both logins, copied to the
                                 project's apps at once (builds at their next start) → the same
                                 view; 409 while per-project users are off (project admin)
GET    /api/pools                node pools: name, nodes, ready, autoscaling_groups, databases (new
                                 databases go there), archs (the nodes' cpu.arch, for
                                 source.platforms) (every role)
PUT    /api/cluster/scheduler    {"algorithm":"binpack|spread"} (admin): fill one node after the other
                                 or spread new instances; 202, applied by the first node's agent
                                 within a minute, 409 with the command when it cannot; "scheduler" of
                                 GET /api/cluster has "algorithm", "can_switch", "pending" (asked for)
                                 and "failed" (the command, when it was not applied); event
                                 scheduler_changed; see [Fill or spread](/guide/cluster#fill-or-spread)
GET    /api/cluster/rebalance    the moves that would even out the nodes (admin): spread (Nomad spreads
                                 new instances; needed to start), nodes (now, after: % reserved of CPU
                                 or memory, the higher), moves (id, label, app, from, to, how:
                                 redeploy, stop, data), notes, run (the one under way or the last)
POST   /api/cluster/rebalance    {"moves":[ids]} as shown by GET: carry them out one by one; 202 with
                                 the run, 409 when the plan changed or one is running; event
                                 cluster_rebalanced; see [Rebalance](/guide/cluster#rebalance)
DELETE /api/cluster/rebalance    stop after the move under way
PUT    /api/cluster/database-pool  {"pool":"db"} (admin): the pool of new databases that name none
                                 ("default" turns it off; existing ones stay); 422 for a pool
                                 without a node; event database_pool_changed; see
                                 [A pool for databases](/guide/placement#a-pool-for-databases)
GET    /api/cluster/builds       {"pool","max_running","running","waiting","pool_ready"} (admin): where
                                 builds run, how many at once and what runs and waits now
PUT    /api/cluster/builds       {"pool"?:"builds","max_running"?:0-100} (admin; omitted keeps it): the
                                 node pool of builds ("default" resets it) and how many run at once
                                 (0: no limit); 422 for a pool without a node or autoscaling group;
                                 event build_settings_changed; see
                                 [A pool for builds](/guide/placement#a-pool-for-builds) and
                                 [Builds at once](/guide/builds#builds-at-once)
GET    /api/images/inspect       ?image=&project= an image's config read from its registry with the
                                 stored credentials (the cluster's architecture picked from an index):
                                 digest, platform(s), size, user, working_dir, exposed_ports, volumes,
                                 entrypoint, cmd, env_keys (names only), healthcheck, stop_signal,
                                 OCI labels, and "hints" {port, extra_ports, udp_ports, volumes, uid,
                                 runs_as_root, health_path, health_port, summary} for the app form;
                                 tags cached 5 min, digests 24 h; build registry images only for a
                                 deployer of the repository's project (deployer)
GET    /api/cluster              nodes (status, roles, pool, arch, load, versions, "devices":
                                 [{vendor,type,model,count,healthy,used}] such as GPUs), Raft servers
                                 and their health, quorum, failure tolerance,
                                 "scheduler":{"algorithm","memory_oversubscription","hint"}
                                 (admin); see [Cluster](/guide/cluster)
GET    /api/health/checks        platform health checks (admin; ?refresh=true, else cached 30 s):
                                 {"checked","status":"ok|warn|fail" (the worst),"counts",
                                 "checks":[{"id","category","title","status","finding","hint",
                                 "docs","items"}]}; see [Health checks](/guide/cluster#health-checks)
GET    /api/cluster/capacity     per node pool (admin; ?trend=false, ?refresh=true): {"pools":[{"pool",
                                 "nodes","cpu","cpu_reserved","memory_mb","memory_reserved_mb",
                                 "disk_mb","disk_reserved_mb","cpu_percent","memory_percent",
                                 "disk_percent","largest_free_node","autoscaling_groups","grows",
                                 "trend":[{"name":"cpu|memory","points"}],"full_in_days","full_of",
                                 "used_by":[{"kind":"app|database","id","instances",
                                 "requires"}]}],
                                 "low_percent"}; see [Capacity](/guide/cluster#capacity)
GET    /api/cluster/metrics?range=1h  as the app history: node_cpu, node_memory,
                                 node_disk (percent, a series per node), edge_requests,
                                 edge_traffic (admin)
GET    /metrics                  the replica's Prometheus metrics (text format), no sign-in:
                                 Authorization: Bearer <scrape token> (FLOTILA_METRICS_TOKEN, or
                                 the one generated in flotila/metrics-token); 401 without it; see
                                 [Cluster](/guide/cluster#control-plane-metrics)
GET    /api/cluster/control-plane  this replica's own numbers (admin): replica, version, started,
                                 schema_version, stored_schema_version, read_only(_reason),
                                 requests, errors_5xx, errors_4xx, request_rate and error_rate
                                 (per second, last minute), in_flight, warnings, errors_logged,
                                 events, webhook_deliveries, metrics_token (env|stored|none),
                                 last_scrape, routes (the 10 busiest: pattern, requests, errors,
                                 avg_ms), loops [{name, runs, errors, last_duration_s, last_run,
                                 running, lease, lease_held}]; see [Cluster](/guide/cluster#control-plane-metrics)
POST   /api/cluster/join         {"pool","edge"} → {"command","expires","legacy_token"}: join a client node (admin); the command's join and introduction tokens expire at "expires", legacy_token: its join token never expires (first node before bootstrap.sh v0.28.0)
POST   /api/cluster/nodes/{id}/drain   {"deadline_seconds": 600} (0: now) (admin)
DELETE /api/cluster/nodes/{id}/drain   cancel the drain, eligible again (admin)
PUT    /api/cluster/nodes/{id}/eligibility  {"eligible": false} (admin)
DELETE /api/cluster/nodes/{id}   remove a node that is down (admin); one whose "machine" flotila or an autoscaling group ("group") made also when
                                 drained, and the machine is deleted (409 while volumes are on it; ?force=true)
GET    /api/cluster/clouds/{name}  what a cloud account has for a new node: provider, network, locations,
                                 location (suggested), types [{name, cores, memory_gb, disk_gb, prices}], ssh_keys (admin)
POST   /api/cluster/nodes        {"cloud","location","type","pool","edge"} → the machine {"name", ...}: make a client
                                 node in a cloud account (admin); until it joins it is in "machines" of GET /api/cluster
DELETE /api/cluster/machines/{name}  give up on one that never joined and delete its server (admin)
GET    /api/cluster/nodes/{id}/meta  the node's meta: node_id, node, meta (merged), entries
                                 [{key, value, source (config|api), overrides (the config's
                                 value an API value replaces), removed (a config key hidden
                                 through the API), reserved (flotila_*, connect.*)}] (admin)
PATCH  /api/cluster/nodes/{id}/meta  {"set": {"zone": "a"}, "unset": ["rack"], "confirm": false}:
                                 change the node's dynamic meta (set keys: letters, digits, _,
                                 up to 64; values up to 512); 409 for reserved keys without
                                 confirm or a node that is not ready; node_meta_changed event;
                                 answers like GET (admin)
POST   /api/cluster/nodes/{id}/maintenance  {"start": RFC 3339 (default now), "duration": "2h"
                                 (1m-168h), "reason", "deadline_seconds": 600, "force": false}:
                                 schedule a maintenance window, 201; 409 when it overlaps an
                                 open window of the node or no other eligible node in its pool
                                 would take its work (unless force) (admin); "announce": true
                                 also shows an [announcement](/guide/ui#announcements) until the
                                 window ends
GET    /api/cluster/maintenance[?node=ID|NAME]  windows by start: id, node_id, node_name, reason,
                                 start, end, deadline_seconds, force, by, status (scheduled,
                                 active, ended, cancelled, failed), started, ended, ended_by,
                                 applied, waiting, error; finished ones kept 30 days (admin)
POST   /api/cluster/maintenance/{id}/end   end an active window now: the drain is lifted,
                                 the node eligible again (admin)
DELETE /api/cluster/maintenance/{id}   cancel a scheduled window (200, the record) or remove
                                 a finished one (204); 409 for an active one (admin)
GET    /api/cluster/upgrade      the last rolling upgrade with its steps, the latest Nomad,
                                 Consul and flotila releases, this build's version (admin)
POST   /api/cluster/upgrade      {"kind":"hashicorp","nomad":"2.1.2","consul":"2.1.2"} or
                                 {"kind":"flotila","version":"0.5.0"}: node by node through
                                 the node agents → 202 (admin); see [Cluster](/guide/cluster#upgrades);
                                 "announce": true shows an announcement while it runs
POST   /api/cluster/upgrade/cancel   stop after the node being upgraded (admin)
POST   /api/cluster/upgrade/resume   retry the node that failed and go on (admin)
GET    /api/cluster/network-isolation   mode (off, audit, enforce), trusted_jobs, rules (the
                                 published document: mode, hash, generated, endpoints, groups,
                                 size, error), projects (the dry run from the catalog whatever
                                 the mode: allocations, endpoints, nodes, blocked packets the
                                 agents counted, cross_links that would be cut), unknown_jobs,
                                 nodes (agent, state, in_sync, containers, unknown, blocked by
                                 project, problem), warnings (admin); see
                                 [Network isolation](/guide/network-isolation)
PUT    /api/cluster/network-isolation   {"mode":"audit","trusted_jobs":["monitoring/prom*"]}: an
                                 omitted field stays; network_isolation_changed event;
                                 answers like GET (admin)
GET    /api/shared-storage       configured, servers, user, endpoint, region, bucket (never the
                                 passwords and keys), ca_expires, status (ok, warn, fail),
                                 problems, primary, members (the database servers with role,
                                 state, lag), nodes (sign_in, ready), volumes (state, the node
                                 that holds it, the node that waits, app, service, volume,
                                 bytes, unused: no app has it); with managed also hosts,
                                 backup (without keys) and installed (each server flotila
                                 installs: state, role, versions, last_backup, backup_error,
                                 disk, load, updates, updates_security, reboot); database_ms and s3_ms (how long a commit and a
                                 request to the bucket take); copy (of the files to the second bucket: running,
                                 last_run, last_ok, restore) (admin); see [Shared storage](/guide/shared-storage)
GET    /api/shared-storage/metrics   ?range=1h|6h|24h|7d|15d: charts of its response times, the
                                 volumes' size, the standby's lag and the database servers' CPU,
                                 memory and disk, in the format of the metrics history (admin)
PUT    /api/shared-storage       {"servers":["10.0.0.31","10.0.0.32"],"user","password","ca":"<PEM>",
                                 "endpoint","region","bucket","access_key","secret_key"}: signs in
                                 and writes a test object before saving (422); omitted secrets and
                                 CA are kept; 409 for another bucket while there are volumes
                                 (other keys of it reach them within a minute). {"managed":true,"endpoint","bucket",…,"backup":
                                 {"endpoint","region","bucket","path","access_key","secret_key",
                                 "files":true}} (files: copy the volumes' files there too;
                                 "backup":{"repository":true}: into the cluster's backup
                                 repository's bucket with its keys, followed when they change;
                                 GET's repository {endpoint,bucket} or {reason} it cannot):
                                 flotila installs the database servers and makes the CA and the
                                 passwords itself; "replace":true: a lost one it made in a
                                 cloud account is replaced (GET's replaced: name, new, machine,
                                 at, status, error) (admin)
POST   /api/shared-storage/servers   {"address":"10.0.0.31"} → {name, address, command, expires}:
                                 a database server; run the command on it as root within a
                                 day. The same address again: a new command.
                                 {"cloud","location","type"}: flotila creates the machine in
                                 the cloud account and it installs itself → {name, address,
                                 machine}; answers when it has its private address, up to two
                                 minutes (admin)
GET    /api/shared-storage/clouds/{name}   what the cloud account has for one: network,
                                 locations, types with prices, SSH keys; 422 when the
                                 cluster is not in one of its networks (admin)
DELETE /api/shared-storage/servers/{name}   its database stops, its data stays (a machine
                                 flotila created whose database never started is deleted);
                                 409 while no other server is known to have all the data
                                 (?force=true) (admin)
POST   /api/shared-storage/servers/{name}/primary   the standby becomes the primary → 204 once it
                                 is; 409 while it does not have every change (admin)
POST   /api/shared-storage/update   installs the updates of the database servers' packages, one
                                 server at a time, the primary last → 202; `update` of GET
                                 (status, now, done, error) says how far it is; 409 with one
                                 server or one that does not follow the primary (admin)
POST   /api/shared-storage/backup   back the metadata up now → 202 (admin)
POST   /api/shared-storage/restore  {"time":""}: the metadata from its backup, "" the latest state
                                 or a moment (RFC 3339) → 202; apps with shared volumes
                                 restart; 409 without a backup (admin)
POST   /api/shared-storage/copy     copy the files to the second bucket now → 202 (admin)
POST   /api/shared-storage/copy/restore   bring files missing in the bucket back from the copy
                                 → 202; 409 without a finished copy or volumes (admin)
DELETE /api/shared-storage       409 while there are volumes, or while it is not known whether
                                 there are (?force=true removes it then); the servers and the
                                 bucket stay (admin)
POST   /api/shared-storage/volumes/{name}/detach   take a volume from the node that holds it
                                 although Nomad calls the node ready → 204; its instance there
                                 gets I/O errors; ?node=ID: only from that one, when several
                                 hold it (holders in GET) (admin)
DELETE /api/shared-storage/volumes/{name}   a volume no app has (409 otherwise) → 204; its
                                 files are deleted from the bucket an hour later (admin)
GET    /api/github/apps[/{name}] GitHub App connections with installations and the apps
                                 using them (deployer); see [GitHub](/guide/github)
POST   /api/github/apps          {"name","org"} (admin) → {"post_url","manifest"}: post the
                                 manifest there as a form; GitHub returns to
                                 GET /api/github/apps/{name}/created (one-time state)
DELETE /api/github/apps/{name}   (admin); 409 while apps use it
GET    /api/github/apps/{name}/repos     repositories of every installation (deployer)
GET    /api/github/apps/{name}/branches?repo=owner/name                  (deployer)
GET    /api/git/connections[/{name}] GitLab and Gitea/Forgejo connections with the apps using
                                 them and the webhook URL (deployer); a single one also
                                 checks the token ("error"); see [GitLab and Gitea](/guide/gitlab)
PUT    /api/git/connections/{name}  {"kind":"gitlab|gitea","url","token"} (admin); the token
                                 is checked; omitted, the stored one stays
DELETE /api/git/connections/{name}  (admin); 409 while apps use it
GET    /api/git/connections/{name}/repos[?search=]      repositories the token reads (deployer)
GET    /api/git/connections/{name}/branches?repo=owner/name             (deployer)
GET    /api/users                                         (admin)
PUT    /api/users/{name}         {"role","password","projects","bindings":[{"project","role"}]};
                                 no password = tokens only (CI); omitted fields keep
GET    /api/teams                teams with members and bindings (admin)
PUT    /api/teams/{team}         {"description","members","bindings"} (admin)
DELETE /api/teams/{team}         (admin)
DELETE /api/users/{name}         also revokes their tokens
GET|POST|PATCH|DELETE /api/users/{name}/tokens[/{id}]     (admin)
GET    /api/invites              pending and expired invites [{"id","role","projects","bindings",
                                 "teams","email","require_2fa","by","created","expires","expired"}]
                                 (admin)
POST   /api/invites              {"role","projects","bindings","teams","email","expires_in":"7d",
                                 "require_2fa"} → {"invite","token","url","emailed"}: the link,
                                 shown once; emailed: the channel it was mailed through ("" =
                                 none); never above the caller's own roles (admin). "first": true (what
                                 bootstrap.sh prints): the cluster's first admin account; replaces
                                 the link before, 409 and worthless once anyone has an account
DELETE /api/invites/{id}         revoke an invite (admin)
GET    /api/invites/{token}      what the invite gives (no auth): {"role","projects","bindings",
                                 "teams","email","by","first","expires","require_2fa","password_min_length","sso":[…],
                                 "totp":{"secret","url","setup"}} (totp with require_2fa);
                                 404 when used, revoked, expired or unknown
POST   /api/invites/{token}/accept  {"username","password","totp_setup","totp_code"} (no auth)
                                 → {"me","recovery_codes"}: the account is made and signed in;
                                 409 when the username is taken
GET    /api/sso/{name}/login?invite=<token>[&username=]  accept with single sign-on
GET    /invite/{token}           the link: redirects to the UI's invite page
GET    /api/tokens/settings      {"max_days"}: the cluster's maximum token lifetime (0: none)
PUT    /api/tokens/settings      {"max_days"} 0-3650; applies to new tokens only (admin)
GET    /api/tokens/unused        ?days=30: every user's tokens idle that long (from creation
                                 when never used) [{"user","id","name","created","last_used",
                                 "expires_at","idle_days","expired"}] (admin)
GET    /api/tokens/{id}/usage    one of the caller's tokens (admin: anyone's) → {"user","token",
                                 "usage":{"granted_scopes","used_scopes","used_count","granted_count","granted_projects",
                                 "used_projects","first","last","history_days","scopes":{scope:
                                 {"first","last"}},"projects","elsewhere","suggested_scopes",
                                 "suggested_projects","note"}}; suggestions only after 14 days of
                                 history for a token at least 14 days old ([right-sizing](/guide/sign-in#right-sizing-token-scopes))
GET    /api/dormancy/policy      the [dormancy policy](/guide/sign-in#dormant-accounts-and-unused-tokens)
                                 {"users_days","tokens_days","warn_days","include_managed",
                                 "exempt_users","exempt_tokens","checked","actions":[{"time",
                                 "kind","user","token","token_name","idle_days"}]} (admin)
PUT    /api/dormancy/policy      {"users_days","tokens_days"} 0 (off) or 7-3650, "warn_days" 1-90
                                 (below both), "include_managed", "exempt_users": [names],
                                 "exempt_tokens": [token IDs] (admin)
GET    /api/dormancy/preview     ?users_days=&tokens_days=&warn_days=&include_managed= (the
                                 stored policy with these changed) → {"policy","items":[{"kind",
                                 "user","role","token","token_name","last_active","idle_days",
                                 "status": warn|warned|act|kept,"warned","due","reason"}]} (admin)
```

```
GET    /api/openapi.json         this API's [OpenAPI 3.1 description](#openapi) (viewer);
                                 ?download=1 as an attachment
GET    /api/system               build version, data schema (known/stored), read-only reason,
                                 migration history, backups (admin), "memory_oversubscription"
                                 (Nomad honours memory_max_mb; absent: unknown),
                                 "backup_repository" (the primary backup repository is set),
                                 "delete_impact": true (deletes answer ?dry_run=true), "features":
                                 {"logs","traces","autoscaling","approvals","access","builds",
                                 "rollouts","watches","oncall","incidents"}:
                                 which optional parts are set up (central logs / tracing running;
                                 a cloud account or autoscaling group, admins only; a protected
                                 environment / an access policy in a project the caller sees; a
                                 build registry to push to; a rollout / an image watch the caller
                                 may see; an on-call schedule or escalation policy / an incident
                                 in a project the caller sees;
                                 true when it cannot be read; cached 15 s); the UI hides the
                                 pages of the others from its sidebar; "cli" {"min","recommended"}:
                                 the CLI release `flotila upgrade` installs (this release) and the
                                 oldest without a notice (its minor, patch 0); absent on a build
                                 that is not a release
POST   /api/system/restore       {"backup"}: restore a pre-migration backup (admin)
GET    /api/system/whats-new     the embedded changelog: {"version" (this replica's),"seen" (the
                                 caller's seen_version),"since","show","releases":[{"version",
                                 "date","intro","sections":[{"title","body" (Markdown)}]}]};
                                 ?since=X.Y.Z: the releases after it up to this one (the newest
                                 20; "older": how many more, "older_breaking": their Breaking /
                                 action needed sections; 400 when not a version); without it those after the
                                 caller's seen_version, "show" true when there are any (a
                                 caller who never saw one gets this release, show false)
GET    /api/system/update        the daily update check: {"enabled","configured" (false in dev
                                 mode or FLOTILA_UPDATE_CHECK_URL=off),"version","checked","ok",
                                 "error" (admins),"available","latest","releases":[{"version",
                                 "name","url","published","breaking"}] (newer than this
                                 replica's, newest first),"by","releases_url"}
PUT    /api/system/update        {"enabled"}: turn the update check off or on (admin)
POST   /api/system/update/check  check now (admin) → the same view; 409 while off or another
                                 replica checks
GET    /api/system/rerender      platform jobs re-rendered after an upgrade (admin): {"version",
                                 "done", "last_run": {"version","last","by","jobs","current",
                                 "updated":[job],"skipped":[job],"failed":["job: error"],"error"}}
POST   /api/system/rerender      re-render every backup, drill and WAL job now: re-registers those
                                 this version renders otherwise (spec hash in meta flotila.spec);
                                 → the same view (409 while another replica runs it)
GET    /api/job-drift            jobs flotila renders changed outside flotila (admin):
                                 {"tracked", "drifted":[{"id","namespace","job","kind" (app, cron,
                                 db, platform),"owner","project","drift":{"seen","hash","version",
                                 "index","submitted","token" (Nomad token accessor),"base" (the
                                 version compared with),"changes":[{"path","type","old","new"}]},
                                 "known":[{"hash","index","version","at","by"}]}]}
POST   /api/job-drift/{id}/restore  register flotila's version of the job again through the save
                                 path (admin); 404 when it has not drifted; job_drift_restored
POST   /api/job-drift/{id}/accept   keep the changed version as known (admin, recent sign-in);
                                 job_drift_accepted
GET    /api/projects             with environments and app/database counts; "branch_previews":
                                 {"<env>":{"branch","repo","created"}} for branch previews;
                                 "etag" per project (for If-Match); "archived" on an archived
                                 project; ?archived=true lists only those, false the others
GET    /api/projects/{project}   one project as in the list, with its ETag header and "etag"
PUT    /api/projects/{project}   If-Match: 412 when the project changed since its GET;
                                 {"description","environments":[…],"quota":{"cpu","memory_mb",
                                 "apps","addons","volumes","volume_gb","gpus"}} (admin); only empty
                                 environments can be removed; omitted quota is kept, {} removes it
                                 "previews":{"from","domain" (empty: names under the apps
                                 domain),"max","sleep_after","data":[{"addon",
                                 "mode":"empty"|"backup"|"seed","max_age","app","command"} or
                                 {"app","mode":"volumes","max_age","skip_services"}],
                                 "branches":["feature/*",…],"max_branches"}: see
                                 [Pull request previews](/guide/previews); branches: pushes to
                                 matching branches get br-<slug> (max_branches, default 5)
                                 "protected":[{"environment","approvers","required"}]: deploy
                                 approvals, required 1-3 approvals from distinct users (default 1)
                                 (an admin of the project; omitted keeps them, [] removes them),
                                 see [Deploy approvals](/guide/approvals)
                                 "freezes":[{"environments","cron","duration","time_zone","from",
                                 "until","reason"}]: deploy freeze windows (an admin of the
                                 project; omitted keeps them, [] removes them); the list shows
                                 "frozen" and "next_freeze" per environment, see
                                 [Deploy freezes](/guide/freezes)
                                 "signatures":{"require","environments","keys":[{"name",
                                 "public_key"}],"identities":[{"issuer","subject"}],
                                 "sign_builds","require_provenance"}: the image signature policy (an
                                 admin of the project; omitted keeps it, {} removes it); the
                                 project's own key shows as "public_key", see
                                 [Image signatures](/guide/signatures)
                                 "policies":[{"name","environments","mode","registries",
                                 "no_latest","digest","min_instances","verify","max_cpu",
                                 "max_memory_mb","max_memory_max_mb","backups","licenses":{"allow",
                                 "deny","missing"},"sizes":[preset names]}]: guardrail policies (an admin of
                                 the project; omitted keeps them, [] removes them), see
                                 [Policies](/guide/policies)
                                 "access":{"max_hours","approvers","break_glass"}: just-in-time
                                 access requests (an admin of the project; omitted keeps it,
                                 {} removes it), see [Just-in-time access](/guide/access)
                                 "budget":{"monthly","environments":{env:amount},"basis":
                                 "reserved"|"running","thresholds":[80,100]}: monthly cost
                                 budget (an admin of the project; omitted keeps it, {} removes
                                 it), see [Budgets](/guide/costs#budgets)
                                 "terminal":{"require_recording":true}: refuse terminals that
                                 cannot be recorded (an admin of the project; omitted keeps it,
                                 {} removes it), see [Terminal recording](/guide/terminal-recording)
                                 "secrets":{"max_age_days":1-3650,"patterns":["*_KEY",...]}:
                                 stale secret reminders (an admin of the project; omitted keeps
                                 it, {} removes it), see [Stale secrets](/guide/env#stale-secrets);
                                 "secrets":{"auto_rotate":[{"patterns"?,"every_days":1-365,
                                 "environments"?,"format"?}]}: scheduled rotation (max_age_days
                                 may then be 0), see [Scheduled rotation](/guide/env#scheduled-rotation)
                                 "pipeline":{"stages":[{"environment":"staging","soak":"2h",
                                 "allow_alerts":false,"max_burn_rate":2},{"environment":
                                 "production"}],"apps":[names],"paused":false}: the release
                                 pipeline (an admin of the project; omitted keeps it, {} removes
                                 it), see [Release pipelines](/guide/promote#release-pipelines)
                                 "trash_days":0-90: how long deleted apps and databases stay
                                 in the trash (default 7, 0: deletes are final; an admin of the
                                 project; omitted keeps it), see [Trash](/guide/trash)
                                 "logs":{"exclude":[…]}: log exclusion filters (an admin of the
                                 project; omitted keeps them, {} removes them), see [Exclusion
                                 filters](/guide/logs#exclusion-filters)
                                 "idle_days":0-90: the idle app window (default 14, 0: no
                                 app_idle events or digest section; an admin of the project;
                                 omitted keeps it), see [Idle apps](/guide/costs#idle-apps)
                                 "costs":{"anomalies":{"enabled":true,"min_daily":1}}: cost
                                 anomaly detection (an admin of the project; omitted keeps it,
                                 {} removes it), see [Cost anomalies](/guide/costs#cost-anomalies)
                                 "builds":{"pool":"team-builds"}: the node pool of the project's
                                 builds (an admin of the project; omitted keeps it, {} removes
                                 it), see [A pool for builds](/guide/placement#a-pool-for-builds)
                                 "backups":{"max_pinned":10}: pinned snapshots per database or
                                 app and repository, 1-100 (an admin of the project; omitted
                                 keeps it, {} removes it: 10), see [Pinned
                                 backups](/guide/database-backups#pinned-backups)
                                 "digest":{"frequency":"weekly|daily","day":"monday","hour":9,
                                 "time_zone":"Europe/Bratislava","channels":["ops"],
                                 "cost_report":true}: the project's summary, and with
                                 cost_report each final monthly cost report on the 1st (an
                                 admin of the project; channels must exist, take the project,
                                 not PagerDuty; omitted keeps it, {} removes it), see
                                 [Digests](/guide/notifications#digests)
GET    /api/policies             {"policies":[…]}: the global policies, for every project
                                 (or the "projects" a policy names; "!name" leaves one out)
PUT    /api/policies             {"policies":[…]}: replace them (admin); rules include
                                 "node_pools": ["default","{project}","gpu-*"], see
                                 [node pools](/guide/policies#node-pools), and "container":
                                 {"non_root","read_only","no_new_privileges","cap_drop_all"},
                                 see [container hardening](/guide/policies#container-hardening)
GET    /api/projects/{project}/policies/violations  {"policies":n,"findings":[{"kind":"app"|
                                 "addon","id","environment","deny":[…],"warn":[…]}]}: what
                                 breaks the policies now (refused or warned on its next save;
                                 license rules: on its next image; non_root reads the images)
POST   /api/projects/{project}/signatures/verify  {"image"} → {"verified","digest","key"} or
                                 {"verified":false,"error"}: what a deploy would find
POST   /api/projects/{project}/signatures/verify  {"image"} → {"verified","digest","key"} (or
                                 "identity","issuer" when keyless; "provenance" {key, repository,
                                 commit, build, builder_id} with require_provenance) or
                                 {"verified":false,"error"}: what a deploy would find
GET    /api/signatures/trust-root  Sigstore's trust root in use for keyless signatures:
                                 {"source":tuf|stored|embedded,"fetched","root_version","error",
                                 "certificate_authorities","logs"}; ?refresh=true (admin) updates
                                 it from the TUF repository now
GET    /api/projects/{project}/usage  reserved CPU, memory, apps, databases, volumes against
                                 the quota, per environment, and running CPU/memory from
                                 the metrics ("running" or "running_error"), the measured
                                 volume sizes (reserved.volume_bytes, volumes_sized) and
                                 "volumes" (largest first); quota.volume_gb is checked against
                                 reserved.volume_bytes (a volume not measured yet counts 0), see
                                 [Quotas](/guide/concepts#quotas-and-usage)
GET    /api/usage?project=&environment=  live usage (viewer; projects the caller sees,
                                 a project not seen 404): {"at","rows":[{kind:app|addon,id,
                                 project,environment,name,service (apps),addon_kind (add-ons),status,
                                 running,desired,unhealthy,cpu,cpu_reserved (MHz),memory_mb,
                                 memory_reserved_mb,memory_max_mb,restarts}],"metrics_error"};
                                 one row per app service and per database, used = summed over
                                 the running instances from the metrics (cpu/memory_mb absent
                                 without them), restarts of the current instances,
                                 status "degraded" or "down" with too few running and
                                 healthy, "updating"
                                 while a deploy starts them; `flotila top`
GET    /api/projects/{project}/map?environment=&range=1h  the service map: {"nodes":[{id,
                                 kind:edge|app|addon|external,name,status,services,detail}],
                                 "edges":[{from,to,kind:route|link|reference|trace,labels,service,
                                 per_minute,error_pct}],"traces":"on"|"off"|"error"}; range
                                 15m-24h for traced calls; see [Service map](/guide/service-map)
GET    /api/projects/{project}/costs?environment=  monthly cost estimate at the cluster's prices:
                                 {"pricing","total","environments":{env:{reserved,cost,running,
                                 running_cost}},"items":[{id,kind:app|addon,environment,
                                 instances,reserved,cost:{cpu,memory,volumes,total},running,
                                 running_cost}],"savings":{range,cpu,memory_mb,cost}} (costs
                                 absent without prices); see [Cost estimates](/guide/costs)
GET    /api/costs/reports?project=  monthly cost reports where the caller is an admin of
                                 the project: {"current":"YYYY-MM","projects":[{"project",
                                 "months":["YYYY-MM",…]}]} (newest first, 24 months kept)
GET    /api/projects/{project}/cost-reports/{month}?format=json|csv  one month (admin of the
                                 project): {"project","month","status":final|partial,"from",
                                 "to","hours","month_hours","samples","used_samples","currency",
                                 "pricing","pricing_changed","budget_basis","items":[{id,kind,
                                 environment,instances,cpu,memory_mb,volumes,reserved:{cpu,
                                 memory,volumes,total},used,used_cpu,used_memory_mb}],
                                 "environments":{env:{reserved,used,monthly,budget,forecast,
                                 actual,percent}},"total":{…},"notes":[…]}; csv: a row per app
                                 and database, environment and the project; see
                                 [Monthly reports](/guide/costs#monthly-reports)
POST   /api/projects/{project}/cost-reports?format=json|csv  the running month so far with a
                                 sample taken now, not stored (admin of the project; 422
                                 without prices)
GET    /api/projects/{project}/cost-anomalies  the project's and each app's and database's
                                 last 24 h against the median of the 14 days before:
                                 {"enabled","min_daily","factor":1.5,"baseline_days":14,
                                 "min_days":7,"currency","report":{"at","days","ready","daily",
                                 "baseline","series":[15 daily costs or null],"anomalies":[{id,
                                 kind:project|app|addon,environment,daily,baseline,factor,
                                 cause:new|instances|resources,detail}]}}; see [Cost
                                 anomalies](/guide/costs#cost-anomalies)
GET    /api/projects/{project}/traffic?range=24h  requests through the edge per app:
                                 {"range","available","reason","apps":[{"app","requests",
                                 "status_5xx","p95_ms","bytes"}]}
GET    /api/projects/{project}/dora?days=30  DORA metrics over 7, 30 or 90 days: {"total",
                                 "previous" (the window before),"environments":{env:…},
                                 "weeks":[…]}, each with deploys, deploys_per_day, failures,
                                 rollbacks, change_failure_rate, lead_time_median_s,
                                 time_to_restore_mean_s, ratings; see
                                 [Delivery metrics](/guide/dora)
GET    /api/projects/{project}/stale-secrets[?all=true]  env keys of the project's apps and
                                 env groups older than its secrets policy (all: every secret key
                                 with its age): {"project","configured","max_age_days","patterns",
                                 "stale" (count),"apps":[{"id","environment","name","keys":[{"key",
                                 "changed","age_days","estimated","secret","stale"}]}],"groups":
                                 [{"environment","name","keys"}]}; never values; see
                                 [Stale secrets](/guide/env#stale-secrets); with all=true each key
                                 a rotation rule covers also has "auto_rotate","next_rotation",
                                 "rotate_skip","rotate_status"
GET    /api/projects/{project}/secret-rotations  what the project's secrets.auto_rotate rules
                                 rotate and when: {"project","rules","checked","counts":{due,
                                 scheduled,skipped,pending_approval,held,failed},"items":[{"app",
                                 "environment","name","key","rule","every_days","format","changed",
                                 "estimated","next","due","skip" (why it cannot rotate),"last",
                                 "status" (rotated|pending_approval|held|failed),"reason",
                                 "approval"}]}; never values; see
                                 [Scheduled rotation](/guide/env#scheduled-rotation)
GET    /api/projects/{project}/idle[?days=1-90]  apps unused over the project's idle_days
                                 (default 14): {"project","days","from","notify","traffic"
                                 and "metrics":{available,reason,covered_days},"currency",
                                 "apps":[{"id","environment","name","status" (idle|unknown|
                                 paused|active),"signals":{traffic,deploys,cpu: {state (idle|
                                 active|unknown|none),detail}},"reasons","domains","requests",
                                 "bots","last_deploy","cpu_p95_mhz","instances","monthly_cost",
                                 "suggestions" (sleep_after|pause|delete),"idle_since"}],"idle",
                                 "unknown","idle_cost","errors"}; idle first, costliest first;
                                 see [Idle apps](/guide/costs#idle-apps)
GET    /api/projects/{project}/dashboards  the project's dashboards (viewer): {"dashboards":
                                 [{id,title,description,range,panels (count),version,updated,
                                 by}],"max" (20),"max_panels" (50)}; see
                                 [Dashboards](/guide/ui#dashboards)
GET    /api/projects/{project}/dashboards/{id}  one dashboard (viewer): {id,title,description,
                                 range (1h|6h|24h|7d|15d),panels:[{id,kind,title,x,y,w,h,
                                 environment,app,database,service,chart,check,search,log:{level,
                                 q}}],project,version,updated,by,"problems":{panel id: why}};
                                 a panel naming what is no longer in the project is listed in
                                 problems and loads no data
PUT    /api/projects/{project}/dashboards/{id}  {title,description,range,panels,version}
                                 (deployer): creates (201) or replaces (200) it; version is the
                                 one read (0: create only), another one answers 409, left out
                                 the save replaces what is stored; kinds app_metric
                                 (environment, app, chart cpu|memory|instances|restarts|
                                 requests|errors|latency|traffic_out|traffic_in, service),
                                 addon_metric (environment, addon, chart cpu|memory|restarts),
                                 custom_metric (environment, app, chart: a saved chart's ID),
                                 node_metric (chart node_cpu|node_memory|node_disk|
                                 edge_requests|edge_traffic; added or changed by admins only,
                                 403), check (check: the name of a check of the project), slo
                                 (environment, app, service), log_count (search: a shared
                                 saved search of the project, or environment, app, service and
                                 log {level, q}), usage (environment); names checked in the
                                 project (422), at most 20 dashboards, 50 panels, 64 KiB
                                 (413), places on a 12-column grid (w 2-12, h 2-12)
DELETE /api/projects/{project}/dashboards/{id}  (deployer) removes it
GET    /api/projects/{project}/dashboards/{id}/panels/{panel}?range=  one panel's data
                                 (viewer): {kind,range,start,end,step,"chart" (metric kinds and
                                 log_count, as in the metrics history),"total" (log_count),
                                 "check" (as GET /api/checks/{id}),"slo" (as one service of GET
                                 /api/apps/{id}/slo),"usage" (as GET /api/usage)}; range
                                 defaults to the dashboard's; 404 when what the panel names is
                                 gone, 403 node metrics for non-admins and log counts for tokens
                                 without the logs scope, 503 without Prometheus or central logs
GET    /api/projects/{project}/digest[?period=day|week]  the digest of the period ending now
                                 (default: the digest's own): {"title","text","html","report":
                                 {deploys,builds,alerts,incidents,uptime,slos,cost,
                                 vulnerabilities,expiring,approvals_waiting,stale_secrets,idle_apps,errors},"digest",
                                 "last_sent","last_error"}
POST   /api/projects/{project}/digest/send  send it now to the digest's channels (admin of the
                                 project): {"sent","errors"}; 422 without a digest
                                 running_cost}],"savings":{range,cpu,memory_mb,cost},"budget":
                                 {currency,basis,thresholds,project:{budget,forecast,percent,
                                 reached},environments:{env:{…}}}} (costs absent without prices,
                                 budget only with a budget); see [Cost estimates](/guide/costs)
GET    /api/projects/{project}/rightsizing?range=7d  every service's reserved CPU/memory
                                 against its usage over 7d or 14d, suggestions, the saving,
                                 the quota; see [Right-sizing](/guide/rightsizing)
DELETE /api/projects/{project}   only when empty (admin); If-Match like PUT
GET    /api/projects/{project}/archive  → {"project","archived":{"at","by","reason","keep_backups",
                                 "apps","cron","addons":[{"id","status","since","error"}],
                                 "errors"}|null,"unarchived","preview"}: the archive in force, or
                                 (not archived) what an archive stops: "preview":{"apps":[{"id",
                                 "environment","paused","instances","cron"}],"addons":[{"id",
                                 "environment","kind","backups"}],"previews","pipeline","gitops",
                                 "env_schedules","digest","cron_suspended","blocked"}
POST   /api/projects/{project}/archive  {"reason","keep_backups"} (admin, re-auth) → 202: pauses
                                 every app (cron suspended), stops the databases after a final
                                 backup (volumes and backups stay; keep_backups keeps those with
                                 scheduled backups running), the project read-only: writes 423
                                 {"code":"archived"} except unarchive and admins' deletes; 409
                                 archived already or a database being restored/upgraded; see
                                 [Archiving a project](/guide/pausing#archiving-a-project)
POST   /api/projects/{project}/unarchive  (admin, re-auth): databases start first, then the apps
                                 the archive paused with their counts → {"project","unarchived":
                                 {"at","by","archived_at","archived_by","errors"}}; 409 not archived
POST   /api/projects/{project}/environments  {"name":"staging","from":"production"} copy (admin);
                                 "ttl":"8h" (10m-30d) makes it ephemeral, removed when it runs out,
                                 "data":"previews" or [{"addon","mode",…}] fills its databases like
                                 previews; → {"created":[{"kind","id","error","dropped","domains"}],
                                 "ephemeral":{"expires",…},"data"}; a web service with a domain gets
                                 its own name under the apps domain, when the cluster has one;
                                 "dropped": an app's settings left out with its domains; see
                                 [ephemeral environments](/guide/concepts#ephemeral-environments)
PATCH  /api/projects/{project}/environments/{env}  {"ttl":"1d"}: expires that long from now
                                 (also for an existing environment); {"ttl":""} keeps it (admin)
DELETE /api/projects/{project}/environments/{env}  delete it with its apps and databases
                                 (admin); ?purge_data=true also their volumes
GET    /api/projects/{project}/env-schedules  the project's environment schedules →
                                 {"schedules":[{"project","environment","schedule","by","updated",
                                 "current","next" ({"action","cron","since"}),"state":{"action",
                                 "cron","since","applied","override","by","changed","errors"},
                                 "history","protected","apps","paused","paused_by_hand"}]}
GET    /api/projects/{project}/environments/{env}/schedule  one of them; 404 without one
PUT    /api/projects/{project}/environments/{env}/schedule  {"pause":["0 20 * * 1-5"],
                                 "resume":["0 7 * * 1-5"],"time_zone","exclude":["app"],
                                 "suspend_cron"} (admin): pause and resume the environment's apps
                                 on cron; 422 for a protected environment; see
                                 [Environment schedules](/guide/pausing#environment-schedules)
DELETE /api/projects/{project}/environments/{env}/schedule  (admin); apps it paused stay paused
POST   /api/projects/{project}/environments/{env}/schedule/override  {"action":"pause"|"resume"}
                                 (deployer): applied to the environment now, until the next entry
GET    /api/projects/{project}/compare?from=staging&to=production  two environments side by
                                 side, matched by name → {"apps":[{name,status (same|different|
                                 only_from|only_to),image (same|different),from:{id,image,commit,
                                 ref},to,changes:[{path,kind,from,to}]}],"addons":[…],"summary"};
                                 env keys only as equal or not, never values; see
                                 [Compare and promote](/guide/promote)
GET    /api/projects/{project}/env-matrix?app=NAME  one app's env keys (rows) across the
                                 environments (columns) → {"environments":[{name,app,protected,
                                 set,missing}],"keys":[{key (KEY or service:KEY),name,service,
                                 secret,same,cells:{env:{state (set|empty|missing|no_app|
                                 no_service),source (app|service|group|link),group,overrides,
                                 addon,ref,class,same_as}}}]}; equal values in a row share a
                                 class, values never returned; 404 for an app no environment
                                 has; see [Env matrix](/guide/env#env-matrix)
POST   /api/projects/{project}/env-matrix/copy[?override_freeze=true]  {"app","key","from",
                                 "to":[envs] (default: every other environment with the app),
                                 "dry_run"} (deployer, scope env): the source's value copied on
                                 the server, a PATCH of each target app as the caller
                                 (approvals, freezes, policies apply); out of a protected
                                 environment only for the project's admin (403); group and link
                                 keys 422 → {"results":[{environment,app,status (copied|pending
                                 approval|unchanged|skipped|failed|planned),approval,error}]}
POST   /api/projects/{project}/promote[?override_freeze=true]  {"from","to","apps":[names]
                                 (default: all),"image":true,"resources":false,"env":""|"keys"|
                                 "values","dry_run"} (deployer): each app a PATCH as the caller
                                 (approvals, freezes, policies apply) → {"results":[{app,id,
                                 status (promoted|pending approval|unchanged|skipped|failed|
                                 planned),image:{from,to,from_commit,to_commit},services,
                                 env_keys,approval,error}]}
GET    /api/projects/{project}/pipeline  the release pipeline → {"project","pipeline",
                                 "checked","apps":[{name,stages:[{environment,id,image,commit,
                                 deploy (healthy|deploying|failed|paused|stopped|missing),deploy_reason,
                                 healthy_since,next:{to,status (none|no_target|in_sync|deploying|
                                 soaking|paused|held|pending_approval|rejected|failed|ready),hold
                                 (alert|verify|slo|frozen|unhealthy|paused|stopped),reason,soak,
                                 soak_until,approval,promoted,promoted_image}}]}]}; see
                                 [Release pipelines](/guide/promote#release-pipelines)
GET    /api/projects/{project}/references?environment=e  what a value in that environment
                                 may reference, names only (viewer): {"apps":[{name,env_keys,keys
                                 (URL, DOMAIN),services:[{name,port,default}]}],"addons":[{name,
                                 kind,keys}],"secret_stores":[{name,kind}],"address_keys"}; extra
                                 ports are services named <service>--<name>; see
                                 [References](/guide/env#references)
GET    /api/projects/{project}/env-groups  env groups: project, environment (none = every
                                 environment), name, description, env_keys, apps taking it
GET    /api/projects/{project}/env-groups/{name}[?environment=e]  one group
PUT    /api/projects/{project}/env-groups/{name}[?environment=e]  {"description","env":{…}}
                                 (deployer); omitted env keeps the values, {} clears them;
                                 → {"group", "rollout"}: the redeploy of the apps whose env
                                 changed ("" if none), "warnings" (keys whose values look like
                                 credentials, never values); see [Env groups](/guide/env)
PATCH  /api/projects/{project}/env-groups/{name}[?environment=e]  {"description"?,"env":{"K":"v","OLD":null}}
                                 (deployer): sets and removes single variables, keeps the
                                 rest; creates the group if missing; → as PUT;
                                 {"env_import":{"dotenv","remove_missing"}}: a .env file (as for apps);
                                 {"env_rotate":{"keys","format"?}}: new generated values (as for apps)
POST   /api/projects/{project}/env-groups/{name}/rotate[?environment=e]  {"keys":["SESSION_SECRET"],
                                 "format"?} (deployer, `env` scope, re-auth): = PATCH with
                                 "env_rotate"; 404 for a missing group; → as PUT; see
                                 [Rotate a secret](/guide/env#rotate-a-secret)
DELETE /api/projects/{project}/env-groups/{name}[?environment=e]  409 while apps take it
GET    /api/projects/{project}/secret-stores  external secret stores: name, kind (vault |
                                 onepassword | infisical), address, mount, kv_version, namespace,
                                 infisical_project, infisical_env, refresh_minutes, auth (token |
                                 approle | universal_auth), used_by (apps, env groups); never
                                 credentials
GET    /api/projects/{project}/secret-stores/{name}  one store
PUT    /api/projects/{project}/secret-stores/{name}  the fields above plus write-only token,
                                 role_id + secret_id (Vault AppRole), client_id + client_secret
                                 (Infisical) (admin); omitted credentials keep the stored ones;
                                 → {"store", "rollout"}; see [External secrets](/guide/env#external-secrets)
DELETE /api/projects/{project}/secret-stores/{name}  (admin) 409 while referenced
POST   /api/projects/{project}/secret-stores/{name}/test  {"path"?,"key"?} (deployer): signs in
                                 and looks the secret up → {"ok","error"?,"found"?}, never the value
GET    /api/projects/{project}/log-drains  {"drains":[…],"collector":"ok"|"outdated"|"missing",
                                 "status_error"?}: name, kind (loki | datadog | betterstack |
                                 syslog | http), url, user, site, tenant, environments, apps,
                                 min_level, disabled, has_token, has_password, status (sent,
                                 errors, dropped, nodes, last_seen, last_error, last_error_at:
                                 the last 15 minutes); never credentials
GET    /api/projects/{project}/log-drains/{name}  {"drain","status_error"?}
PUT    /api/projects/{project}/log-drains/{name}  the fields above plus write-only token and
                                 password (admin); omitted credentials keep the stored ones,
                                 "" removes one; → {"drain","collector"}; see [Log drains](/guide/log-drains)
DELETE /api/projects/{project}/log-drains/{name}  (admin)
POST   /api/projects/{project}/log-drains/{name}/test  (deployer): one test line from the
                                 control plane → {"ok","error"?}
GET    /api/projects/{project}/log-exclusions  {"exclude":[…],"mask_secrets":bool,"collector":"ok"|"outdated"|
                                 "missing","max":20,"status_error"?}: environment, app, service,
                                 stream, contains | regex, sample, note, id, status (dropped,
                                 nodes, last_seen: the last hour)
PUT    /api/projects/{project}/log-exclusions  {"exclude":[…],"mask_secrets"?} (admin) replaces the project's
                                 rules (up to 20; regex RE2 as Vector reads it, 500 characters);
                                 mask_secrets false shows the apps' output unmasked (omitted: kept)
                                 → the list without status; see [Exclusion filters](/guide/logs#exclusion-filters)
POST   /api/projects/{project}/log-exclusions/preview  one rule (viewer, scope logs): 422 when
                                 invalid, else tried on the newest 1000 lines of its scope of the
                                 last hour → {"id","checked","matched","examples","error"?}
```

`{id}` below is `<project>--<environment>--<name>` (older apps: their name).

```
GET    /api/apps                 every app the caller sees with status, running/desired counts per
                                 service, "addons": [{"addon","env"}] (its links) and "deployed_at"
                                 (when its job was last submitted), "updating" while a deployment
                                 runs without a failed instance; a service's "unhealthy": running
                                 instances whose health check has not passed; one pass: specs a
                                 few at a time, one job and one allocation list
GET    /api/search?q=&limit=     global search (viewer): projects, environments, apps, services,
                                 domains (their app), databases, status pages, uptime checks,
                                 users and teams (admins only), by name, and the text of app and
                                 database notes (type "note", the subtitle the words around the
                                 match, at best a "word" match), scoped like the lists →
                                 {"query","results":[{"type","id","title","subtitle","url" (the UI's
                                 hash route),"project","environment","match":"exact"|"prefix"|
                                 "word"|"substring"}],"truncated"}; q 1-100 characters, a "/" also
                                 matches project/environment/name; limit 1-50 (default 20), at
                                 most 8 per type; see [Search](/guide/ui#search-and-command-palette)
GET    /api/apps/{id}            env values and backup source are never returned:
                                 {"app","env_keys","service_env_keys":{"worker":["QUEUE"]},"etag"}
                                 (a service's own env by key only, never in "app"); ETag header;
                                 "client_cas":{"web":[{"subject","issuer","not_before","not_after",
                                 "fingerprint","self_signed","days_left"}]} for services with
                                 client_auth ([Client certificates](/guide/edge#client-certificates));
                                 "env_schema_problems":[{"key","problem":"missing"|"invalid","detail",
                                 "description"}] for an app with env_schema (keys only, never values;
                                 [Env schema](/guide/env#env-schema))
PUT|PATCH /api/apps/{id}?dry_run=true  review a save without making it: the same request runs
                                 through every check of the save (gate, validation, policies,
                                 quotas, domains, routes, signatures, If-Match) and is refused
                                 the same way (422, 409, 412, 403); nothing is stored, deployed,
                                 built, held for approval or audited. 200 {"dry_run":true,"app",
                                 "new","unchanged","changes":[{"path","kind","from","to"}] (the
                                 deploy diff's settings, env left out),"env":{"added","changed",
                                 "removed"} (keys, a service's as "<service>:<KEY>"; never values),
                                 "impact":{"kind":"none"|"in_place"|"restart"|"create"|"replace"|
                                 "build"|"waiting"|"unknown","summary","release","services":[{
                                 "service","start","stop","restart","in_place","canary",
                                 "unchanged"}]} (a Nomad plan of the job the save would register),
                                 "warnings":[…],"approval":{"environment","required","message"}
                                 (a protected environment would hold it),"freeze":{"message",
                                 "until","blocks"} (blocks: the save would be 423)}; see
                                 [Review before saving](/guide/ui#review-before-saving)
PUT    /api/apps/{id}            If-Match (the GET's ETag): 412 {"error","code":"etag_mismatch",
                                 "etag"} when the app (spec, env or service env) changed since;
                                 the answer carries the new ETag (header, and "etag" in the body).
                                 create/update + deploy; omitted "env"/"backup" keep
                                 their values (GET never returns them), {} / null clear.
                                 A service's own "env" likewise: a service sent without it
                                 keeps the stored service's of that name; see
                                 [Per-service env](/guide/env#per-service-env)
                                 a save that breaks a deny [policy](/guide/policies) is
                                 422 "policy: …"; a warn policy's findings come back in
                                 "warnings":[…] (the same for PUT /api/addons/{id}); so does
                                 "backups: no backup repository is configured…" for scheduled
                                 backups while there is none
                                 with [domain verification](/guide/domains) on, a new domain
                                 or redirect_from name its project has not verified is 422
                                 {"image":…,"services":[{"name":"web","port":8080,"count":2,
                                 "domains":[…]},{"name":"worker","command":["bin/jobs"],"count":1}]}
                                 (top-level port/count/domains/volumes = one "web" service)
                                 "cpu" (MHz), "memory_mb" (reserved), "memory_max_mb" (a
                                 service may burst to it: at least memory_mb, at most 65536;
                                 422 with the command to turn it on while Nomad's memory
                                 oversubscription is off, unless the stored value is kept;
                                 see [Concepts](/guide/concepts#memory-above-the-reservation))
                                 "auto_size":{"min_memory_mb","max_memory_mb","min_cpu",
                                 "max_cpu"} (flotila sets memory and/or CPU within the bounds;
                                 see [Automatic sizes](/guide/rightsizing#automatic-sizes))
                                 "gpu":{"count" 1-8,"vendor","model"} (GPUs per instance; 422
                                 with the ready nodes' GPUs when none can satisfy a new or changed
                                 one), "disk_mb" (ephemeral disk, 10-1048576, default Nomad's
                                 300); see [Concepts](/guide/concepts#gpus-and-ephemeral-disk)
                                 "mode" replicated (default) or global (one instance on every
                                 eligible node, a Nomad system job; every service of an app in
                                 one mode; not with count > 1, autoscale, schedule, sleep_after,
                                 canary/blue_green, verify, volumes, placement prefer/spread);
                                 see [Concepts](/guide/concepts#global-services)
                                 "shutdown":{"timeout" 1s-30m (kill_timeout, default 5s),
                                 "signal" SIGTERM|SIGINT|SIGQUIT|SIGHUP|SIGUSR1|SIGUSR2|SIGWINCH,
                                 "delay" 0-5m (shutdown_delay: out of the edge before the
                                 signal)} on the app task; see
                                 [Concepts](/guide/concepts#graceful-shutdown)
                                 "container":{"user" uid[:gid] or a name, never root,
                                 "working_dir" absolute, "init":true, "hostname",
                                 "shm_size_mb" 1-4096, "tmpfs":[{"path","size_mb" 1-4096,
                                 default 64}] (at most 4), "ulimits":{"nofile"|"nproc"|
                                 "memlock"|"core": "soft:hard"}, "extra_hosts":["name:ip"]
                                 (at most 20, no loopback/link-local/metadata),
                                 "read_only":true (readonly_rootfs; /tmp a 64 MB tmpfs unless
                                 a tmpfs, volume or config file is there), "cap_drop":["ALL"|
                                 Docker default capability names], "no_new_privileges":
                                 true|false (security_opt no-new-privileges; left out: true
                                 for a new service, the stored value for an existing one;
                                 sidecars only when set)} Docker options of the app task
                                 (also on each sidecar); see
                                 [Concepts](/guide/concepts#container-options)
                                 "sidecars":[{"name","image" (empty: the app's image),"command":[…],"lifecycle":
                                 "sidecar"|"init"|"post_stop","env":{…},"inherit_env" (default:
                                 true without an image, else false),
                                 "cpu","memory_mb","container":{…}}] (at most 5 per service; names not app or
                                 depends-on, at most 20 characters; cpu 100 and memory_mb 128 by
                                 default; see [Sidecar and init tasks](/guide/sidecars))
                                 links: "addons": [{"addon","env","env_parts","replica","pooled",
                                 "role":"owner"|"readwrite"|"readonly","database"}] (role: a
                                 user of the app's own; database: a database of its own inside
                                 a postgres, mysql or mariadb add-on, made on save, role owner
                                 by default; see [Databases](/guide/database-users#users-per-app))
                                 web services: "path":"/api" (a prefix of the service's domains,
                                 shared with other services at other paths; the longest wins),
                                 "strip_prefix":true (the service gets /users for /api/users);
                                 a domain + path another service or app has, or a domain of
                                 another project's app, is 422 (see
                                 [Edge](/guide/edge#several-services-on-one-domain)),
                                 "redirect_from":[…], "allow_ips":[…],
                                 "basic_auth":[{"user","password"}] (stored and returned as
                                 "password_hash"; see [Edge](/guide/edge#access-rules-redirects-ip-allowlist-basic-auth)),
                                 "sign_in":{"teams":[…],"users":[…]} (only flotila users of the
                                 project get through the edge, as X-Flotila-User; see
                                 [Edge](/guide/edge#sign-in-with-flotila)),
                                 "rate_limit":{"requests":100,"per":"1m","paths":["/api/*"]} (per
                                 client IP, 429 over it; see [Edge](/guide/edge#rate-limiting)),
                                 "waf":{"mode":"detect"|"block","paranoia":1-4,"exclude":[942100]}
                                 (OWASP CRS at the edge; see [Edge](/guide/edge#web-application-firewall)),
                                 "headers":{"set":{"Cache-Control":"no-store"},"remove":["Server"],
                                 "security":{"hsts_max_age","include_subdomains","frame_options",
                                 "referrer_policy"}} (response headers at the edge; see
                                 [Edge](/guide/edge#response-headers)),
                                 "cors":{"origins":["https://app.example.com","https://*.example.com"]
                                 or ["*"],"methods","headers","expose","credentials","max_age"}
                                 (preflights answered at the edge; see [Edge](/guide/edge#cors)),
                                 "limits":{"max_body":"10MB","dial_timeout":"2s","read_timeout":"5m",
                                 "write_timeout":"1m"} (413 above max_body, proxy timeouts; see
                                 [Edge](/guide/edge#limits-and-timeouts)),
                                 "cache":{"enabled":true,"ttl":"10m","exclude":["/api/*"]}
                                 (HTTP cache at the edge; see [Edge](/guide/edge#http-cache)),
                                 "redirects":[{"from":"/blog/*","to":"https://blog.example.com/{path}",
                                 "code":301|302|307|308}], "rewrites":[{"from":"/v1/*",
                                 "to":"/api/v1/{path}"}] (path rules at the edge, at most 100
                                 together; see [Edge](/guide/edge#redirects-and-rewrites)),
                                 "client_auth":{"mode":"require"|"verify_if_given","ca":"<PEM of
                                 1-10 CA certificates>"} (TLS client certificates per domain:
                                 services sharing a domain must agree, 422 otherwise; the app
                                 gets X-Client-Cert-Subject/-Issuer/-Fingerprint; see
                                 [Edge](/guide/edge#client-certificates)),
                                 "geo":{"allow":["DE","AT"]} or {"deny":["RU"]} (ISO 3166-1
                                 alpha-2 codes; other clients get 403; 422 without the edge's
                                 country database; see [Edge](/guide/edge#country-rules)),
                                 "placement":{"pool","prefer","spread"} (node pool, required or
                                 preferred; spread over nodes, "none" or a node meta key; see
                                 [Placement](/guide/placement)),
                                 "maintenance":{"enabled","message","allow_ips"},
                                 "error_pages":{"502"|"503"|"504":"message"}; see
                                 [Edge](/guide/edge#maintenance-and-error-pages)
                                 TCP services: "port" + "tcp_port" (10000-10999, unique in the
                                 cluster: 409 if taken), "allow_ips"; see [Edge](/guide/edge#tcp-services)
                                 UDP services: "port" + "udp_port" (the same range, one service
                                 per port whether TCP or UDP: 409 if taken, 422 when it equals
                                 the service's tcp_port; no health check unless "health" is
                                 set), "allow_ips"; see [Edge](/guide/edge#udp-services)
                                 "tcp_port"/"udp_port":"auto" takes the lowest free port at save
                                 (kept on later saves); see [Edge](/guide/edge#automatic-edge-ports)
                                 a service with a port: "extra_ports":[{"name":"smtp","port":1025,
                                 "tcp_port":10025|"auto","udp_port"}] (at most 10; Consul service
                                 <app id>-<service>--<name>, ${{app.<service>--<name>.HOSTPORT}};
                                 no domain or check; edge ports as above); see
                                 [Edge](/guide/edge#extra-ports)
                                 every service: "start_timeout":"5m" (1m-30m, default 3m; at least
                                 10m on the app's first deploy), "deploy":{"strategy":"rolling"|"canary"|
                                 "blue_green","weight":0-100,"auto_promote_seconds":30-86400};
                                 see [Canary and blue-green deploys](/guide/canary)
                                 every service: "depends_on":[{"service":"web"},{"addon":"pg",
                                 "condition":"healthy"|"started"},{"app":"auth","service":"web"}]
                                 (services of the app with a port, services with a port of other
                                 apps of the environment ("app", "service" optional: its first with
                                 a port; "service":"auth.web" is short for it), linked databases by
                                 name; at most 10, no cycles, also across apps); see
                                 [Start order](/guide/concepts#start-order)
                                 web services with domains: "sleep_after":"30m" (5m-168h: scale
                                 to 0 when idle, a request wakes it; GET also has "sleeping",
                                 "woken" and "slept", service → time); see [Sleeping idle apps](/guide/sleeping)
                                 every service without volumes: "schedule":[{"cron":"0 20 * * 1-5",
                                 "count":0}, …] (with autoscale "min"/"max" or count 0), up to 20,
                                 "schedule_time_zone" (IANA, default UTC); GET also has "scheduled"
                                 (the entry in force per service, "since") and "schedule_next";
                                 see [Scheduled scaling](/guide/scheduled-scaling)
                                 web services with domains: "slo":{"window":"7d"|"28d",
                                 "availability":99.9,"latency":{"percentile":95,"ms":250}}
                                 (ms one of the edge's buckets 5-10000); see [Service level objectives](/guide/slo)
                                 every service: "health":{"type":"http"|"tcp"|"grpc"|"command",
                                 "path","headers":{…},"host" (http),"grpc_service" (grpc),
                                 "command":[…] (command; the only type for a worker),"interval":
                                 "10s" (2s-5m),"timeout":"3s" (1s-1m, below the interval),
                                 "failures":1-20 (restart after that many in a row),"grace":"30s"
                                 (0s-30m, with failures)}; "health_path" is the short form
                                 (health.path wins, health_path then mirrors it); see
                                 [Health checks](/guide/concepts#health-checks)
                                 every service: "files":[{"path":"/etc/nginx/nginx.conf","content",
                                 "mode":"0644","secret":false}] (at most 20, 32 KiB each, 48 KiB
                                 together; content may reference ${{app.KEY}}, ${{db.URL}},
                                 ${{secret:…}}; GET adds "content_sha256" and leaves out a secret
                                 file's content, a PUT without it keeps it); see [Config files](/guide/config-files)
                                 "env_groups":["mail"] shared env groups; env values may
                                 reference ${{app.KEY}} / ${{db.URL}} (422 if they do not
                                 resolve); see [Env groups and references](/guide/env)
                                 "secret_keys":["PUBLIC_ID","worker:QUEUE_URL"],
                                 "not_secret_keys":["DEMO_TOKEN"] env keys that always / never
                                 are secrets (KEY or <service>:KEY, at most 200 each); the answer's
                                 "warnings" name keys whose values look like credentials (key and
                                 kind, never the value); see [Credentials in env values](/guide/env#credentials-in-env-values)
                                 "env_schema":{"API_KEY":{"required":true,"type":"string"|"int"|"bool"|
                                 "url"|"email"|"enum"|"regexp","enum":[…] (enum),"pattern" (regexp, RE2,
                                 the whole value),"description"}} (at most 200 keys): checked against
                                 the env, service env, env groups and links on every save; problems are
                                 "warnings" (key and problem, never the value), 422 when the save leaves
                                 a required key missing that was not missing before; secrets checked for
                                 presence only; omitted = kept, {} clears; a token needs the env scope
                                 to change it; see [Env schema](/guide/env#env-schema)
GET    /api/projects/{p}/export  the project as flotila.yaml (?format=json)
POST   /api/plan                 body: the file (YAML or JSON), or {"file": the YAML, "vars": {NAME: value}}
                                 to fill in its ${NAME}; ?prune=true. Returns changes + plan_id
                                 + "etag" (the plan ID and the ETags of the records it changes;
                                 each update/delete change carries its record's "etag")
                                 a change that breaks a policy carries "policy":{"deny","warn"}
POST   /api/apply                same body; ?prune=true&plan=<plan_id> (deployer; 409 if the state changed)
                                 If-Match: the plan's "etag" → 412 with the new plan when a record
                                 it changes was changed since (also in fields the file does not set)
                                 a change in a protected environment gets "approval" (its ID)
                                 instead of "done"
                                 Env values "sealed:v1:…" (apps, services, env groups) are opened
                                 first (422 when one does not open, was sealed for another key name
                                 or project); a note counts them; see [Sealed values](/guide/env#sealed-values)
GET    /api/seal/key             the cluster's key for sealed values (made on first use):
                                 {"key_id","public_key" (base64, X25519),"created","format":"sealed:v1",
                                 "algorithm","keys":[{"key_id","public_key","created","current"}]};
                                 never a private key
POST   /api/seal                 {"key","value","project"} → {"sealed","key_id"}: sealed on the
                                 server for the UI (nothing stored, not logged; project "" = any)
POST   /api/seal/key/rotate      a new current key (admin); older keys still open their values
DELETE /api/seal/keys/{id}       an older key (admin; 409 for the current one): its values stop opening
GET    /api/projects/{p}/gitops  the project's GitOps: {"config":{"repo","branch","path","github"|"git"|"url",
                                 "mode":"plan"|"apply","role":"deployer"|"admin","self_heal","prune",
                                 "interval","paused","pr_comments"},"status":"off"|"pending"|"synced"|"drift"|"waiting"|"error",
                                 "error","checked","next_check","commit","file_hash","applied","applied_at",
                                 "plan" (the last plan, as POST /api/plan returns it),"runs":[{"time","by",
                                 "result":"applied"|"waiting"|"drift"|"failed","commit","changes","error"}],
                                 "pull_requests":[{"number","url","branch","commit","time",
                                 "result":"changes"|"no_changes"|"failed"|"unchanged","changes","approvals",
                                 "denied","warnings","error","report"}] (open requests whose file was planned),
                                 "running"}; see [GitOps](/guide/gitops)
PUT    /api/projects/{p}/gitops  {config} (admin; 422 when the connection cannot read the repository;
                                 a git connection's repository gets its webhook); "pr_comments" (default
                                 true for repositories, 422 with url): pull/merge requests that change the
                                 file get one plan comment, updated on each push, and the commit status
                                 flotila/plan/<p>
DELETE /api/projects/{p}/gitops  stop following the file (admin); what was applied stays
POST   /api/projects/{p}/gitops/sync  check now (deployer; 409 while one runs) → the status;
                                 ?apply=true (admin, mode apply) also applies drift
GET    /api/detect               ?repo=<https URL>&ref=&path=&github=&git=&project=&environment= → the deploy
                                 button's suggestion (deployer; changes nothing): {repo, ref (default: the
                                 default branch), path, via (github|git|public), connection, name, stack
                                 {kind, port, builder, static}, files, database {kind, why, env_var}, config
                                 {path, kind project|app, file, error}, app (the app's PUT body), notes};
                                 lists one directory and reads only the files detection knows through the
                                 connection that sees the repository, or anonymously (public); 404 not found,
                                 422 bad input or a refused address; see [Deploy button](/guide/deploy-button)
POST   /api/import/compose       body: a docker-compose file, or JSON {compose, files: {path: content}} with the files it references (env_file, configs/secrets file:, 64 KiB each); ?project=&environment=[&size_presets=true: CPU/memory rounded up to the project's nearest size preset] → {yaml, warnings, files: [{path, kind, services, required, provided}]} (changes nothing)
POST   /api/import/heroku        {"procfile","app_json"} (either may be empty, not both);
                                 ?project=&environment=&repo=&branch= → {project, yaml, warnings}
                                 (changes nothing; project defaults to app.json's name);
                                 see [Importing from Heroku and Render](/guide/import)
POST   /api/import/render        body: a render.yaml Blueprint; ?project=&environment=&repo=&branch=
                                 → {project, yaml, warnings} (changes nothing; project defaults to the
                                 Blueprint's first project)
POST   /api/import/docker-run    body: a docker run command line, or JSON {command, files: {path: content}}
                                 with its --env-file files; ?project=&environment= → the compose import's
                                 answer {project, yaml, warnings, files} (changes nothing; viewer)
POST   /api/import/kubernetes    body: Kubernetes manifests (YAML documents or JSON, Lists unpacked, 4 MiB,
                                 1000 objects); ?project=&environment= → {project, yaml, warnings}
                                 (changes nothing; project defaults to the manifests' one namespace);
                                 see [Importing from Kubernetes](/guide/import#kubernetes)
POST   /api/import/dotenv        body: a .env file → {"keys":[{key,line,status}],"errors":[{line,error}],
                                 "duplicates":[{key,lines}],"missing"} (changes nothing, never values);
                                 ?app=ID (&service=S: that service's own env) or
                                 ?project=&environment=&group= (deployer there): status
                                 added|changed|unchanged against the stored values, "missing" the
                                 target's keys the file lacks; "credential" per key: the kind of
                                 credential its value looks like (key not named by the patterns
                                 or the app's lists); see [Import a .env file](/guide/env#import-a-env-file)
POST   /api/as-code              {"kind","id","spec"} → {kind, yaml, cli, curl, terraform, notes, secrets}
                                 (changes nothing; deployer): kind app|addon|project|env_group|
                                 alert_rule|check; without spec the saved app, database or project of
                                 id (404 unless the caller sees its project), with spec the form's body
                                 at id; env values never printed (${NAME}, "<set me>", sensitive
                                 Terraform variables); see [Show as code](/guide/ui#show-as-code)
GET    /api/templates            custom, registry and built-in ones, each with source, ref, version
                                 (shadowed_by on a built-in one a registry replaces) and, from a registry
                                 that has them, upstream: {repo, site, stars, license, release, released,
                                 active, archived, logo} of the project; memory_mb: what it reserves with
                                 the params' defaults, add-ons included;
                                 GET/PUT/DELETE /api/templates/{ref} (PUT/DELETE: admin, custom only)
POST   /api/templates/{ref}/deploy  {"project","environment","name","params","dry_run"} (deployer);
                                 ref: "registry:name", or a name (custom, then registries, then built in);
                                 built in: ghost, wordpress, n8n, plausible, umami, uptime-kuma,
                                 metabase, gitea, listmonk, outline, directus, grafana, vaultwarden,
                                 nextcloud, mattermost, pocketbase, forgejo, paperless, nocodb, baserow,
                                 docmost, immich, actual-budget ([Templates](/guide/templates))
POST   /api/apps/{id}/template  {"name","title","description","env":{KEY:"input"|"secret"|"omit"},
                                 "include_values","save","replace"} → {name, yaml, inputs, notes, saved}:
                                 the app and its databases as a template (include_values: project admin;
                                 save: admin); see [Save an app as a template](/guide/templates#save-an-app-as-a-template)
GET    /api/apps/{id}/template-update  for an app deployed from a template (404 otherwise): {app, ref,
                                 template, version (the app's), latest (the template's), instance,
                                 params (non-secret, recorded; values only for a deployer with the env
                                 scope), param_names, secrets (names), deployed_at, updated_at, pending
                                 ({version, paths, at}: waiting for an approval or a rollout),
                                 available, changes:[{path, kind (added|removed|changed), item, from,
                                 to, hidden (env values: never shown), user_changed, secret (needs a
                                 secret param: never generated, not applied), default}],
                                 addons:[{name, from, to, note}], error}
POST   /api/apps/{id}/template-update[?override_freeze=true]  {"changes":[path] (omitted: the default
                                 ones),"backup","dry_run"} (deployer): one PATCH as the caller
                                 (approvals 202, freezes, policies) → {status (applied|pending approval|
                                 rollout|up to date|planned), changes, approval, rollout, warnings};
                                 backup: a one-app rollout with pre-change backups of the linked
                                 databases; see [Update an app from its template](/guide/templates#update-an-app-from-its-template)
GET    /api/template-updates     apps from templates the caller sees: [{app, project, ref, template,
                                 version, available, found}] (the newer version the check every 15 minutes found)
POST   /api/apps/{id}/clone[?override_freeze=true]  {"project","environment","name" (each
                                 default: the source's),"domains":{service:[domains]},"env_values",
                                 "suspend_cron"} (deployer in both projects): a new app with the
                                 source's spec through the normal create path (validation, quotas,
                                 policies, approvals, freezes) → {app, source, status (created|
                                 pending approval), approval, build_id, links:[{from,to,env,status
                                 (linked|dropped)}], env_keys, env_values, dropped, warnings}; env
                                 values and secret files only for the source project's admin
                                 (env_values true otherwise: 403); 409 when the app exists; see
                                 [Clone an app](/guide/promote#clone-an-app)
GET    /api/template-registries  registries with their last refresh; GET /api/template-registries/{name}
GET    /api/template-logos/{registry}/{template}  a template's logo (WebP), read from the registry and kept in memory; 404 without one
PUT    /api/template-registries/{name}  {"url","ref","public_key","refresh_hours"} (admin): saves and
                                 fetches at once (the result's error says if that failed)
DELETE /api/template-registries/{name}  (admin) drops it and its cached templates
POST   /api/template-registries/{name}/refresh  (admin) 502 {error, registry} when the fetch fails;
                                 see [Template registries](/guide/templates#registries)
POST   /api/mcp                  MCP for AI agents (JSON-RPC 2.0, streamable HTTP, JSON answers):
                                 initialize, tools/list (by role), tools/call; tools call this
                                 API with the caller's token; see [AI agents (MCP)](/guide/mcp);
                                 GET /api/mcp answers 405 (no server-sent stream)
GET    /api/events               the event log, see [Events and webhooks](/guide/events):
                                 ?after=<seq> (oldest first) | ?before=<seq> (newest first),
                                 &limit=1-500&type=a,b (alerts: every alert kind)&project=p&name=<id>&field=<path part>
                                 → {"events","next"[,"latest"]}; each event has "prev" and
                                 "hash" (the hash chain); audited writes of records carry
                                 "changes" [{path, kind, from, to}] (secrets only "(changed)")
                                 and "changes_more"; alerts carry "rule", "resolved", "alert"
                                 (the condition's key) and "silenced"
GET    /api/events/verify        ?from=&to= (event numbers; default: everything kept) (admin):
                                 check the hash chain → {"ok","from","to","checked",
                                 "unchained" (from before the chain),"head","breaks":[{"seq",
                                 "reason"}]}
GET    /api/events/export        ?from=&to= (admin): the events as JSON lines
                                 (application/x-ndjson), oldest first, with prev and hash
GET    /api/projects/{p}/webhooks  signed outgoing webhooks of a project (admin)
GET/PUT/DELETE /api/projects/{p}/webhooks/{name}  PUT {"url","events","paused","secret",
                                 "rotate_secret"} → 201 on create; "secret" only in the answer
                                 to a create or rotate; GET adds cursor, failing, next_attempt
                                 and the recent deliveries
POST   /api/projects/{p}/webhooks/{name}/test  send a "test" event now → the delivery
GET    /api/audit-stream         audit log streaming sinks (admin): {"sinks":[{"name","kind","types",
                                 "paused", the kind's fields, "has_client_key","has_access_key",
                                 "has_secret_key","header_names","insecure","state":{"cursor","sent",
                                 "last_sent","lag_events","lag_seconds","failing","failing_since",
                                 "attempts","next","last_error","lost"}}],"latest"}; see
                                 [Audit log streaming](/guide/events#audit-log-streaming)
GET/PUT/DELETE /api/audit-stream/sinks/{name}  (admin) PUT {"kind":"syslog|s3|http","types",
                                 "paused", syslog: "address","transport":"tls|tcp","facility",
                                 "ca_cert","client_cert","client_key"; s3: "endpoint","region",
                                 "bucket","prefix","access_key","secret_key","interval_s"; http:
                                 "url","batch_size","headers":{name: value}; "start":"now|oldest"
                                 on create} → 201 on create; credentials are write-only and kept
                                 when omitted ("" removes one; an empty header value keeps it;
                                 a new URL origin needs the header values again, 422)
POST   /api/audit-stream/sinks/{name}/test  (admin) send a "test" event (seq 0) now; s3 writes
                                 <prefix>flotila-test.jsonl → {"ok","error","duration_ms"}
GET    /api/security/anomalies   suspicious activity findings (admin), newest first: {"findings":[{"id",
                                 "detector","title","subject","time","detail","events","behind":[events],
                                 "acked","acked_by","user","token","addresses","actions":[{"n",
                                 "action","target","by","at","auto","until","block","skipped",
                                 "undone","undone_by"}],"available":[actions]}],"open","total","run","cursor","enabled",
                                 "detectors"}; ?open=true only those not acknowledged, ?limit=1-200
                                 (default 50); see [Suspicious activity](/guide/events#suspicious-activity)
POST   /api/security/anomalies/{id}/ack  (admin) acknowledge a finding; {"undo":true} opens it
                                 again → the finding
GET/PUT /api/security/anomalies/policy  (admin) {"policy":{"detectors":{name:{"enabled","threshold",
                                 "window_min","respond","block_min"}}},"detectors":[{"name","title",
                                 "description","threshold","window_min","unit","actions"}]}; PUT
                                 {"detectors":{name:{fields}}} changes the named detectors' given
                                 fields (thresholds 2-1000 where a detector has one, windows 1-10080
                                 minutes, respond: automatic responses from the detector's actions,
                                 none by default, block_min 5-43200 for an automatic block, default
                                 60; 422 otherwise)
POST   /api/security/anomalies/{id}/respond  (admin, step-up) respond to a finding {"action":
                                 "end_sessions|disable_user|revoke_token|block_address","target",
                                 "minutes","reason","confirm"}: the finding's user or token (target,
                                 if given, must be it); block_address blocks target (an address or
                                 a CIDR, default the finding's first address) for minutes (5-43200,
                                 default 60) → the finding with the action recorded; 422 when the
                                 finding names no such target, for the last enabled admin or
                                 yourself (disable), for private ranges, trusted proxies or a
                                 network wider than /16 (/32 IPv6); 409 {"code":"affects_you"} for
                                 your own sessions, the token you call with or your own address
                                 unless confirm; see [Responding](/guide/events#responding-to-a-finding)
POST   /api/security/anomalies/{id}/actions/{n}/undo  (admin, step-up) undo a response:
                                 disable_user enables the user, block_address lifts the block → the
                                 finding; 422 for responses without an undo, 409 undone already
GET    /api/security/blocks      (admin) temporary address blocks in force: {"blocks":[{"id",
                                 "prefix","until","reason","by","at","finding"}],"your_address"}
POST   /api/security/blocks      (admin, step-up) {"address","minutes","reason","confirm"} block an
                                 address or network for the API (same rules as block_address) →
                                 201 the block; blocked requests get 403 {"code":"address_blocked"}
                                 with Retry-After, the root token never
DELETE /api/security/blocks/{id} (admin, step-up) lift a block → 204
POST   /api/apps/{id}/volumes/move   {"service","to":"shared"|"node"} → 202: stops the service,
                                 copies and compares its files, starts it on the new volumes and
                                 deletes the old ones; the app's volume_move {status: copying,
                                 done, failed, error}. "empty":true starts on empty volumes
                                 without a copy, "replace":true overwrites volumes left on the
                                 target (both the project's admin)
GET    /api/apps/{id}/volumes    the app's volumes, measured every hour: {"volumes":[{"name",
                                 "owner","kind","service","volume","node","bytes","growth_per_day",
                                 "measured","error","history":[{"day","bytes"}]}],"last_run",
                                 "every_seconds"}; bytes and growth_per_day null until known;
                                 see [Volume usage](/guide/volumes)
GET    /api/addons/{id}/volumes     the same for a database's volume (and its replicas', "member")
GET    /api/volumes              every volume (largest first, without history), the nodes'
                                 disks {"nodes":[{"id","name","total_bytes","free_bytes",
                                 "volumes","volume_bytes","growth_per_day","days_to_full",
                                 "measured","error"}]},"last_run","running","requested","error"
                                 (admin)
POST   /api/volumes/measure      measure on the next round, within a minute (admin) → 202
GET    /api/scanning             image scanning settings and the scan job in flight
PUT    /api/scanning             (admin) {"enabled","block_severity","rescan_hours","ignore_unfixed","image"},
                                 see [Image scanning](/guide/scanning)
GET    /api/scans                every app's image with its last scan: counts, worst, scanned, error
GET    /api/apps/{id}/scan       {"image","enabled","queued","result":{counts,vulns,scanned,
                                 error,new_critical,packages (their number)}|null,"worst","block_severity"}
POST   /api/apps/{id}/scan       scan the app's image on the next round (deployer) → 202
GET    /api/apps/{id}/security   the app's security checklist: {"app","project","environment","name",
                                 "score" (0-100),"grade" (A-F),"pass","warn","fail","fixes",
                                 "checks":[…] (the image: pinned/signed, scanned),"services":[{"service",
                                 "checks":[{"id","title","status":"pass"|"warn"|"fail","detail","fix",
                                 "patch"}]}]}; patch: a body for PATCH /api/apps/{id} where the fix is
                                 safe as is; "secret_leaks":[{"key","source","first_seen","last_seen",
                                 "days"}] (keys whose values the app printed, masked; check
                                 secret_output; env_credentials: keys whose values look like
                                 credentials); see [Security checklist](/guide/security-checklist)
DELETE /api/apps/{id}/security/secret-leaks  dismiss the keys the app printed (deployer) → 204;
                                 see [Masked secrets](/guide/logs#masked-secrets)
GET    /api/projects/{project}/security?environment=  the project's apps by score, lowest first:
                                 {"project","score","grade","apps":[{"app","name","environment",
                                 "score","grade","pass","warn","fail","fixes","failing":[titles]}]}
GET    /api/apps/{id}/packages   the SBOM of the app's image: {"image","scanned","packages":[{"name",
                                 "version","purl","target","licenses"}],"truncated"} (?q= filters)
GET    /api/apps/{id}/sbom       the same as CycloneDX 1.5 JSON (a download); 404 before a scan
GET    /api/apps/{id}/builds/{build}/sbom  of that build's image
GET    /api/apps/{id}/builds/{build}/explain  why a failed build failed, from the tail of its log
                                 and the build task's events: {"build","status","kind":
                                 "dockerfile_missing|stack_unknown|git|platform|build_secret|disk_full|
                                 oom|push|base_image|dependencies|compile|timeout|repo_config|start|
                                 lost|unknown" ("" while the build has not failed),"summary" (of a queued
                                 build: what it waits for),"hint",
                                 "docs" (the guide's section),"lines" (at most 20 matching log lines,
                                 secrets masked like the build log; logs scope)}; see
                                 [When a build fails](/guide/builds#when-a-build-fails)
GET    /api/scans/packages?q=    apps whose image has a matching package: [{"app","project","image",
                                 "packages"}]; q = name or name@version prefix
GET    /api/apps/{id}/licenses   the licenses of the app's image and the license policies' verdicts:
                                 {"app","project","image","sbom","scanned","truncated","packages":n,
                                 "unknown":n,"licenses":[{"license","packages"}],"policies":[names],
                                 "deny":[…],"warn":[…],"list":[{"name","version","licenses","purl",
                                 "target","status":"allowed"|"warned"|"denied","refused_by"}]};
                                 ?format=csv: the list as CSV (404 before a scan), see [License
                                 policy](/guide/policies#licenses)
GET    /api/scans/licenses       every app the caller sees: the same without "list", the 20 most
                                 common licenses
GET    /api/checks               uptime checks with state and uptime (24h/7d/30d/90d), see
                                 [Uptime and status pages](/guide/uptime)
GET/PUT/DELETE /api/checks/{project}--{name}  PUT {"type":"http"|"http-steps"|"tcp"|"dns","target","interval_seconds",
                                 "timeout_seconds","expect_status","keyword","paused"} (deployer);
                                 http: "json": [{"path":"data.status","op":"equals"|"not_equals"|
                                 "exists","value"}] (at most 5); dns (target = the name): "dns":
                                 {"record":"A"|"AAAA"|"CNAME"|"MX"|"TXT"|"NS","resolver":"host:port",
                                 "values":[…],"match":"any"|"all"}; "type":"http-steps": "steps":
                                 [{"name","method","url","headers":[{"name","value","secret"}],
                                 "body","body_secret","expect_status","keyword","json","captures":
                                 [{"name","from":"json"|"header","path"}]}] (at most 10, {{name}}
                                 of earlier captures in url/headers/body; secret values never
                                 returned, kept when a PUT leaves them empty; target = the first
                                 step's URL; timeout_seconds up to 60 for all the steps);
                                 dns, http-steps and json: control plane only;
                                 GET adds recent runs, hourly and daily sums; DELETE: 409 while
                                 a status page shows it. "type":"heartbeat" with "interval_seconds"
                                 and "grace_seconds" (no target): views add "ping_path" (deployers),
                                 "due", "started"; PUT ?rotate_token=true makes a new ping URL.
                                 "locations": ["control-plane","edge","edge:<node>"] (default the
                                 control plane), "down_when": "any"|"majority"|"all"; views add
                                 "results" (per location: "location","status" up|down|stale|
                                 pending,"last","since","failures","uptime","avg_ms") and
                                 "failing"; merged "recent" runs carry their "location".
                                 https: "ignore_tls", "cert_expiry_days" (default 14, 0 off);
                                 views add "cert" (the control plane's latest: "subject","issuer",
                                 "names","not_before","not_after","fingerprint","error","checked",
                                 "days_left","expiring","valid")
POST   /api/checks/{id}/run      run now from the control plane and record the result (deployer;
                                 422 for a heartbeat or a check that runs from the edge only)
GET    /_flotila/probe/checks    the edge probe (header X-Flotila-Probe-Token, X-Flotila-Node):
                                 the node's checks, one per line "<id> <type> <interval> <timeout>
                                 <keyword base64|-> <target>" (type http-insecure: ignore_tls);
                                 401 with a wrong token
POST   /_flotila/probe/results   the same headers; body lines "<id> <curl exit> <status> <connect s>
                                 <total s> <keyword 1|0|-> <error>" → {"recorded","skipped"};
                                 503 in read-only mode
GET|POST|HEAD /ping/{token}[/start|/fail]  heartbeat pings, no sign-in (the token is the secret):
                                 success, start of a run, failure (body: the error, 200 bytes);
                                 404 for an unknown token, 503 in read-only mode
GET    /api/status-pages         GET/PUT/DELETE /api/status-pages/{name} (PUT/DELETE: deployer)
                                 PUT {"project","title","description","domain","components":
                                 [{"name","check"}]}; incidents are kept
POST   /api/status-pages/{name}/incidents       {"title","impact","components","status","message"}
POST   /api/status-pages/{name}/incidents/{id}  {"status","message"}: an update ("resolved" closes it)
DELETE /api/status-pages/{name}/incidents/{id}
                                 PUT also takes "subscriptions": {"email": true, "via": "<email channel>"}
                                 and "branding": {"logo","favicon": {"url": https} | {"data": "data:image/
                                 png|jpeg|webp|svg+xml;base64,..."} (48 KiB) | {"hash"} (keep the upload),
                                 "accent": "#rrggbb", "theme": auto|light|dark, "links": [{"label","url"}]
                                 (5, https/mailto), "footer" (200)}; GET returns images as {"type","hash","size"}
                                 and "embed_origins": [https origins] (10; "https://*.example.com" allowed):
                                 the sites that may frame /status/{name}/embed (empty: none)
                                 and "access": public (default) | password | sign_in; "password"
                                 (8-72, with password: stored as a bcrypt hash, never returned; empty
                                 keeps it, a new one ends the cookies), "sign_in": {"teams","users"}
                                 (empty: every viewer of the project)
GET    /api/status-pages/{name}/feed-token  a private page's feed token (deployer): {"token",
                                 "urls": {"feed.atom","feed.rss","status.json","embed","badge.svg"}};
POST   /api/status-pages/{name}/feed-token  makes a new one (deployer); 409 for a public page
GET    /api/status-pages/{name}/subscribers     [{"id","kind","email","url","confirmed","created","by"}]
POST   /api/status-pages/{name}/subscribers     {"email"} (sends a confirmation) | {"webhook": url}
                                 → {"subscriber", "secret"} (the webhook's signing secret, once)
DELETE /api/status-pages/{name}/subscribers/{id}
POST   /api/status-pages/{name}/maintenance     {"title","message","components","from","until"}
DELETE /api/status-pages/{name}/maintenance/{id}  cancel or end a window
GET    /status/{name}            the public page (no auth); /status/{name}/status.json as JSON
                                 (stable shape, "version": 1; docs/guide/uptime.md); POST /status/{name}/subscribe
                                 (form "email"); GET /status/{name}/confirm/{token};
                                 GET|POST /status/{name}/unsubscribe/{token} (GET asks, POST does)
                                 GET /status/{name}/logo|favicon: an uploaded branding image
                                 GET /status/{name}/feed.atom | feed.rss: incidents and maintenance
                                 (Atom 1.0, RSS 2.0, 50 newest); /embed: a script-free widget for
                                 a 300x60 iframe (framed only by "embed_origins"); /badge.svg
                                 (all also on the page's own domain: /feed.atom, /embed, ...)
                                 A private page answers 401 (the page: a password form or a redirect
                                 to sign in) unless let in by its cookie, the flotila session
                                 (sign_in on /status/{name}) or ?token= (feeds, status.json, embed,
                                 badge.svg); POST /status/{name}/_auth/password (form "password",
                                 throttled, 429); GET /status/{name}/_auth/start[?domain=1],
                                 /_auth/callback?code= (own domain), /_auth/logout
GET    /api/watches              GET/PUT/DELETE /api/watches/{name} (PUT/DELETE: deployer)
POST   /api/watches/{name}/check ?dry_run=true (viewer) | ?retry=true: check now
GET    /api/clouds               cloud accounts (admin): Hetzner Cloud project and DigitalOcean team tokens
GET/PUT/DELETE /api/clouds/{name}  PUT {"provider":"hetzner"|"digitalocean","token"}: token checked with the provider, write-only (empty keeps it), provider fixed once made (omitted: kept); DELETE: 409 while a group uses it
GET    /api/clouds/{name}/options  Hetzner: locations, server types (prices), images, networks, firewalls, SSH keys of the project; DigitalOcean ("provider":"digitalocean"): regions, sizes (prices, regions), images, VPCs, SSH keys, tags of the team
GET    /api/autoscaling          cluster autoscaling groups (admin); min, max and desired count the servers a group made; status: made (of them ready),
                                 ready (every ready node of the pool), see [Cluster autoscaling](/guide/autoscaling)
GET/PUT/DELETE /api/autoscaling/{name}  PUT: "hetzner" or "digitalocean" {sizes, region, image, vpc, tags, ssh_keys} by the account's provider, checked against the project/team when "cloud" or the template change (422); another provider only without servers it made (409); "allow_volumes": true lets new databases and volumes go to its servers (default false); DELETE: 409 while it has servers
POST   /api/autoscaling/{name}/check  ?dry_run=true: check the pool now
GET    /api/apps/{id}/deployment the job version and its latest deployment
GET    /api/addons/{id}/deployment  the same for a database
GET    /api/apps/{id}/explain  why the latest deployment (?version=N: of that job version)
                                 failed or is stuck: {"version","status","kind":
                                 "node_down|placement|config|image_pull|oom|crash|stopped|depends_on|health_check|deadline|verify|verify_alert"
                                 ("" when all is well),"check" (health_check: http|tcp|grpc|command),
                                 "service","task" (a sidecar, init or post_stop task that
                                 failed),"reason","hint","logs","after_deploy" (the deploy succeeded,
                                 instances were lost later),"next_try" (when a new one starts),
                                 "fix" (the one change that likely helps, for a PATCH)}
POST   /api/apps/{id}/fit    the app as for PUT (deployer): whether its instances fit the free
                                 resources of their pools' ready, eligible nodes, nothing saved:
                                 {"fits","groups":[{"service","pool","count","placed","cpu",
                                 "memory_mb","disk_mb","gpus","short_cpu","short_memory_mb",
                                 "short_disk_mb","largest_free_node","grows","message"}],
                                 "warnings","deny"}; 422 for what a save would refuse (invalid, a
                                 policy, a pool without nodes); PUT/PATCH (and plans, database saves) give
                                 the same as "capacity: …" warnings; see [Capacity](/guide/cluster#capacity)
GET    /api/apps/{id}/progress  the latest deploy as steps for the app page's progress panel:
                                 {"status":"none|running|waiting|succeeded|failed","active","key",
                                 "version","image","started","finished","steps":[{"key":
                                 "build|approval|freeze|release|rollout|verify","status":
                                 "pending|running|waiting|done|failed|skipped","detail","started",
                                 "finished","build","logs" (build: last lines, logs scope),
                                 "approval","services" (rollout: [{"name","desired","placed",
                                 "healthy","unhealthy","canary","weight","promoted"}])}],
                                 "explain" (as above, while the rollout failed or is stuck)}
GET    /api/apps/{id}/diagnose  one checklist of what is wrong with the app and what to do
                                 (checks run in parallel, each with its own timeout):
                                 {"app","project","environment","name","checked","status" (the worst:
                                 ok|warn|fail),"counts","logs_hidden" (no logs scope: no log lines,
                                 no error log check),"checks":[{"id":"state|instances|deploy|health|
                                 memory|cpu|edge|traffic|databases|env|volumes|alerts|image|changes|
                                 logs","title","status":"ok|warn|fail|unknown","finding","why",
                                 "action","link" (a #/ address of the UI),"docs","items"}]}; checks
                                 that do not apply (no domains, no volumes...) are left out
GET    /api/apps/{id}/traffic  ?range=1h|6h|24h|7d&service= traffic through the edge from its
                                 access log: {"range","step_seconds","domains","route_paths"
                                 (domain + path of services with a path: only those requests),"available",
                                 "reason","totals":{"requests","status_4xx","status_5xx","bytes",
                                 "p50_ms","p95_ms","p99_ms","bots"},"series":[{"time","2xx",
                                 "3xx","4xx","5xx"}],"status","paths","referrers","agents",
                                 "methods","clients" (project admins): [{"key","count","errors",
                                 "bot"}],"errors"}
GET    /api/apps/{id}/canary     the version waiting for promotion → {"active","ready","version",
                                 "deployment","started","header","cookie","services":[{service,
                                 strategy,weight,desired,placed,healthy,unhealthy,healthy_since,
                                 auto_promote_seconds,auto_promote_at}]}; see [Canary and blue-green deploys](/guide/canary)
POST   /api/apps/{id}/canary/promote  the new instances become the version (deployer; 409 when
                                 none waits or they are not all healthy)
POST   /api/apps/{id}/canary/abort    the new instances go, the previous version and settings
                                 stay (env as it is) (deployer; 409 when none waits)
POST   /api/apps/{id}/sleep  {"service":"web"} (deployer): scale a service with sleep_after
                                 to 0 now (422 without sleep_after, 409 when asleep)
POST   /api/apps/{id}/wake   {"service":"web"} or {} for all (deployer) → {"woken":[…]};
                                 409 when nothing is asleep (or the app is paused)
POST   /api/apps/{id}/pause  {"suspend_cron":true} (deployer): every service to 0, the edge's
                                 maintenance page on its domains → {"paused":{"at","by","cron"},
                                 "paused_counts":{service: n},"etag"}; 409 when paused; GET of the app
                                 has "paused", "paused_counts" and "resumed" ({"at","by",
                                 "paused_at"}), GET /api/apps "paused" (since); see [Pausing apps](/guide/pausing)
POST   /api/apps/{id}/resume (deployer): the counts it had, cron entries the pause suspended
                                 run again → {"resumed","counts"}; 409 when not paused, 422 over
                                 the project's quota
POST   /api/apps/{id}/restart (deployer): the running instances' tasks restart in place, no
                                 new job version → {"app","restarted": n}; 409 when paused or
                                 nothing runs (a redeploy is PATCH {"restarted": …})
POST   /api/apps/bulk[?override_freeze=true]  {"ids":[…] (≤ 50),"action": redeploy|restart|
                                 pause|resume|scale|env_set|env_unset,"counts":{service: n},
                                 "env":{K: V},"keys":[K],"suspend_cron"}: each app through its
                                 own route as you (role, approvals, freezes, policies, audit per
                                 app) → {"action","results":[{"id","status" (done|pending
                                 approval|skipped|failed),"code","error","approval"}],"summary"};
                                 see [Bulk actions](/guide/bulk-actions)
GET|POST /wake/_domain/{path}  for the edge, no auth: the page a sleeping or paused service's
                                 domain shows; the Host picks the service, a sleeping one wakes
                                 ([Sleeping apps](/guide/sleeping))
GET    /_flotila/auth/check|start|callback|logout   sign-in at the edge (no token; the
                                 edge and the browser use them, see
                                 [Edge](/guide/edge#sign-in-with-flotila)): check answers 200 with
                                 X-Flotila-User, 302 to start or 401/403; start (flotila's domain,
                                 ?d=<domain>&rd=<path>, needs a session) → callback on the domain
                                 with a one-minute code → cookie flotila_sso
PUT    /api/apps/{id}/canary/weight   {"service","weight":0-100}: its share of the traffic until
                                 promote or abort, no new version (deployer)
GET    /api/access               just-in-time access: {"requests":[{"id","kind","user","project","role",
                                 "hours","target","environment","minutes","reason","break_glass","status","state" (status, or
                                 expired),"created","decided_by","decided","note","until",
                                 "revoked_by","revoked","can_decide"}],"elevations":[…]}: your
                                 own requests and those you may decide, newest first (see
                                 [Just-in-time access](/guide/access))
POST   /api/access               {"project","role":"deployer|admin","hours","reason",
                                 "break_glass"} → 201 the request (approved at once with
                                 break_glass where the project allows it); 404 for a project
                                 you do not see, 422 without the project's access policy, over
                                 max_hours or for a role you have, 409 with one pending.
                                 {"kind":"session","target":"<app or database ID>","minutes",
                                 "reason","break_glass"}: a grant for terminals, file copies,
                                 proxies and console writes in one app or database of a
                                 protected environment whose project sets
                                 terminal.require_approval (15 min up to max_minutes, default
                                 4 h; break glass where the access policy allows it); 422 when
                                 no approval is needed there, 409 with one pending or in force
POST   /api/access/{id}/{action} approve or reject ({"note"}: an admin of the project without
                                 elevations, or the approvers team; not the requester), revoke
                                 (in force: a decider or the requester), cancel (the
                                 requester's pending one) → the request
GET    /api/approvals            changes waiting in protected environments and those decided in
                                 the last 30 days (?status=pending&project=&target=), newest
                                 first; never the request body (see [Deploy approvals](/guide/approvals))
GET    /api/approvals/{id}       one: {"id","project","environment","kind","target","action",
                                 "summary","fields","requested_by","requested","status","expires",
                                 "decided_by","decided","comment","error","approvers","stale",
                                 "approvals":[{"user","at","comment"}],"required","missing"};
                                 stale: the target changed since the request; missing: approvals
                                 still needed
GET    /api/approvals/{id}/diff  a waiting change to an app or a pushed build: {"changes",
                                 "commits"} as in /api/apps/{id}/deploys/diff
POST   /api/approvals/{id}/approve  {"comment","force"}: apply it as it was asked for → {"approval",
                                 "result"} (an admin of the project or a member of the approvers
                                 team, not who asked; the change's status code when it fails);
                                 a stale one answers 409 {"error","stale":true} unless force.
                                 Below the environment's required count the approval is only
                                 recorded → {"approval","status":"partially approved","approvals",
                                 "required","missing","message"}; the one that reaches it applies
                                 the change as that approver (stale/force checked then); the same
                                 user twice answers 409
POST   /api/approvals/{id}/reject   {"comment"}: drop it (approvers), or withdraw it (who asked)
                                 A deployer's write in a protected environment (PUT/PATCH/DELETE
                                 app, PUT database, env groups, rollouts, release retry, build
                                 deploy) answers 202 {"approval","status":"pending approval",
                                 "message"}; uploads (deploy -dir) answer 403; a pushed build
                                 there waits as an approval (kind build, requested_by "git push").
                                 During a deploy freeze these writes answer 423 {"error","frozen"}
                                 (held instead in a protected environment); an admin of the
                                 project adds ?override_freeze=true (recorded in the audit log)
GET    /api/rollouts             newest first; GET /api/rollouts/{id}: targets with batch and status
POST   /api/rollouts             {"selector","patch","first_batch","batch_size","wait_seconds",
                                 "backup","dry_run"} (deployer), see [Rollouts](/guide/rollouts)
POST   /api/rollouts/{id}/pause|resume|abort
PATCH  /api/apps/{id}            change part of an app and deploy (JSON merge patch); "services"
                                 merges per name (null removes, new name adds), "env" per key:
                                 {"services":{"worker":{"count":4}}}
                                 {"image":"acme/web:1.5","env":{"FEATURE_X":"on","OLD":null}}
                                 a field the app, a service or a cron entry does not have is 422
                                 {"env_restore":N}: the env of history version N (not with "env")
                                 {"addons":[…]} replaces the whole list of links: the UI's
                                 "Link to apps"/"Link an app" read the app, append the link and
                                 send it with If-Match (one PATCH per app, guide/databases)
                                 {"env_import":{"dotenv":"A=1\n…","remove_missing":false}}: set what a
                                 .env file says, one env change (not with "env"); 422 with its errors
                                 by line; remove_missing also removes the keys it lacks;
                                 "service":"worker" imports into that service's own env
                                 {"services":{"worker":{"env":{"QUEUE":"low","OLD":null}}}}: a
                                 service's own env, per key like "env"
                                 {"env_rotate":{"keys":["API_KEY"],"service"?,"format"?}}: new
                                 generated values of the same shape, one env change (not with
                                 "env", "env_restore", "env_import" or "services")
POST   /api/apps/{id}/env/rotate  {"keys":["API_KEY"],"service"?:"worker","format"?:"hex:64"}
                                 (deployer, `env` scope, re-auth): = PATCH {"env_rotate":…}, so
                                 approvals (202), freezes (423) and policies apply; each key gets a
                                 new random value: its length, alphabet (hex, HEX, digits, alnum,
                                 base64, base64url, uuid) and a prefix like "sk_" inferred from the
                                 current value, or "format" "<alphabet>[:<length>]"; 422 naming
                                 each refused key and why (a reference, an external secret, a
                                 sealed value, a key or certificate, a provider's credential
                                 without "format", a shape it cannot tell, not set); → as PUT,
                                 never the values; the history version has "rotated", the event
                                 log `secret_rotated`; ?dry_run=true reviews it like a PATCH; see
                                 [Rotate a secret](/guide/env#rotate-a-secret)
GET    /api/apps/{id}/env/history  env versions, newest first (the last 30): {"version","time","by",
                                 "added","changed","removed","keys","restored","rotated"}; never
                                 values; a service's own keys as "<service>:<KEY>"
GET    /api/apps/{id}/notes    the app's note (viewer): {"kind":"app","id","text" (Markdown),
                                 "version" (0: none yet),"by","updated","history" [{"version",
                                 "by","updated","bytes"}] (the previous 10, newest first)}; see
                                 [Notes](/guide/ui#notes)
PUT    /api/apps/{id}/notes    {"text","version"} (deployer): saves the next version (an
                                 unchanged text writes nothing); "version" (optional): the
                                 version the edit started from, 409 when the note has moved on;
                                 422: over 32 KiB, control characters or invalid UTF-8
GET    /api/apps/{id}/notes/versions/{n}  a previous version with its "text" (404 when no
                                 longer kept)
GET|PUT /api/addons/{id}/notes, GET /api/addons/{id}/notes/versions/{n}  the same for a database
GET    /api/apps/{id}/env/ages  when each key of the app's own env (and its services', as
                                 "<service>:<KEY>") last changed:
                                 {"max_age_days" (the project's secrets policy; absent: none),
                                 "patterns","keys":[{"key","changed","age_days","estimated"
                                 (no record of a change: at least that old),"secret","stale",
                                 "credential" (the kind of credential the value looks like),
                                 "auto_rotate","next_rotation","rotate_skip","rotate_status" (a
                                 key a scheduled rotation rule covers)}]};
                                 never values; see [Stale secrets](/guide/env#stale-secrets)
GET    /api/apps/{id}/deploys  deploys, newest first (the last 30): {"seq","time","job_version",
                                 "image","build","commit","by" (who saved the change; none for builds
                                 and background work),"current" (the one that runs),"failed","changes" (against the one
                                 before: [{path,kind: added|removed|changed,from,to}]; env.*
                                 without values)}; see [Deploy history](/guide/concepts#deploy-history)
GET    /api/apps/{id}/undo     whether the last change can be undone: {"available","code" (why not:
                                 none|changed_since|nothing|build|env_gone|file_gone),"reason",
                                 "action" (patch|pause|resume),"reverts" (the newest deploy),"to"
                                 (the deploy whose settings come back),"changes" [{path,kind,from,
                                 to}] (env.* without values),"etag"}; see [Undo](/guide/concepts#undo-the-last-change)
POST   /api/apps/{id}/undo     {"etag"} (or If-Match: the ETag seen after the change; none: as it is
                                 now) → {"app","action","status" (undone|pending approval),
                                 "approval","reverts","to","changes","etag","warnings"}: a PATCH of
                                 what the change replaced through the same gates as PATCH, as the
                                 caller, check-and-set; 412 etag_mismatch when the app changed
                                 since, 409 {"error","code"} when nothing can be undone;
                                 ?override_freeze=true like PATCH
GET    /api/apps/{id}/deploys/diff  ?from=&to= (seq; to: the latest, from: the one before):
                                 {"from","to","changes","commits":{"available","reason","back"
                                 (to is older: the commits are undone),"commits" [{sha,message,
                                 author,time,url}],"total","url"}} through the repository's
                                 connection
GET    /api/apps/{id}/deploys/{seq}/notes  the deploy's release notes: {"seq","text" (the own
                                 text, else the generated),"generated" (Markdown: commits since the
                                 deploy before grouped as Features/Fixes/Other with authors, then the
                                 settings it changed by path, env keys by name, never values),
                                 "custom","by","updated"}; see [Release notes](/guide/concepts#release-notes)
PUT    /api/apps/{id}/deploys/{seq}/notes  {"text"}: the deploy's own release notes (Markdown, at
                                 most 8 KiB, deployer); an empty text removes them (generated again)
DELETE /api/apps/{id}           If-Match like PUT (412); 204; a git app that others follow (source.from_app) answers 200
                                 {"app","warnings":[...]}: its followers are detached (image apps
                                 that keep the image they run). In a project with trash_days the
                                 app is stopped and moved to the trash (header X-Flotila-Trash: the
                                 purge time); ?purge=true skips it (admin of the project); 409
                                 when it is in the trash already. See [Trash](/guide/trash)
GET    /api/apps/{id}/cron     cron entries with next run and recent runs, see [Cron jobs](/guide/cron)
                                 (entries with `after` run after other entries: [chains](/guide/cron#chains-run-an-entry-after-another))
GET    /api/apps/{id}/cron/{name}/runs[?limit=50&status=failed]   the entry's recorded runs of
                                 30 days, newest first: {"name","since","max_duration","grace",
                                 "stats":{"runs","succeeded","failed","avg_seconds","max_seconds",
                                 "slow"},"runs":[{"id","started","finished","status","exit_code",
                                 "alloc","error","log","after":{"entry","run"}}]} (limit 1-150;
                                 scope logs; after: the upstream run of a chain); see
                                 [Cron jobs](/guide/cron#run-history)
POST   /api/apps/{id}/cron/{name}/run   start a cron run now (deployer)
GET    /api/apps/{id}/release  the release command's latest run: {"command","image","released",
                                 "status":"none|running|succeeded|failed","pending","attempt",
                                 "alloc","started","finished","error","waiting"} ("waiting":
                                 linked databases not up yet; the release starts after them); see
                                 [Release command](/guide/concepts#release-command)
POST   /api/apps/{id}/release  run the failed release of the current image again (deployer);
                                 409 while it runs or waits for its databases
GET    /api/apps/{id}/runs     one-off runs, newest first: [{"id","job","command","interactive",
                                 "user","image","status":"pending|running|succeeded|failed|stopped",
                                 "exit_code","error","alloc","created","started","finished",
                                 "deadline"}]; finished ones are kept for an hour. See
                                 [One-off runs](/guide/concepts#one-off-runs)
POST   /api/apps/{id}/runs     {"command":["bin/rails","db:seed"],"interactive":false,
                                 "timeout_seconds":3600} (deployer; 60 to 86400, default 3600;
                                 409 with 5 active runs) → the run
GET    /api/apps/{id}/runs/{run}   one run (its id or job)
DELETE /api/apps/{id}/runs/{run}   stop and remove it (deployer)
GET    /api/apps/{id}/status   allocations + health: [{"id","node","status","version","healthy",
                                 "service","tasks":{"<sidecar>":"pending|running|dead|failed"}}]
                                 (tasks: the service's sidecar, init and post_stop tasks)
POST   /api/apps/{id}/build    {"ref": "...", "no_cache": true} both optional: ref defaults to
                                 source.ref, no_cache rebuilds without importing the build cache
                                 (it still exports a fresh one; builds list "cache": registry,
                                 fresh or off; source.cache: false turns it off) (409 for an app with
                                 "source":{"upload":true}: no repository, built only from
                                 uploads; saving one before its first upload answers
                                 {"app","waiting":"upload"})
GET    /api/apps/{id}/hooks    deploy hooks [{"id","app","name","created","by","tags","signed",
                                 "last_used","last_action","last_status","last_error",
                                 "last_source":"api|dockerhub|github|harbor|quay|generic"}]
POST   /api/apps/{id}/hooks    {"name","tags":["v*"],"secret"} (deployer; tags and secret
                                 optional) → {"hook","token","url"}: the token only now. tags: at
                                 most 10 globs a deployed tag must match; secret: 16-256
                                 characters without spaces, never returned ("signed": true)
PATCH  /api/apps/{id}/hooks/{name}  {"tags","secret"} (deployer; each optional, "secret": ""
                                 removes it) → the hook; the URL stays
                                 {"app","waiting":"upload"}; 409 for a follower,
                                 "source":{"from_app":"<app id>"}: it deploys that app's builds)
GET    /api/apps/{id}/hooks    deploy hooks [{"id","app","name","created","by","last_used",
                                 "last_action","last_status","last_error"}]
POST   /api/apps/{id}/hooks    {"name"} (deployer) → {"hook","token","url"}: the token only now
DELETE /api/apps/{id}/hooks/{name}  (deployer; name or id)
GET    /api/apps/{id}/scheduled  scheduled deploys, by time: [{"id","app","project","environment",
                                 "at","redeploy","summary" (what the patch changes, env keys only),
                                 "note","by","by_user","role","created","status":"pending|running|
                                 done|failed|cancelled","attempts","waiting" (why a due one waits:
                                 a freeze),"finished","code" (the PATCH's status),"error","approval"
                                 (held in a protected environment),"cancelled_by"}]; never the patch
POST   /api/apps/{id}/scheduled  {"at": RFC 3339 (in the future, at most 30 days ahead),"patch": the
                                 body of PATCH /api/apps/{id} (at most 32 KiB) | "redeploy": true,
                                 "note"} (deployer) → 201 the record; at most 20 pending per app.
                                 It runs as its creator with the lower of their project role then
                                 and now; see [Scheduled deploys](/guide/scheduled-deploys)
DELETE /api/apps/{id}/scheduled/{sid}  (deployer) a pending one → 200 cancelled (listed 30
                                 days); a finished one → 204 removed; 409 while running
GET    /api/projects/{p}/badges  status badges (admin of the project): [{"id","project","kind",
                                 "target","metric","label","created","by","value","color"}] (value
                                 and color: what it shows now; never the URL)
POST   /api/projects/{p}/badges  {"kind":"app|check|page","target":app ID|check ID|status page name
                                 (in the project),"metric","label"} (admin) → {"badge","url"}: the
                                 URL only now. metric: app status|version, check 30d|7d|90d|24h|
                                 status, page status (default the first); label default generic
DELETE /api/projects/{p}/badges/{id}  revoke (admin); the URL turns grey
POST   /api/shares               {"kind":"logs|trace|deploy|error","project","title","expires_in":
                                 1h-7d (default 24h),"members_only" (default true),"query" (logs:
                                 environment, app, service, level, q, trace, range, before, after,
                                 limit <= 1000),"trace_id","start" (trace),"app" (app ID),"from",
                                 "to" (deploy),"group" (error)} (deployer of the project) → {"share",
                                 "path":"/s/<token>","url","truncated"}: the link only now. The
                                 snapshot is made by the live views as the caller, masked; 422
                                 {"code":"public_shares_off"} for a public one while the hardening
                                 setting is off; at most 200 live shares and 12 MiB of stored
                                 snapshots per project; 423 while a lockdown covers the project or
                                 it is archived (cluster admins excepted); share_created event. See [Share links](/guide/ui#share-links)
GET    /api/shares               the caller's own shares: {"shares":[{"id","kind","project","app",
                                 "title","members_only","created","expires","by","views",
                                 "last_view","size","chunks","expired","public"}],"public_allowed"}
DELETE /api/shares/{id}          revoke (its maker, or the project's admin); share_revoked event
GET    /api/projects/{p}/shares  every share link of the project (admin), as GET /api/shares
GET    /api/projects/{p}/trash   deleted apps and databases (deployer): {"trash_days","items":
                                 [{"id","kind":"app|addon","project","environment","name","deleted",
                                 "deleted_by","expires","purge_data","status":"trashed|restoring|
                                 purging|failed","error","image","domains" (apps),"addon_kind",
                                 "version" (databases)}]}, newest first; see [Trash](/guide/trash)
POST   /api/projects/{p}/trash/{id}/restore  (admin) put it back and save it again → {"id","kind",
                                 "restored":true}; 409: a route, domain or edge port taken, a linked
                                 database not live, the environment gone, the name in use; 422:
                                 the quota or the save refused it (it stays in the trash)
DELETE /api/projects/{p}/trash/{id}  purge it now (admin); ?purge_data=true the volumes too
GET    /api/projects/{p}/certificates  uploaded TLS certificates (admin of the project):
                                 [{"id","project","domains","subject","issuer","sans","not_before",
                                 "not_after","fingerprint" (SHA-256 of the leaf, hex),"key_type",
                                 "chain","self_signed","trusted","slot","size","created","by",
                                 "days_left","status":"ok|expiring|expired","serves" (sites the
                                 edge serves it for now),"shadowed" (its names a certificate that
                                 expires later serves)}]; never the key or the PEM
POST   /api/projects/{p}/certificates  {"certificate": PEM chain (leaf first, each signed by the
                                 next),"key": unencrypted PEM key (RSA >= 2048, ECDSA, Ed25519),
                                 "domains": names or *.names (default: the certificate's own)}
                                 (admin) → the certificate. 422: the key does not match, the chain
                                 is out of order, a domain is not covered by its DNS names, it
                                 expired, over 16 KiB, a domain not verified for the project
                                 (domain verification on) or served by another project, no room
                                 (16 certificates, 56 KiB in all); 409: another project's
                                 certificate has the name. See [Own certificates](/guide/edge#own-certificates)
DELETE /api/projects/{p}/certificates/{id}  remove (admin): its sites go back to ACME
GET    /s/{token}              a share link's read-only page (?format=json: {"title","kind",
                                 "project","created","expires","by","snapshot"}); members-only (or
                                 public while public_shares is off): a session or token of a member
                                 of the project, else a redirect to sign in (JSON: 401); unknown,
                                 expired, revoked or not yours: 404. Referrer-Policy no-referrer,
                                 no-store; see [Share links](/guide/ui#share-links)
GET    /badge/{token}[.svg]    no sign-in (the token is the secret): a shields-style SVG with the
                                 badge's label and value, Cache-Control max-age=60; revoked or
                                 unknown tokens: the same grey "badge: unknown" with 404, see
                                 [Status badges](/guide/badges)
POST   /hooks/deploy/{token}   no sign-in (the token is the secret): ?tag= (image apps) or ?ref=
                                 (git apps), or a JSON body {"tag"} / {"ref"}; without either an
                                 image app is redeployed ("restarted" set), a git app built →
                                 {"app","hook","action":"deploy|redeploy|build","image","build_id",
                                 "approval","source","reason","error"} with the API's status (202
                                 approval, 423 freeze, 422 policy); 404 for an unknown token.
                                 Also a registry's push webhook (body up to 1 MiB): Docker Hub,
                                 GitHub package/registry_package events (X-GitHub-Event), Harbor
                                 PUSH_ARTIFACT, Quay, generic {"image","tag"|"digest"}: the
                                 repository must be the app's image's (else 422), the first tag
                                 the hook's tags take is deployed; other events and filtered tags
                                 → 200 "action":"ignored" with "reason". A hook with a secret
                                 takes only calls with X-Hub-Signature-256 (HMAC-SHA256 of the
                                 body) or Authorization: [Bearer ]<secret>, else 401. See
                                 [Registry webhooks](/guide/ci#registry-webhooks)
POST   /api/apps/{id}/source   body: a tar.gz of the build context (at most 100 MiB) → build it
                                 instead of the repository (deployer; git apps): {"app",
                                 "build_id","ref":"upload:<sha256 prefix>"}. See
                                 [From a local directory](/guide/builds#from-a-local-directory)
GET    /api/sources/{token}    the upload, for its build job (the one-time token is the
                                 credential; served once)
GET    /api/apps/{id}/metrics  per running instance: cpu_mhz, mem_bytes and their limits
GET    /api/apps/{id}/verification  the latest deploy verification: {"version","status"
                                 (waiting|verifying|passed|failed|rolled_back|superseded|skipped),
                                 "reason","services":[{"name","rounds","failed","last","last_ok",
                                 "requests","alerts","alerts_until"}],"rolled_back_to","alert"
                                 (the alert that failed it: verify.alerts)}; see [Deploy verification](/guide/verification)
GET    /api/apps/{id}/metrics/history?range=1h  charts over 1h, 6h, 24h, 7d or 15d:
                                 {"range","start","end","step","charts":[{"key","title",
                                 "unit","series":[{"name","points":[[unix s, value]]}],
                                 "error"?}]}; one series per service; keys cpu, memory,
                                 instances, restarts, and requests, errors, latency,
                                 traffic_out, traffic_in for services with domains;
                                 503 without the autoscaler's Prometheus. See
                                 [Metrics history](/guide/ui#metrics-history)
GET    /api/apps/{id}/markers?from=&to=  deploy markers in a chart's window (unix seconds or
                                 RFC 3339; default the last 24 hours, at most 31 days):
                                 {"from","to","markers":[{"time","kind","by"?,"version"?,
                                 "image"?,"commit"?,"detail"?}],"truncated"?} oldest first,
                                 the newest 200; kind deploy | rollback | restart | scale |
                                 pause | resume | sleep | wake | failed. See
                                 [Deploy markers](/guide/ui#deploy-markers)
GET    /api/apps/{id}/activity?before=&limit=&kinds=  the app's timeline, newest first:
                                 {"items":[{"key","time","kind","group","title","detail"?,
                                 "by"?,"version"?,"image"?,"commit"?,"changes"?,
                                 "changes_more"?,"added"?,"changed"?,"removed"?,
                                 "resolved"?,"link"?}],"next"?,"groups"}; from deploy
                                 records (with the settings that changed), env history (key
                                 names only), incidents and the event log; limit 1-200
                                 (default 50), kinds a comma list of deploy, build, env,
                                 scale, restart, alert, incident, approval, cron, notes,
                                 other; before = the previous page's next. See
                                 [Activity](/guide/ui#activity)
GET    /api/apps/{id}/errors?status=open  the app's error groups from central logs and
                                 OpenTelemetry exception events, newest
                                 last seen first: {"available","reason"?,"groups":[{"id",
                                 "app","service","type"?,"title","culprit"?,"sources":
                                 ["logs"|"traces"],"first_seen",
                                 "last_seen","count","hourly":[168 counts, oldest first],
                                 "first_deploy"?:{"seq","job_version","image"},"status",
                                 "status_by"?,"status_at"?,"new_at","regression"?,
                                 "regressions"?,"new","logs_url","trace_url"?}],"counts":
                                 {"open","resolved","ignored"},"max"}; status open
                                 (default), resolved, ignored or all; no samples here (scope
                                 logs). See [Error tracking](/guide/logs#error-tracking)
GET    /api/apps/{id}/errors/{group}  one group with its latest occurrence ("sample",
                                 masked like other output, "sample_time", "sample_alloc",
                                 "sample_trace"?); 404 for another app's or none
POST   /api/apps/{id}/errors/{group}  {"action":"resolve|ignore|reopen"} (deployer): a
                                 resolved group seen again opens as a regression and raises
                                 error_new; an ignored one raises nothing
GET    /api/apps/{id}/metrics/custom/names  the app's own metrics: {"names":[…] (series of the
                                 last day; up and scrape_* left out),"targets":[{"service",
                                 "instance","up"}],"services":[services with metrics]}; 503
                                 without the autoscaler's Prometheus. See
                                 [Custom app metrics](/guide/app-metrics)
GET    /api/apps/{id}/metrics/custom/labels?metric=x  {"metric","series","labels":[{"name",
                                 "values":[…]}]} of the metric's series in the last hour
                                 (flotila_*, job and instance left out; 50 values a label)
GET    /api/apps/{id}/metrics/custom/query?range=1h&metric=x&func=rate  one chart of the
                                 app's series, in the metrics history's format; also
                                 quantile (histogram_quantile), window_seconds (60-86400),
                                 service, by (a label), label=name=value (repeated) and
                                 unit; 422 for anything else. The query always selects
                                 flotila_app="{id}"
GET    /api/apps/{id}/metrics/custom?range=1h  the saved charts with their data:
                                 {"saved":[{"id","title","unit","query":{"metric","func",
                                 "quantile","window_seconds","service","labels","by"},
                                 "saved","by"}],"range","start","end","step","charts":[…
                                 key = the chart's id]}
PUT    /api/apps/{id}/metrics/custom/charts  {"charts":[{"id"?,"title"?,"unit"?,"query":{…}}]}
                                 replaces the saved charts (deployer; at most 20; a
                                 missing id is made, a missing title describes the query)
GET    /api/apps/{id}/rightsizing?range=7d  the app's services: {"range","services":[{"service",
                                 "count","cpu","memory":{"reserved","busy","peak","suggested",
                                 "reserved_max","suggested_max" (memory_max_mb, a service
                                 that bursts),"verdict","reason"},"oom_kills","throttled",
                                 "hours","verdict","current_preset","preset" (the nearest size preset
                                 that holds the suggestion)}],"savings":{"cpu","memory_mb"} (reserved)}; verdict under, over, ok or
                                 unknown; apply with PATCH. A service with auto_size
                                 ({min_memory_mb,max_memory_mb,min_cpu,max_cpu}) adjusts itself:
                                 auto_size, auto_state. See [Right-sizing](/guide/rightsizing)
GET    /api/apps/{id}/slo      services with objectives: {"services":[{"service","window","slo",
                                 "objectives":[{"kind","objective","target","good","requests",
                                 "budget_left","burn":{"5m","30m","1h","6h"},"exhausted",
                                 "fast_burn","slow_burn","budget_lasts"}],"history":[{"t","kind",
                                 "burn"}]}]}; see [Service level objectives](/guide/slo)
GET    /api/apps/{id}/scaling  autoscaled services: desired, running, last scaling events, a metric target's current
                                 value per instance (metric: value, total, error, query; see [App autoscaling](/guide/app-autoscaling))
GET    /api/apps/{id}/logs     ?alloc=<id>&tail=<bytes>&follow=true; text/plain, stdout+stderr;
                                 ?run=<cron run id> reads a cron run's instance;
                                 ?release=true the release run's (alloc from GET …/release);
                                 ?run=<job> a one-off run's (alloc optional);
                                 &task=<name> a sidecar, init or post_stop task of the
                                 instance's service (404 when it has none; default the app's)
DELETE /api/apps/{id}?purge_data=true   also delete the app's volumes (else kept)
DELETE /api/apps/{id}|/api/addons/{id}|/api/projects/{project}[/environments/{env}]?dry_run=true
                                 what the delete would break, deleting nothing (not audited, no
                                 step-up re-authentication or two-person hold; the delete's role):
                                 200 {"dry_run":true,"kind","id","refused","trash":{"days","until"},
                                 "dependents":[{"kind":"app"|"path_route"|"addon"|"dashboard"|
                                 "check"|"status_page"|"alert_rule"|"pipeline"|"gitops","id",
                                 "detail"}],"contents":[{"kind","id"}],"addons":
                                 [ids: the ones only this app uses, kept by its delete],"destroyed":[...],"kept":
                                 [...],"cost":{"monthly","currency"},"confirm","approval","freeze"}
                                 ([Impact preview](/guide/trash#before-you-delete-impact-preview))
GET    /api/apps/{id}/exec?alloc=<id>   websocket: interactive shell (deployer; dbs: admin).
                                 Binary frames = terminal bytes, text = {"resize":{cols,rows}} up,
                                 {"exit":n} / {"error":"…"} down. Cookie (same origin only) or
                                 subprotocol "bearer.<token>" next to "flotila".
                                 ?run=<job> of an interactive one-off run runs its command
                                 instead of a shell (no alloc) and removes the run afterwards;
                                 &task=<name> a shell in a running sidecar of the service;
                                 ?cmd=<word>&cmd=<word> runs that command instead of a shell
                                 (answered with the header X-Flotila-Command: 1; its text is in
                                 the audit log), &tty=false without a terminal: stderr comes as
                                 {"stderr":"<base64>"}, {"eof":true} up ends its stdin
                                 A recorded session first gets {"recording":"<id>"} down; 412
                                 when the project requires recording and it cannot be recorded
                                 ([Terminal recording](/guide/terminal-recording)).
                                 Reason: header X-Flotila-Reason (X-Flotila-Reason-Base64:
                                 base64url, for browsers), or the subprotocol
                                 "reason.<base64url>" (3-500 characters, 422 otherwise); 428
                                 code reason_required when the project's terminal.require_reason
                                 is on and none is given; 403 code approval_required
                                 ({"target","max_minutes","request"}) in a protected environment
                                 with terminal.require_approval and no grant in force. The same
                                 for files, files/stat, proxy and console writes (POST …/query
                                 with "write")
GET    /api/apps/{id}/session-access   what a session there needs: {"require_reason",
                                 "require_recording","require_approval","protected",
                                 "environment","min_minutes","max_minutes","break_glass",
                                 "grant":{"id","until","reason","decided_by"},"request":{"id",
                                 "created","minutes","reason"}} (deployer; the caller's own)
GET    /api/addons/{id}/session-access   the same for a database
GET    /api/apps/{id}/files?path=/abs[&service=&alloc=&max=]   the path (file or directory)
                                 as a tar stream (application/x-tar) whose top entry is its
                                 base name, through exec without a terminal (deployer; dbs:
                                 admin, the primary). Headers X-Flotila-Type (dir|file),
                                 X-Flotila-Size (an estimate), X-Flotila-Alloc; errors after
                                 the stream began in the trailer X-Flotila-Error (+
                                 X-Flotila-Bytes). max: bytes, default 1 GiB (413 above it);
                                 404 no such path, 422 tar not found in the container, 412
                                 when recording is required and not possible
PUT    /api/apps/{id}/files?path=/dir[&service=&alloc=&max=]   body: a tar stream, extracted
                                 into the directory (created when missing): {"path","alloc",
                                 "entries","bytes"}. Files, directories, symlinks and hard
                                 links only; absolute names, "..", entries through a symlink
                                 of the archive: 422 (the copy stops there). A file_copy event
                                 records who, where, the path and the bytes ([flotila cp](/guide/cli#copying-files))
GET    /api/apps/{id}/files/stat?path=[&service=&alloc=]   {"path","exists","type","size","alloc"};
                                 apps also take &task=<sidecar> (without service: the service
                                 it belongs to)
GET    /api/addons/{id}/exec        a shell or ?cmd= in the database's primary, or in
                                 ?alloc= (admin), as for apps
GET|PUT /api/addons/{id}/files      file copy from or into the database's primary (admin), as for apps
GET    /api/addons/{id}/files/stat  the same probe for a database
GET    /api/recordings?project=&user=  terminal sessions and file copies of the retention, newest first
                                 (admin): {"recordings":[{id,time,user,project,target,
                                 duration_s,detail}],"retention_days"}; id "" = not recorded
GET    /api/recordings/{id}      the recording as asciicast v2 (application/x-asciicast;
                                 admin); 410 when older than the retention
GET    /api/recordings/settings  {"retention_days","recording","recording_error"} (admin)
PUT    /api/recordings/settings  {"retention_days": 1-3650} (admin)
GET    /api/addons/{id}/proxy       websocket: a TCP tunnel to the database (deployer): binary
                                 frames are the bytes either way, a text {"error":"…"} ends it
                                 (closed after 30 min idle). ?member=N another member (default
                                 the primary), ?pool=true the pooler, ?management=true a rabbitmq
                                 service's management API and UI, ?grpc=true a qdrant
                                 service's gRPC API, ?native=true a clickhouse service's native
                                 TCP protocol (422 for other kinds), ?alloc=<id> one instance;
                                 redpanda: the broker's proxy listener, which advertises
                                 127.0.0.1:9092 (the tunnel's local end must be that port)
GET    /api/apps/{id}/proxy      the same to an app's service (?service=, default the first
                                 with a port); `flotila proxy` (docs/guide/cli)
GET    /api/notifications        channels (secrets hidden) + event names + template_fields/template_functions (admin)
PUT    /api/notifications/{name} {"kind":"slack","url":"…","events":["deploy_failed","service_down"],"projects":["shop"]}
                                 kinds: slack, discord, teams, webhook ("url"); telegram ("token","chat");
                                 email ("host","port","tls":"starttls"|"tls"|"none","user","password",
                                 "from","to":[…]); ntfy ("url" server, default https://ntfy.sh, "topic",
                                 optional "token"); pagerduty ("token": Events API v2 routing key);
                                 mattermost, googlechat ("url": https incoming webhook); gotify ("url"
                                 server: https, or http on a private address, "token": app token);
                                 pushover ("token": app API token, "user": user/group key, "retry" 30-10800
                                 default 60, "expire" up to 10800 default 3600: emergency repeats);
                                 matrix ("url" homeserver: https, or http on a private address, "chat":
                                 room ID !…:server, "token": access token); opsgenie ("token": API
                                 integration key, "region": "us" (default) | "eu"; omitted keeps it).
                                 slack interactivity: "signing_secret" (the Slack app's; buttons on
                                 approvals and on-call pages), "bot_token" (xoxb-, users:read.email)
                                 and "email_match" (SSO email matching), both secrets write-only,
                                 "remove_interactivity": true drops them; GET shows "interactive",
                                 "interaction_path" (/hooks/slack/{name}), "has_bot_token", "email_match"
                                 url (except ntfy's, gotify's and matrix's), token and password are write-only: omitted keeps them
                                 "templates": {"default"|<event>: "text/template"} message templates (up to 20, 4 KiB
                                 each, 40 KiB together JSON-encoded, checked against sample data: 422 with the line); omitted keeps them, {} removes
                                 events: see GET; alerts (node_down, service_down, crash_loop, memory_high,
                                 disk_high) are also sent when they clear (webhook: "resolved": true)
DELETE /api/notifications/{name}
POST   /api/notifications/{name}/test   send a test message now (through the "default" template if set)
POST   /api/notifications/{name}/preview  {"event":"deploy_failed"|"default"|…,"template":"…" (unsaved; omitted =
                                 the stored one),"kind":"slack" (a channel not saved yet),"send":false} →
                                 {event,kind,text,title,body,templated,error} rendered with sample data, never
                                 sent unless "send":true (a saved channel, as a test message, one per channel
                                 every 10 s, else 429); see [Message templates](/guide/notifications#message-templates)
GET    /api/pricing              {"pricing":{currency,cpu_ghz_month,memory_gb_month,volume_gb_month,
                                 volume_size_gb,gpu_hour,node:{name,monthly,cpu_ghz,memory_gb}}} or null
                                 (gpu_hour: per GPU and hour, 730 hours a month; costs then
                                 carry "gpus" in reserved and cost)
PUT    /api/pricing              the cluster's prices for cost estimates; "node" derives the CPU and
                                 memory prices from a server's monthly price (admin); see
                                 [Cost estimates](/guide/costs)
DELETE /api/pricing              remove the prices (admin)
GET    /api/size-presets?project=  the size presets offered (a project's with its overrides and allow
                                 list): {"presets":[{name,cpu,memory_mb,memory_max_mb,monthly (with
                                 prices),fits (instances the project's quota still has room for, -1
                                 no limit)}],"currency","defaults" (none stored),"memory_oversubscription",
                                 "quota","used"}; cluster admins (not limited to projects) also get
                                 "record" (with every project's overrides); see
                                 [Size presets](/guide/concepts#size-presets)
PUT    /api/size-presets          {"presets":[{name,cpu,memory_mb,memory_max_mb}],"projects":{project:
                                 {"allow":[names],"presets":[...]}},"version"}: the cluster's presets and
                                 each project's overrides (cluster admins only, 403 for admins limited to
                                 projects); "version" from the GET's record, 409 when it changed since;
                                 apps and databases keep numbers
DELETE /api/size-presets          back to the defaults xs-xl (cluster admins only)
GET    /api/domain-settings      {"require","free_suffixes","since","by"}: domain verification
PUT    /api/domain-settings      {"require","free_suffixes"} (admin); turning require on records the
                                 domains in use as grandfathered claims; see
                                 [Custom domains](/guide/domains)
GET    /api/cluster/apps-domain  {"domain","since","by","wildcard":"*.<domain>","example",
                                 "edge_dns":{configured,wildcard},"dns":{name,addresses,edge_ips,
                                 status:ok|missing|elsewhere|unknown,finding,checked}} (admin;
                                 ?check=false skips the DNS lookup); see
                                 [The apps domain](/guide/domains#the-apps-domain)
PUT    /api/cluster/apps-domain  {"domain":"apps.example.com","edge_dns":true} (admin): "" turns it
                                 off (names in use stay with their apps); edge_dns adds
                                 *.<domain> to edge DNS's names; 409 while a project claims a
                                 name under it; event apps_domain_changed
GET    /api/projects/{p}/apps-domain?environment=&name=&service=  {"domain","apps_domain"}: the
                                 name the app's service gets under the apps domain (taken: with
                                 a hash of the app), "" when there is none (viewer). A service's
                                 domain "auto" in PUT/PATCH /api/apps asks for it (422 without
                                 an apps domain)
GET    /api/projects/{p}/domains  {"settings","claims":[{domain,status:"pending"|"verified",
                                 grandfathered,created,created_by,verified,checked,error,
                                 record:{type,name,value} (pending),used_by:[app ids],
                                 shared_with}],"unverified_in_use":[names]}
POST   /api/projects/{p}/domains  {"domain"} (example.com or *.example.com) → 201 a pending claim
                                 with the TXT record to create (admin of the project); 409 when
                                 another project verified the same name
POST   /api/projects/{p}/domains/{domain}/verify  looks up the TXT record → the claim, verified
                                 or with "error" saying what was found
DELETE /api/projects/{p}/domains/{domain}  409 while verification is on and an app needs it
GET    /api/projects/{p}/dns     managed DNS records of the project's app domains: {"manage",
                                 "updated","updated_by","available","unavailable" (why edge DNS
                                 cannot manage them),"provider","provider_name","targets":[edge
                                 addresses],"checked","error","names":[{name,apps,managed,
                                 status:ok|pending|waiting|conflict|no_zone|error|removing|off|
                                 unmanaged,reason (unmanaged: not_verified|grandfathered|shared|
                                 wildcard|edge_name|invalid|limit),message,zone,addresses (the
                                 records flotila created),foreign,checked,changed,next}]}; see
                                 [Managed DNS records](/guide/domains#managed-dns-records)
PUT    /api/projects/{p}/dns     {"manage": bool} (admin of the project); 422 without edge DNS;
                                 off: the loop deletes the records flotila created
POST   /api/projects/{p}/dns/sync  reconcile the project's names now (admin of the project;
                                 409 while another sync or pass runs) → the same as GET
GET    /api/alerts               {"kinds":[{kind,title,unit,default_threshold,
                                 default_for_seconds,scoped,metrics,help}],"rules":[…,
                                 "builtin","modified","runbook_default"],"firing":[{key,rule,
                                 kind,name,project,detail,since,silenced,runbook}],"pending":[…],
                                 "silences":[…]} (admin); see [Alerts](/guide/notifications#alerts)
PUT    /api/alerts/rules/{name}  {"kind":"memory_high","threshold":80,"for_seconds":600,
                                 "project":"shop","environment":"production","app":"web",
                                 "channels":["ops-slack"],"disabled":false}; a built-in
                                 rule's name (= its kind) overrides its defaults. Kind log_match
                                 adds "log":{"text","level","service","window_seconds"} (text or
                                 level required; service needs app) and has no built-in rule
                                 Kind volume_high (GB) adds "growth":true: the threshold is
                                 GB a day, not size. Kind metric needs project,
                                 environment and app and adds "metric":{"metric","func",
                                 "quantile","window_seconds","service","labels","by",
                                 "below"}: the app's own metrics, any number as threshold
                                 ([metric rules](/guide/app-metrics#alert-rules))
                                 "channels":["ops-slack"],"disabled":false,"escalation":
                                 "shop--urgent"}; a built-in rule's name (= its kind)
                                 overrides its defaults; escalation: an on-call policy;
                                 "runbook": an http(s) URL or "notes" / "notes#<heading>"
                                 (the firing app's or database's notes), at most 300
                                 characters; empty = the kind's section of
                                 /guide/runbooks ([runbooks](/guide/notifications#runbooks))
DELETE /api/alerts/rules/{name}  delete a rule; a built-in one goes back to its defaults
POST   /api/alerts/silences      {"rule":"disk_high"} or {"key":"<an alert's key>"},
                                 "minutes":60,"reason":"…" → {"id","until",…}
DELETE /api/alerts/silences/{id} end a silence now
GET    /api/oncall/schedules   schedules in the caller's projects, each with "on_call" {user,
                                 source,start,end} and "used_by" (policies)
GET    /api/oncall/schedules/{project}--{name}   one, with "shifts" for ?days= (14, at most 31)
PUT    /api/oncall/schedules/{project}--{name}   {"time_zone","layers":[{name,users,start,
                                 rotation_days,days ["mon"…],from,to ("HH:MM")}],"overrides":
                                 [{user,from,until}]} (the project's admin)
PUT    /api/oncall/schedules/{id}/overrides   {"overrides":[…]} replaces them (deployer)
DELETE /api/oncall/schedules/{id}   (admin) 409 while a policy pages it
GET    /api/oncall/schedules/{id}/calendar.ics   the schedule's shifts as iCalendar
                                 (text/calendar): one VEVENT per shift with somebody on call,
                                 from the past 7 days to 90 days ahead (whole UTC days),
                                 layers and overrides resolved (viewer)
GET    /api/oncall/policies    policies with the "rules" and inbound "endpoints" that use them
PUT    /api/oncall/policies/{project}--{name}   {"levels":[{"delay_minutes","targets":[{"type":
                                 "schedule|user|channel","name"}]}],"repeat":0-5} (admin)
DELETE /api/oncall/policies/{id}   (admin) 409 while an alert rule or endpoint uses it
GET    /api/oncall/incidents   newest first; ?state=open (default: not resolved)|unacknowledged|
                                 acknowledged|resolved|all (?all=true = all), ?project=,
                                 ?days= or ?since=&until= (RFC 3339, by start), ?limit=
                                 (1-500)&offset= (header X-Total-Count: all that match):
                                 {id,project,policy,alert_key,rule,event,name,detail,started,
                                 level,round,next_at,acked,acked_by,resolved,paged,postmortem
                                 (draft|published),log,log_dropped; inbound alerts also
                                 source,severity,url,labels}; log: the timeline [{time,kind
                                 (opened|page|escalated|update|ack|resolved|note|postmortem|""),
                                 text,by,level,target,method,result}]; resolved ones are
                                 kept 90 days, with a postmortem until it is deleted
GET    /api/oncall/incidents/stats   ?days=30 (1-90)&project=: {"days","projects":[{project,
                                 incidents,acknowledged,resolved,open,mtta_s,mttr_s}]} of
                                 the incidents started in the period
GET    /api/oncall/incidents/{id}
POST   /api/oncall/incidents/{id}/ack|resolve   (deployer) 409 when already done
POST   /api/oncall/incidents/{id}/notes   {"text"} (deployer; 1-2000 characters) adds a note
                                 to the timeline → the incident
GET    /api/comments/{kind}/{id}   a comment thread (viewer of the target's project): kind
                                 deploy (id <app>:<seq>), build (<app>:<build>), approval or
                                 incident (its ID) → {kind,id,project,label,link,count,max,
                                 comments:[{id,by,time,edited,text (Markdown),mentions,deleted,
                                 deleted_by,can_edit,can_delete,source}]}, oldest first; an
                                 incident's timeline notes come as read-only entries with
                                 source "timeline"; 404 when the caller cannot see the project;
                                 see [Comments](/guide/ui#comments)
POST   /api/comments/{kind}/{id}   {"text"} (viewer of the project; the deploy record or build
                                 must exist) → 201 the comment; 1 byte to 2 KiB, at most 20
                                 @mentions, 200 comments a thread (409 when full); @user and
                                 @team mentions notify the named users who may see the project
                                 (comment_mention, personal notification preferences, by email
                                 unless subscribed otherwise); events comment_added and
                                 comment_mention
PATCH  /api/comments/{kind}/{id}/{comment}   {"text"} (its author) → the comment with
                                 "edited"; mentions it adds are notified
DELETE /api/comments/{kind}/{id}/{comment}   (its author or an admin of the project) leaves
                                 a stub {id,by,time,deleted,deleted_by}
GET    /api/oncall/incidents/{id}/postmortem   (viewer) {incident,project,summary,impact,
                                 root_cause (Markdown),action_items:[{text,owner,done}],
                                 status (draft|published),author,updated,published:{page,
                                 incident,update,by}}; 404 without one
PUT    /api/oncall/incidents/{id}/postmortem   {"summary","impact","root_cause",
                                 "action_items","status"} (the project's admin; texts up
                                 to 8000 characters, 30 action items; published needs a
                                 summary)
DELETE /api/oncall/incidents/{id}/postmortem   (admin)
POST   /api/oncall/incidents/{id}/postmortem/publish   {"page","incident" ("" = a new
                                 resolved incident with "title","impact"),"message" (default:
                                 the postmortem as plain text)} (admin; a status page of the
                                 same project): marks it published; again to the same
                                 incident rewrites the update → {"postmortem","status_incident"}
GET    /api/oncall/settings    {"public_url","ack_base" (in use: FLOTILA_PUBLIC_URL wins)}
PUT    /api/oncall/settings    {"public_url"} (admin): where acknowledge links point
GET    /api/oncall/inbound     inbound alert endpoints in the caller's projects: {id,project,
                                 name,format,policy,created,by,last_used,last_status,
                                 last_error,recent:[{time,alerts,firing,resolved,dropped,
                                 opened,updated,closed,error,body (first 2 KiB)}]} (5 newest)
PUT    /api/oncall/inbound/{project}--{name}   {"format":"alertmanager|grafana|generic",
                                 "policy":"<policy name or ID in the project>"} (the
                                 project's admin); creating → 201 {"endpoint","token","url"}
                                 (shown once), changing → 200 {"endpoint"} (same token)
DELETE /api/oncall/inbound/{id}   (admin) the URL stops working; open incidents stay
POST   /hooks/alerts/{token}   no sign-in (the token is the secret): an Alertmanager v4,
                                 Grafana or generic payload (at most 1 MiB, 100 alerts per
                                 call, the rest dropped) → 202 {"alerts","firing",
                                 "resolved","dropped"}; incidents are opened and paged after
                                 the answer; 400 unreadable, 413 too big, 503 read-only
GET    /api/me/contacts        the caller's contact methods (URLs and tokens as "url_set")
PUT    /api/me/contacts        [{kind: email|slack|discord|teams|telegram|ntfy|webhook, url,
                                 token,chat,topic,to,via (email: the email channel that
                                 sends)}], at most 5; an omitted url/token keeps the stored one
POST   /api/me/contacts/test   a test page to them → {"errors"}
GET|PUT /api/users/{name}/contacts   the same for a user (admin)
GET    /api/me/oncall/calendar   the caller's on-call calendar feed: {"enabled","created"}
                                 (the URL is shown only when made; 422 for the install token)
POST   /api/me/oncall/calendar   makes the feed URL, replacing (rotating) an earlier one →
                                 {"enabled","created","url"} (shown once)
DELETE /api/me/oncall/calendar   removes it: the URL stops working
GET    /oncall/ical/{token}.ics   public (the token is the secret): the user's own shifts
                                 across the schedules of the projects they see now, as
                                 iCalendar for calendar apps; 404 for an unknown, rotated
                                 or removed token and a deleted or disabled user. See
                                 [Calendar export](/guide/notifications#calendar-export)
GET    /api/me/notifications   the caller's own personal notifications (a user account; 422
                                 for the install token): {"subscriptions":[{"project" (* = all),
                                 "events","only_mine","via"}],"quiet":{"from","to","time_zone"},
                                 "events" (what may be subscribed to, "alerts" = every alert
                                 kind),"contacts" (kinds of the caller's contact methods),
                                 "email" (true: "email" reaches the caller)}
PUT    /api/me/notifications   {"subscriptions","quiet"}: at most 20; via email|contacts|
                                 contact-<n> (default email); only projects the caller sees;
                                 no quiet = none; empty removes them; 422 invalid. Own only:
                                 no admin route for another user's. See [Personal
                                 notifications](/guide/notifications#personal-notifications)
GET    /api/todo[?refresh=true]  what the caller should act on, worst first:
                                 {"checked","items":[{"id","kind" (health | waiting | alert | move |
                                 addon_update | template_update | size | oversized | stale_secrets),"level" (fail |
                                 warn | info),"title","detail","project","link" (#/... page),
                                 "button","docs","fix" ({"app","label","action": patch | undo,
                                 "patch"}: send it to PATCH /api/apps/{id} or POST .../undo)}],
                                 "pending" (sources still being read),"errors"}. Health checks for
                                 cluster admins; sources cached for 5 minutes (health 10) per
                                 replica, refresh reads them now
GET    /api/me/inbox?cursor=&limit=  the caller's in-app inbox, newest first: {"items":[{"id"
                                 (e<seq> | approval/<id> | access/<id> | incident/<id>),"seq",
                                 "time","kind" (event type, or approval_waiting | access_waiting |
                                 incident_paged),"project","name","detail","link" (#/... page),
                                 "read","waiting","resolved"}],"next" (cursor for older events;
                                 0 = none),"unread" (at most 100),"latest","available" (false:
                                 no user account, e.g. the install token)}. Events the caller
                                 sees, by their subscriptions or a default (own deploys,
                                 approvals and access decided, scheduled deploys), own tokens,
                                 invites and sign-ins; what waits (approvals they may give,
                                 access requests to decide, unacknowledged incidents that paged
                                 them) on the first page only. limit 1-100 (default 50). See
                                 [In-app inbox](/guide/notifications#in-app-inbox)
POST   /api/me/inbox/read      {"ids":[...]} (at most 100) or {"all":true}: marks items read
                                 (not audited); {"unread"}. Read state in flotila/inbox/<user>
GET    /api/me/prefs           the caller's own UI preferences: {"pins":[{"type" (app |
                                 database | project | environment | dashboard | log_search),
                                 "id" (an app's or database's ID, a project, <project>/<env>,
                                 <project>/<dashboard id>, a saved search's ID),"project",
                                 "title","at"}],"views":[{"id","name","columns","sort","desc",
                                 "group","scope","filter","at"}] (saved views of the app
                                 lists),"appearance":{"theme" (light | dark),"contrast" (high
                                 | normal),"motion" (reduce)} (absent or empty = follow the
                                 browser; omitted when nothing is set),"dismissed" (IDs of
                                 announcements the user dismissed),"seen_version" (the newest
                                 release whose What's new the user saw),"desktop":{"enabled","off"
                                 (kinds turned off: build, deploy, run, approval)} (desktop
                                 notifications, absent when off),"version","available" (false: no user account, e.g.
                                 the install token; no pins),"limits":{"pins":50,"views":20}}.
                                 Pins of projects the caller does not see now are left out
                                 (kept, not deleted). In flotila/user-prefs/<user>
PUT    /api/me/prefs           {"pins":[{"type","id","title"}],"views":[…],"appearance":{…},
                                 "seen_version","desktop":{…},"version"}: replaces the pins, the
                                 views, the seen release (X.Y.Z or empty, else 422), the
                                 desktop notifications opt-in ("off" of build | deploy | run |
                                 approval, else 422) and/or the appearance (omitted = kept;
                                 each appearance value system or empty = follow the browser,
                                 else 422). Pins in
                                 this order; new ones must exist and be seen (else 422),
                                 hidden ones are kept after them; duplicates folded; at most
                                 50, titles one line of 100 characters. Views: at most 20,
                                 "id" [a-z0-9-] up to 40, "name" one line of 1-60 (both
                                 unique), "columns" of type, status, instances, domains,
                                 labels, image, cpu, memory, cost, deployed, environment,
                                 "sort" name or a column, "group" status | environment |
                                 label:<key>, "scope" "" or project, "filter" up to 100
                                 characters; else 422. Version from GET: 409 code
                                 version_mismatch when the record changed since. 422 for the
                                 install token. Own only. See
                                 [Pinned items](/guide/ui#pinned-and-recent-items),
                                 [List views](/guide/ui#list-views) and
                                 [Appearance](/guide/ui#appearance)
POST   /hooks/slack/{channel}  no sign-in: a Slack app's interactions (block_actions: Approve,
                                 Reject, Acknowledge) and slash command (/flotila link CODE|unlink|
                                 whoami), checked with the channel's signing secret (v0 HMAC,
                                 timestamp within 5 minutes; 401 otherwise, also for a channel
                                 without one); the action runs as the linked user via "slack" through
                                 /api/approvals/{id}/approve|reject or
                                 /api/oncall/incidents/{id}/ack, the result sent to response_url
                                 (hooks.slack.com only). See
                                 [Slack buttons](/guide/notifications#slack-buttons)
GET    /api/me/slack           the caller's Slack links {"links":[{"id","team","slack_user",
                                 "slack_name","via":"code"|"sso_email","linked"}],"channels":[names
                                 of slack channels with buttons]}
POST   /api/me/slack/code      a one-time link code (10 minutes, single use) → 201 {"code",
                                 "expires","command":"/flotila link CODE"}; browser sessions
                                 only (403 for API tokens and MCP), step-up re-authentication;
                                 422 for the install token
DELETE /api/me/slack/links/{id}  removes one of the caller's links (id <team>-<user>); event
                                 slack_unlinked
GET    /ack/{token}            public: the incident with an Acknowledge button (the link in
                                 on-call messages)
POST   /ack/{token}            acknowledges it; see
                                 [On-call](/guide/notifications#on-call-and-escalation)
GET    /api/slos?project=        every service with objectives the caller sees, as in
                                 /api/apps/{id}/slo without history, worst budget first
GET    /api/alerts/history       the last 100 fired and resolved alerts, newest first
GET    /api/apps/{id}/backups  snapshots of the app's own backup (each with its node; kind volumes:
                                 its "service"; "size": bytes backed up, restic 0.17+)
POST   /api/apps/{id}/backups  run the backup now (deployer) → {"eval_id","job"}; body {"pin":true,
                                 "note"}: its snapshots are pinned when it ends → {"eval_id","job",
                                 "pin"} (409 at the project's limit)
GET    /api/apps/{id}/backups/pins  as for databases, below
GET    /api/apps/{id}/backups/stats  as for databases, below (the project's thresholds)
POST   /api/apps/{id}/backups/{snapshot}/pin  as for databases, below
DELETE /api/apps/{id}/backups/{snapshot}/pin  as for databases, below
GET    /api/apps/{id}/drills   restore drills of volume backups (backup.drill): as for
                                 databases, below; "snapshot" and "check" per service
                                 ("files: 3 of 3 files, … bytes restored")
POST   /api/apps/{id}/drills   start a volume restore drill now (deployer; 422 without
                                 backup.drill on backup kind volumes)
POST   /api/apps/{id}/restore  kind volumes: {"snapshot", "service"}: stops the service, restores
                                 its volumes (--delete), starts it again (app "restoring":
                                 {service, snapshot, restore, started, by} meanwhile; 409 while one
                                 runs). Other kinds: {"snapshot": "<id>", "node": "<from the snapshot>"}: postgres dump back
                                 into the backup source; host path back onto that node (node: volume only)
GET    /api/apps/{id}/restore  last restore: status + logs
GET    /api/apps/{id}/builds   newest first: id, ref, image, status, deployed, by (the user who
                                 started it, or who asked for an approved one; none for
                                 pushes, hooks and loops; its deploy is recorded for them), error (a succeeded
                                 build whose repository config was invalid: status failed),
                                 provenance (signed|unsigned|failed, none before provenance),
                                 reason (a queued build: why it has not started yet);
                                 pushes skipped by source.watch_paths: status "skipped",
                                 reason, files (some of the changed paths; newest 20 kept);
                                 a follower (source.from_app): its source app's builds, deployed
                                 meaning deployed to the follower
GET    /api/apps/{id}/builds/{id}/logs
GET    /api/apps/{id}/builds/{id}/provenance  the build's SLSA v1 provenance as attached to
                                 its image: {"build","image","digest","attested","signed",
                                 "verified","key" (the trusted key that signed it),"summary":
                                 {repository, ref, commit, builder, input_name, input_digest,
                                 build_args (names), build_secrets (names), platforms, started,
                                 finished, …},"statement" (the in-toto Statement),"envelope"
                                 (DSSE),"recorded" {signed, error} or "error"}; see
                                 [build provenance](/guide/signatures#build-provenance)
POST   /api/apps/{id}/builds/{id}/deploy   rollback / roll forward to a successful build
GET    /api/apps/{id}/secret-scans   the secret scans of the newest 20 builds ([secret
                                 scanning](/guide/builds#secret-scanning)): {"app","from" (a
                                 follower's source),"mode" (off|warn|block),"ignore","rules"
                                 [{name,title}],"scans" [{build,ref,recorded,status: clean|
                                 findings|blocked|failed|none,"config" (hash of the rules and
                                 ignore list),"summary" {mode,scope: all|changed,base,scanned,
                                 skipped,excluded,total,ignored,truncated,unreadable},
                                 "findings" [{file,line,rule,hash,prefix (at most 4
                                 characters),ignored}]}]}; ?build= that build's (404 none); never
                                 a value; 422 for an app that is not built by flotila. The build
                                 list's builds carry "secrets" {status, findings}
GET    /api/apps/{id}/base-images   the base images of the newest successful build (policy
                                 off|notify|rebuild from source.base_updates, build, builder,
                                 recorded_at, bases [{image, stages, pinned, digest (what the build
                                 used), latest (the tag's digest at the last check), checked, error,
                                 update}], notes (what is not checked and why), updates, notified_at,
                                 detail, rebuilt_at, rebuild_build, rebuild_error, next_check); a
                                 follower: its source app's (from)
POST   /api/apps/{id}/base-images/check   look the app's base images up now (records the newest
                                 build's first) and act by source.base_updates; the same answer
                                 as GET; 409 while another replica checks, 422 for an app that
                                 does not build (deployer)
GET    /api/apps/{id}/deploy-key   git over SSH (source.repo git@host:org/repo.git): {app, repo,
                                 ssh, user, host (as in known_hosts), public_key (an ed25519
                                 authorized_keys line to add to the git host), fingerprint,
                                 created, pinned: given (source.known_hosts)|first_fetch|"" (the
                                 next fetch pins the host's key), host_keys [{hosts, type,
                                 fingerprint}]}; never the private key; ssh false and nothing
                                 else for other sources; see [git over SSH](/guide/builds#git-over-ssh)
POST   /api/apps/{id}/deploy-key   {"action": "rotate"} (default) a new deploy key, or "pin":
                                 connect and pin the host's current key (after it changed on
                                 purpose; 409 with source.known_hosts, 502 when the host cannot
                                 be reached); the same answer as GET (deployer)
GET    /api/apps/{id}/deploy-key/branches   the SSH repository's branch names, read with the
                                 deploy key over git-upload-pack and the pinned host key checked;
                                 409 before a key or a pinned host key, 502 when the host refuses
                                 (deployer)
GET    /api/apps/{id}/images   build images in the build registry: registry, repository, keep,
                                 retention (on), images newest first [{tag, digest, size, created,
                                 kept: newest|in use|shared|"" (deleted at the next run), in_use:
                                 [why], platforms (an image index: a multi-platform build)}], cache {tag: buildcache, digest, size}; no registry:
                                 registry "" and no images
DELETE /api/apps/{id}/images/{tag}  delete a build image now (admin): its manifest by digest; 409
                                 while in use or when a kept tag shares it, 400 for other tags
                                 (the build cache)
GET    /api/addons                every database the caller sees with status, running servers and the
                               node of its data; one pass (one job, volume and node list)
GET    /api/addons/{id}           spec, node with the data, linked apps, "etag" (and the ETag header)
PUT    /api/addons/{id}           If-Match: 412 when the database changed since its GET;
                               {"kind":"postgres","version":"17-alpine","backup":{"schedule":"0 3 * * *"}}
                                 backup: "keep_daily" (default 14), "keep_weekly", "keep_monthly",
                                 "copy":true (also into the second repository; 422 without one)
                                 kind: postgres | mysql | mariadb | mongodb | libsql | redis
                                 | valkey (redis's code paths, REDIS_URL) | clickhouse | s3 | meilisearch | nats | rabbitmq | qdrant
                                 | redpanda (meilisearch, nats and redpanda have no backups: "backup" is 422;
                                 redpanda: memory_mb ≥ 512; rabbitmq: a
                                 -management version tag, backups hold the vhost's
                                 definitions; qdrant: backups hold a snapshot per collection
                                 and the aliases; s3: name ≥ 3
                                 characters, it is the bucket; a new database named like
                                 its server's own: postgres, template0, template1 |
                                 mysql, sys | admin, config, local | system,
                                 information-schema is 422, see [Names](/guide/databases#names))
                                 postgres: "extensions":["vector"|"postgis"|"timescaledb"] (one;
                                 cannot be removed,
                                 omitted keeps), "pg_extensions":["pg_trgm","citext",…]
                                 (created in the database with CREATE EXTENSION IF NOT
                                 EXISTS, from the allow list or the image's extension;
                                 omitted keeps, one taken off stays installed; the
                                 response has "pg_extensions":"created|pending" and a
                                 "pg_extensions_note"), "backup":{…,"pitr":true} (point-in-time
                                 recovery); any kind: "backup":{…,"drill":{"schedule":
                                 "0 5 * * 0","check":"<optional>"}} (restore drills),
                                 "replicas":1 (0-2 replicas; mongodb 5.0+ 0 or 2,
                                 a replica set without "failover": Postgres 13+ streaming,
                                 MySQL 8.0.26+ and MariaDB 10.5+ GTID replication; 422
                                 when it would remove the primary member, 409 while apps
                                 link to the replicas and it goes to 0) → {"addon","eval_id",
                                 "warning" (replicas that share a node)},
                                 "placement":{"pool","prefer"} (where the data volume is created;
                                 cannot change later, see [Placement](/guide/placement)),
                                 "insights":true|false (postgres: preload pg_stat_statements,
                                 new databases default to true; mysql: performance_schema,
                                 on unless false; mariadb: performance_schema, off unless
                                 true; omitted keeps it, a change restarts the database),
                                 "params":{"max_connections":"200","work_mem":"16MB",…}
                                 (postgres, mysql, mariadb, mongodb, redis, valkey: engine
                                 parameters from the kind's allow list, numbers and
                                 booleans accepted as values, checked by type, stored
                                 canonical; managed ones such as shared_preload_libraries,
                                 performance_schema or maxmemory are 422 with the setting to
                                 use; omitted removes them; a change restarts the database;
                                 see [Configuration parameters](/guide/database-engines#configuration-parameters)),
                                 "masking":[{"table","column","rule"}] (postgres, mysql,
                                 mariadb: rules copies of this database run after their
                                 restore; null, fixed:<v>, email, hash, name, phone, truncate;
                                 omitted keeps them, [] removes them),
                                 "pooler":{"mode":"transaction","pool_size":20,
                                 "max_clients":1000} (PgBouncer, service <id>--pool; 409
                                 when removed while apps link with "pooled"),
                                 "failover":{"after_seconds":60} (with replicas: promote
                                 a replica when the primary's node is down that long,
                                 30-3600; GET also has "failovers", the latest ones),
                                 "redis":{"maxmemory":"200mb","maxmemory_policy":
                                 "allkeys-lru"} (redis, valkey: the limit in redis's notation,
                                 at most memory_mb, unset 60 % of it, 50 % with an
                                 evicting policy; and the eviction policy, on the
                                 command line; a change restarts redis;
                                 GET has "redis_limit", the one in force, "": none),
                                 "profile":{"slowms":100} (mongodb: the profiler at level
                                 1 for operations slower than slowms, 1-60000, on mongod's
                                 command line; a change restarts the database),
                                 "rotate":{"every":"30d"} (postgres, mysql 8+, mariadb,
                                 redis, valkey without replicas: password rotation, {} = on
                                 demand only, every 1d-365d; turning it on restarts the
                                 database once),
                                 "maintenance":{"schedule":"0 3 * * 0"} (postgres: a
                                 VACUUM (ANALYZE) of the whole database on this cron
                                 schedule in UTC, at most once an hour),
                                 "refresh":{"from":"<db id>","schedule":"0 4 * * *","mask":true,
                                 "stop_apps":true} (any kind with backups: restore the
                                 source's latest backup into this database on the cron
                                 schedule in UTC, at most once an hour, or only on demand;
                                 the source is of the same project and kind, with a backup
                                 schedule; mask runs the source's masking rules; stop_apps
                                 pauses the linked apps meanwhile; 403 when a non-admin of
                                 the project sets or changes it, 422 in a protected
                                 environment),
                                 "updates":{"minor":"off|notify|apply","window":{"cron":
                                 "0 3 * * 0","duration":"2h","time_zone":"Europe/Bratislava"}}
                                 (minor version updates: newer tags of the same major from
                                 the registry, notified or applied in the window; window
                                 needed for apply, 15m-24h; refused for a postgres database
                                 with an extension; 409 when the version changes while an
                                 update moves the members), see
                                 [Databases](/guide/databases); 409 while the
                                 database is a point-in-time restore that is not ready
DELETE /api/addons/{id}           If-Match like PUT (412); ?purge_data=true also deletes the volume (else kept); in a project with
                                 trash_days the database goes to the trash, ?purge=true skips it
                                 (see DELETE /api/apps/{id})
GET    /api/addons/{id}/status    allocation + health
GET    /api/addons/{id}/metrics   as for apps
GET    /api/addons/{id}/metrics/history?range=1h  as for apps: cpu, memory, restarts
GET    /api/addons/{id}/markers?from=&to=  as for apps; kind change (PUT/PATCH), restore,
                                 update (minor version), failover, refresh, move, failed
GET    /api/addons/{id}/logs      as for apps
GET    /api/logs                central logs, newest first: ?project, environment, app
                                 (app or database), service, level (error | warn | info:
                                 that and worse), q (text, any case), range (15m 1h 6h 24h
                                 7d), limit (1-1000, 200), before (RFC 3339: the page
                                 before), after (RFC 3339: the lines from that time on,
                                 inclusive, within range; still newest first; not with
                                 before), scope (apps | platform | all; the last two
                                 admin), trace (a trace ID: the lines that carry it) →
                                 {"entries":[{time,message,level,stream,project,
                                 environment,app,service,task,job,namespace,alloc,node,
                                 trace_id}],"more"}; a project-limited user gets their
                                 projects only. See [Central logs](/guide/logs)
GET    /api/logs/tail           the same filters (no range): new lines as NDJSON entries
GET    /api/logs/status         {"available","reason"}: whether the log store runs
GET    /api/logs/searches       saved log searches: the caller's own and the shared ones
                                 of the projects they see (?project: of that project) →
                                 {"searches":[{id,name,shared,owner,scope,project,
                                 environment,app,service,level,q,trace,range,created,by,
                                 query (the LogsQL filter it runs as for the caller),
                                 error (why it cannot run for them now)}]}
POST   /api/logs/searches       {name, shared, and the filters of GET /api/logs: scope,
                                 project, environment, app, service, level, q, trace,
                                 range}: saved as the caller's own, or shared with project
                                 (needs its deployer role; scope apps); the same name in
                                 the same place replaces it; 50 per user and per project
DELETE /api/logs/searches/{id}  your own, or a shared one (its project's deployers, or
                                 who shared it) → 204
POST   /api/logs/searches/{id}/alert  (admin) {name, threshold, window_seconds
                                 (default: the search's range up to a day, else 300),
                                 for_seconds, channels, escalation}: a log_match alert
                                 rule counting the search's lines; 409 if the rule exists.
                                 See [Central logs](/guide/logs#saved-searches)
GET    /api/traces              traces with a matching span, newest first: ?project,
                                 environment, app, service, name (span name, words, any
                                 case), errors=true, min_ms (a span at least this long),
                                 range (15m 1h 6h 24h 7d), limit (1-200, 50), before
                                 (RFC 3339) → {"traces":[{trace_id,start,duration_ms,
                                 spans,errors,services,root,root_service,project,
                                 environment,app}],"more"}; a project-limited user gets
                                 spans of their projects only; control_plane=true (admins)
                                 the control plane's own traces instead of the apps'.
                                 An admin's answers carry X-Flotila-Trace (the request's
                                 trace ID) and continue a traceparent header.
                                 See [Tracing](/guide/tracing#traces-of-the-control-plane)
GET    /api/traces/{id}         one trace (?start=<its start> narrows the search, else
                                 the last 7 days) → {"trace_id","start","duration_ms",
                                 "spans":[{span_id,parent_id,name,service,kind,start,
                                 offset_ms,duration_ms,error,status_message,project,app,
                                 attributes,resource}],"truncated"}; 404 when none of its
                                 spans are the caller's
GET    /api/traces/status       {"available","collector","reason"}: whether the trace
                                 store and the collectors run; for admins also
                                 "control_plane":{enabled,sample_rate,exported,dropped}
                                 (this replica's own tracing)
GET    /api/profiles/status     {"available","env","reason"}: whether Pyroscope runs (the
                                 control plane can read it) and deploys give the services
                                 the PYROSCOPE_* env. See [Continuous profiling](/guide/profiling)
GET    /api/apps/{id}/profiles/types  ?service= (required with more than one service)
                                 &range=15m|1h|6h|24h|7d (or from=&to=, RFC 3339, at most 31
                                 days) → {"service","name" (the service_name label),
                                 "types":[{id,name,sample_type,unit,period_type}],"from","to"}:
                                 the profile types the service sent, CPU first
GET    /api/apps/{id}/profiles  ?service=&type=<a type id>&range= (or from=&to=)&max_nodes=
                                 (100-16384, 8192) → {"service","type","from","to",
                                 "max_nodes","flamegraph":{names,levels,total,max_self}}:
                                 the merged flame graph; each level is a run of 4 numbers per
                                 node [x offset after the previous node, total, self, name
                                 index]. Answers over 32 MB or 30 s fail (502); 503 when
                                 Pyroscope is not running
GET    /api/apps/{id}/profiles/diff  ?service=&type=&left_from=&left_to=&right_from=
                                 &right_to=&max_nodes= → {"service","type","left":{from,to},
                                 "right":{from,to},"flamegraph":{names,levels,total,
                                 max_self,left_ticks,right_ticks}}: 7 numbers per node [left
                                 offset, left total, left self, right offset, right total,
                                 right self, name index]
GET    /api/addons/{id}/credentials   user, password, database, cluster-internal address and URL
GET    /api/addons/{id}/temp-credentials   temporary users [{"user","addon","database","role","by","reason","created",
                                 "expires"}] (deployer; postgres, mysql, mariadb)
POST   /api/addons/{id}/temp-credentials   {"role":"readonly|readwrite","ttl_minutes":15-1440,"reason",
                                 "database": one inside the add-on, default the main one}
                                 (deployer; readwrite: the project's admin; 403 without an elevation
                                 when the access policy has "credentials") → {"credential","password",
                                 "connection"}: the password only now
DELETE /api/addons/{id}/temp-credentials/{user}   revoke: drop the user, end its sessions
                                 (redis: password; nats: user, password; rabbitmq: user,
                                 password, vhost, management_url; libsql: token;
                                 meilisearch: master_key; qdrant: api_key, grpc_url;
                                 clickhouse: also native_url (clickhouse://), native_address;
                                 redpanda: user, password, sasl_mechanism, brokers (host:port);
                                 s3: access_key_id,
                                 secret_access_key, bucket, region)
GET    /api/addons/{id}/buckets   s3 (deployer): {"buckets" [{name,created}],"default" (the
                                 service's bucket)}; 409 when not running
GET    /api/addons/{id}/objects   ?bucket=&prefix=&token= s3 (deployer): one level under prefix,
                                 up to 1000: {"bucket","prefix","prefixes" (folders),"objects"
                                 [{key,size,modified,etag}],"next_token" (more: pass as token)};
                                 bucket defaults to the service's
GET    /api/addons/{id}/objects/usage   ?bucket=&prefix= {"objects","bytes","complete" (false
                                 past 100,000 objects)}
GET    /api/addons/{id}/object    ?bucket=&key= the object's content (attachment)
PUT    /api/addons/{id}/object    ?bucket=&key= body: the content (Content-Length required, at
                                 most 5 GiB; Content-Type kept); in the audit log
DELETE /api/addons/{id}/object    ?bucket=&key= one object, or ?prefix= every object under it
                                 (up to 10,000: {"deleted","more"}); see [Browsing the
                                 objects](/guide/database-services#browsing-the-objects)
GET    /api/addons/{id}/backups   restic snapshots, newest first (?from=<db> lists another
                                 database of the same kind, to clone it here; ?repo=copy lists
                                 the second repository); each [{"id","short_id","time","tags",
                                 "original" (the first ID once restic rewrote it),"pinned"
                                 (tagged flotila-pinned),"pin":{"snapshot","repo","note","by",
                                 "at"},"node","size","pre_restore" (the backup a
                                 restore took of what it replaced, tag pre-restore--<db>)}]
GET    /api/addons/{id}/backups/pins  pinned backups (deployer): {"pins":[{"snapshot" (the first
                                 ID),"repo","note","by","at"}],"pending":[{"job","note","by",
                                 "at","copy"}] (pinned backups still running),"max" (the
                                 project's limit per repository),"error" (why the last pinned
                                 backup pinned nothing)}; see [Pinned
                                 backups](/guide/database-backups#pinned-backups)
GET    /api/addons/{id}/backups/stats  backup run statistics (viewer): {"runs":[{"job","at",
                                 "status":"succeeded"|"failed","seconds","size","added",
                                 "files","stats" (the sizes were read)}] (oldest first, last
                                 60),"thresholds":{"off","shrink_percent","slow_factor",
                                 "failures"} (in force: the database's over the project's),
                                 "findings":[{"kind":"shrink"|"slow"|"failing","job",
                                 "message"}],"reset","reset_reason" (the restore, refresh or
                                 import after which runs are judged afresh); see [Backup
                                 anomalies](/guide/database-backups#backup-anomalies)
GET    /api/addons/{id}/backups/status  backups at a glance (viewer, no restic run):
                                 {"kind","supported" (false: a kind without backups),
                                 "schedule","retention":{"daily","weekly","monthly"},"copy",
                                 "pitr","repository" (the primary repository is set),"last":
                                 {"job","status":"succeeded"|"failed","time"} (the newest
                                 finished run),"last_success","running","next" (the next
                                 scheduled time),"waiting" (why the run in progress has not
                                 started: no node has room),"stale" (no success within twice
                                 the schedule's interval)}; the database page's summary;
                                 ?run=<job> (from POST …/backups): that run only
POST   /api/addons/{id}/backups/{snapshot}/pin  {"note","repo":""|"copy"}: tag the snapshot
                                 flotila-pinned (retention keeps it) and record the note
                                 (deployer; again: changes the note) → the pin; 404 for a
                                 snapshot that is not this database's, 409 at the project's
                                 limit (backups.max_pinned, default 10)
DELETE /api/addons/{id}/backups/{snapshot}/pin  ?repo=copy: remove the tag and the note (admin);
                                 the retention policy applies to it again → 204
POST   /api/addons/{id}/restore   {"snapshot": "<id>"} (+ "repo":"copy" from the second
                                 repository; + "from":"<db>","mask":true runs that
                                 database's masking rules after the restore, 422 without
                                 rules): load the backup into the running db, after a
                                 backup of what it holds now (tag pre-restore--<db>, the
                                 newest 10 kept) unless "skip_backup":true
                                 → {"name","restore_id","masked","pre_restore_tag"}
                                 (422 for kinds without backups)
                                 (409 until the database runs and passes its health check)
                                 (redis: one-off replication from the backup, no downtime)
                                 + "tables":["schema.table"|"table"] (postgres, mysql,
                                 mariadb; at most 50): only these tables, "target":"rename"
                                 (default: <table>_restored_<time> next to them) or
                                 "original" (their own names; fails if one exists) with
                                 "replace":true (rows replaced in one transaction after a
                                 pre-restore backup tagged pre-restore--<db>); "from": a
                                 snapshot of another database of the same kind → {"name",
                                 "restore_id","snapshot","target","replace","tables":[{"table",
                                 "as"}],"pre_restore_tag"}; 422 for names not in the snapshot;
                                 "database": the one inside the add-on they belong to
                                 (default the main one; 404 when it is not there)
                                 (see [Restoring single tables](/guide/database-backups#restoring-single-tables))
GET    /api/addons/{id}/restore   last restore: status + logs (+ "tables" of a table restore)
GET    /api/addons/{id}/backups/{snapshot}/tables  ?repo=copy, ?from=<db>, ?database=
                                 (one inside the add-on; default the main one): the tables the
                                 snapshot's dump holds, read by a short job and cached
                                 → {"snapshot" (full ID),"kind","tables"} (admin; postgres
                                 schema.table; 404 for a snapshot that is not the database's)
GET    /api/addons/{id}/preview-data  in a preview: how the database was filled (previews.data):
                                 {"addon","source","mode","status":"waiting"|"restoring"|"masking"|
                                 "seeding"|"done"|"failed","reason","snapshot","snapshot_time",
                                 "app","command","run","started","finished","masked" (rules
                                 run),"clone"}; {} when it started empty
POST   /api/addons/{id}/masking/check  {"masking":[...]} (optional; default: the stored rules):
                                 dry run in this database → {"addon","checks":[{"table","column",
                                 "rule","rows","warning"}]} (deployer; see [Data
                                 masking](/guide/database-users#data-masking))
                                 {"addon","source","mode","status":"waiting"|"restoring"|"seeding"|
                                 "done"|"failed","reason","snapshot","snapshot_time","app",
                                 "command","run","started","finished"}; {} when it started empty
GET    /api/apps/{id}/preview-data  a copy's volumes filled from the source app's volume backups
                                 (data mode volumes): {"addon" (the app),"source","mode":"volumes",
                                 "status","reason","services" (left),"service" (restoring),
                                 "filled","skipped" ["svc: why"],"size","started","finished"};
                                 {} without; while filling, the app's "filling" lists the held
                                 services
POST   /api/addons/{id}/backups   run the backup job now (deployer) → {"eval_id","job"}; body
                                 {"pin":true,"note"}: its snapshots (in both repositories with
                                 backup.copy) are pinned when it ends → {"eval_id","job","pin"}
GET    /api/addons/{id}/drills    restore drills: {"schedule","check" (the one that runs),
                                 "running","runs":[{"job","status":"succeeded|failed",
                                 "snapshot","taken","check","error","started",
                                 "finished"}]}, the last 20, newest first
POST   /api/addons/{id}/drills    start a restore drill now (deployer; 422 without
                                 backup.drill)
GET    /api/addons/{id}/refresh   refresh from another database: {"refresh" (the setting or
                                 null),"next","protected","running","runs":[{"id","source",
                                 "by" (a user or "schedule"),"mask","stop_apps","paused" (the
                                 apps it paused),"status":"waiting|restoring|masking|
                                 succeeded|failed","reason","snapshot","snapshot_time",
                                 "restore_id","masked","started","finished","seconds"}]}, the
                                 last 20, newest first
POST   /api/addons/{id}/refresh   start a refresh now (admin) → 202 {"addon","running"}; 422
                                 without refresh or in a protected environment, 409 while
                                 one runs
GET    /api/addons/{id}/import    imports from an external database: {"supported","kind",
                                 "backups","running","runs":[{"id","source" (the URL without
                                 its password),"by","status":"backing_up|waiting|importing|
                                 succeeded|failed|cancelled","reason","backup","tables":
                                 [{"name","source","target"}] (SQL kinds' row counts; -1:
                                 missing),"mismatched","log" (the job's last lines, passwords
                                 replaced),"started","finished","seconds"}]}, the last 10,
                                 newest first
POST   /api/addons/{id}/import    fill the database from an external one (admin): {"url",
                                 "skip_backup","database" (postgres, mysql, mariadb: one
                                 inside the add-on; default the main one)}
                                 → 202 {"addon","running"}; postgres, mysql,
                                 mariadb, mongodb, redis, valkey; 422 for a bad URL (never
                                 quoted back) or kind, 409 while an import, restore or
                                 refresh runs
DELETE /api/addons/{id}/import    stop the running import (admin); 409 when none runs
GET    /api/addons/{id}/update    minor version updates: {"updates" (the setting or null),"mode",
                                 "version","series" (leading numbers kept),"unsupported",
                                 "checked","available" (the newest tag of the series),"found",
                                 "detail" (why none, or the registry's error),"error","window"
                                 (open now: {"start","until"}),"next_window","protected",
                                 "updating" ({"version","members"} while replicas move),
                                 "running","runs":[{"id","from","to","by" (a user or
                                 "window"),"status":"waiting|backing_up|replicas|updating|
                                 succeeded|failed","reason","backup","job_version","reverted",
                                 "started","finished","seconds"}]}, the last 20, newest first;
                                 ?check=true looks in the registry now
POST   /api/addons/{id}/update    start a minor update now (deployer; the project's admin in a
                                 protected environment), {"version":"<tag>"} or empty for
                                 the newest of the series → 202 {"addon","running"}; 409 while
                                 one runs or without a newer tag, 422 for a tag outside the
                                 series or one the registry does not have, 502 when the
                                 registry cannot be listed
GET    /api/addons/{id}/dumps     dumps (deployer): {"dumps":[{"id","source":"live|latest|<snapshot>",
                                 "status":"running|ready|failed|expired","masked","error",
                                 "file","size","by","created","ready","expires"}] (the last
                                 10, newest first),"supported","backups","masking" (the
                                 database has masking rules),"can_unmask" (the caller is
                                 the project's admin)}
POST   /api/addons/{id}/dumps     start a dump (deployer): {"snapshot":""|"latest"|ID,
                                 "masked":bool,"database"}; "" dumps the running database;
                                 "database" is one the app links made inside the add-on
                                 (default the main one; with masking rules only
                                 "masked":false); masked
                                 (default: the database has masking rules) runs them on a
                                 throwaway copy first; 409 while one runs, 422 for
                                 clickhouse/s3, a snapshot without backups or masked
                                 without rules, 403 for "masked":false on a database with
                                 rules unless the caller is the project's admin
POST   /api/addons/{id}/dumps/{dump}/link
                               a download link for a ready dump (deployer):
                                 {"url":"/dl/dump/<token>","file","size","expires"}
                                 (15 minutes)
DELETE /api/addons/{id}/dumps/{dump}
                               remove a dump and its file (deployer)
GET    /dl/dump/{token}        download a dump, without signing in, while the
                                 link is valid
GET    /api/addons/{id}/rotation  password rotation: {"enabled","every","status":
                                 "idle|rotating|grace","started","grace_until","last",
                                 "next","error","runs":[{"time","by","ok","error"}]}
                                 (the last 10, newest first; never a password)
POST   /api/addons/{id}/rotate    rotate the password now (deployer) → the same view;
                                 422 when rotation is off (rotate) or the kind cannot,
                                 409 while one runs or before the database runs the
                                 job with rotation on; 502 when the database refused
GET    /api/addons/{id}/users     links with a user of their own and users made by hand:
                                 {"addon","kind","supported","shared_user","users":[{"app","user",
                                 "role"} or {"user","role","schema","manual":true,
                                 "rotate_with_addon","by","created","rotated"}]} (no passwords;
                                 see [Databases](/guide/database-users#users-per-app))
POST   /api/addons/{id}/users     {"user","role":"readonly|readwrite|owner","schema"
                                 (postgres),"rotate_with_addon"} (admin): a user made by hand
                                 → {"user","password","connection"}, the password only here;
                                 422 bad or reserved name, 409 taken, a second owner or the
                                 database not running, 502 when the database refused
                                 ([Databases](/guide/database-users#users-made-by-hand))
POST   /api/addons/{id}/users/{user}/rotate   (admin) a new password, the old one stops
                                 at once → {"user","password","connection"}; 422 for a
                                 link's user, 404 unknown
DELETE /api/addons/{id}/users/{user}   (admin) end its sessions and drop it; 204
GET    /api/addons/{id}/databases  databases inside a postgres, mysql or mariadb add-on:
                                 {"addon","kind","databases":[{"name","main","size",
                                 "apps":[{"app","role"}]}]}, the main one first; an app
                                 makes one with "database" on its link; 409 while the
                                 add-on is not running
                                 ([Databases](/guide/database-users#a-database-per-app))
DELETE /api/addons/{id}/databases/{database}   (admin) drop one with its data; 204;
                                 409 while an app (also one in the trash) links to it,
                                 422 for the main one
GET    /api/addons/{id}/pitr      postgres with backup.pitr: {"from","to","base_backups",
                                 "wal_at"}, the moments a restore can target (deployer)
POST   /api/addons/{id}/pitr      {"name":"<new db>","target_time":"<RFC 3339, optional>"}
                                 (admin): restore into a new database of the environment
                                 → {"addon","restore_id","base","target_time" (when set)}; 409 when the
                                 name is taken (also by a kept volume), 422 outside the window
GET    /api/addons/{id}/origin    a restored database: {"origin":{"addon","time","status":
                                 "restoring|ready|failed","error",…},"logs"}
GET    /api/addons/{id}/members   a database with replicas: {"primary":<member>,"members":
                                 [{member,group,role (primary | replica | "" while not
                                 running),primary (the one that should be),node,alloc,
                                 status,streaming (mysql, mariadb: replicating),lag_bytes
                                 (postgres),lag_seconds,error}],"address":"<host:port>"
                                 (the stable address, when it has one)}
GET    /api/addons/{id}/health    postgres, mysql, mariadb: the health loop's latest
                                 measurement {"addon","kind","checked","measured" (missing:
                                 not measured yet),"error" (the last try's),"connections",
                                 "max_connections","longest" {"pid","user","database",
                                 "state","seconds","query" (deployers with the addons scope
                                 only)} or missing,"replicas" [{"member","group",
                                 "streaming","lag_seconds","lag_bytes","error"}],
                                 "thresholds" {<kind>: {"rule","threshold","for_seconds"}}
                                 (the lowest enabled rule in the database's scope),
                                 "alerts" [{"kind","rule","state":"firing|pending",
                                 "detail","since"}],"every_seconds"}; 422 for other kinds;
                                 see [Database health](/guide/notifications#database-health)
GET    /api/addons/{id}/insights  postgres (deployer): {"enabled","statements" (pg_stat_statements
                                 loaded),"data":{"slowest","frequent","heaviest" [{id,query,
                                 calls,mean_ms,total_ms,rows}],"tables" [{schema,name,
                                 total_bytes,table_bytes,index_bytes,rows,seq_scans,
                                 index_scans}],"indexes" [{schema,table,name,bytes,scans,
                                 unique,primary}],"connections" [{pid,user,database,
                                 application,client,state,query,started,query_start,
                                 state_change,wait}],"stats_since"}}; 409 when not running;
                                 see [Query insights](/guide/database-insights#query-insights);
                                 postgres, mysql, mariadb: ?database= one inside the add-on
                                 (default the main one);
                                 redis, valkey: {"kind":"redis"|"valkey","data":{"version","uptime_s","role",
                                 "memory":{used,peak,rss,fragmentation,maxmemory,policy},
                                 "stats":{ops_per_sec,commands,hits,misses,hit_rate (null
                                 before a lookup),evicted,expired,connected_clients,
                                 blocked_clients,max_clients,connections_received,
                                 connections_rejected},"persistence":{aof,aof_status,
                                 aof_rewriting,rdb_status,rdb_saving,last_save,
                                 changes_since_save,loading},"keyspace" [{db,keys,expires,
                                 avg_ttl_ms}],"clients" [{id,addr,name,user,age_s,idle_s,db,
                                 cmd,flags,mem_bytes}],"slowlog" [{id,time,duration_us,
                                 command,client,name}] (null before redis 7)}}; see
                                 [Redis insights](/guide/database-insights#redis-insights);
                                 mysql, mariadb: {"kind","enabled" (the setting),
                                 "performance_schema" (on in the running server),
                                 "statements" (digests collected),"data":{"version",
                                 "slowest","frequent","heaviest" [{id (digest),query,calls,
                                 mean_ms,total_ms,rows (sent),rows_examined,errors,
                                 last_seen}] (null without performance_schema),"tables"
                                 [{name,engine,rows,table_bytes,index_bytes,total_bytes}],
                                 "unused_indexes" [{table,name,columns}] (null without
                                 performance_schema),"redundant_indexes" [{table,name,
                                 columns,by,by_columns,drop}],"connections" [{pid,user,
                                 client,database,command,time_s,state,query}],
                                 "stats_since"}}; see
                                 [MySQL and MariaDB insights](/guide/database-insights#mysql-and-mariadb-insights);
                                 mongodb: {"kind","enabled" (profile set),"slowms" (its
                                 threshold),"data":{"version","uptime_s","connections"
                                 {current,available,total_created,active},"opcounters"
                                 {insert,query,update,delete,getmore,command},"memory"
                                 {resident_mb,virtual_mb},"cache" {bytes,max_bytes,
                                 dirty_bytes,read_bytes,written_bytes},"profile_level",
                                 "slowms" (the running server's),"databases" [{name,
                                 size_bytes,empty,system}],"collections" [{database,name,
                                 count,size_bytes,storage_bytes,index_bytes,avg_obj_bytes,
                                 capped,indexes [{name,keys,bytes,ops (uses, null when
                                 unknown),since}],error}] (up to 200; "truncated" beyond),
                                 "operations" [{opid,client,app,user,ns,op,secs_running,
                                 micros_running,waiting_for_lock,plan,command}],"slow"
                                 [{ts,database,ns,op,millis,docs_examined,keys_examined,
                                 returned,plan,app,client,command}] (the 30 slowest from
                                 system.profile)}}; see
                                 [MongoDB insights](/guide/database-insights#mongodb-insights);
                                 rabbitmq: {"kind","data":{"version","erlang","uptime_s",
                                 "vhost","totals" {messages,ready,unacked,queues,exchanges,
                                 consumers,connections,channels},"rates" {publish,deliver,
                                 ack} (per second),"memory" {used,limit,alarm},"disk" {free,
                                 limit,alarm},"queues" [{name,type,durable,auto_delete,state,
                                 messages,ready,unacked,consumers,memory_bytes,publish_rate,
                                 deliver_rate,ack_rate,idle_since}] (the vhost's, most
                                 messages first, up to 500),"queue_count","truncated"}}; see
                                 [RabbitMQ](/guide/database-services#rabbitmq);
                                 qdrant: {"kind","data":{"version","collections" [{name,status
                                 (green|yellow|grey|red),optimizer ("ok" or "error: …"),points,
                                 indexed_vectors,segments,vectors [{name (omitted: the unnamed
                                 vector),size,distance,on_disk}],aliases,disk_bytes,ram_bytes}]
                                 (up to 200 by name, most points first),"collection_count",
                                 "truncated","sizes" (false: the telemetry had no segment
                                 sizes)}}, read by the control plane from the REST API; see
                                 [Qdrant](/guide/database-services#qdrant);
                                 redpanda: {"kind","data":{"version","alive","disk_free",
                                 "disk_total","data_bytes","topics" [{name,partitions,replicas,
                                 messages,cleanup_policy,retention_ms (-1 forever),
                                 retention_bytes,error}] (internal topics left out, most
                                 messages first, up to 500),"topic_count","partitions",
                                 "messages","groups" [{name,state,members,lag,topics [{topic,
                                 partitions,lag}]}] (most lag first, up to 500),"group_count",
                                 "total_lag","truncated"}}, read by rpk through exec; see
                                 [Redpanda](/guide/database-services#redpanda)
POST   /api/addons/{id}/insights/reset   start the query statistics over (deployer); redis:
                                 CONFIG RESETSTAT and SLOWLOG RESET; mysql, mariadb:
                                 TRUNCATE the statement digests (409 without
                                 performance_schema); mongodb: empty every database's
                                 system.profile (409 without profile); rabbitmq, qdrant, redpanda: 422
GET    /api/addons/{id}/insights/indexes/advice   postgres (deployer; ?database=
                                 one inside the add-on): missing index
                                 suggestions from the plans (EXPLAIN, generic plan on 16+,
                                 never ANALYZE, read-only) of the 15 heaviest statements →
                                 {"kind","statements" (pg_stat_statements loaded),
                                 "generic_plans","explained","failed","suggestions" [{schema,
                                 table,columns,statement (CREATE INDEX CONCURRENTLY …),reason,
                                 rows,seq_scans,total_ms,queries [{id,query,calls,total_ms}]}]
                                 (most total time first, up to 10),"tables" [{schema,name,
                                 rows,seq_scans,seq_rows,index_scans}] (most rows read by
                                 sequential scans)}; nothing is created; 422 for other kinds,
                                 409 when not running; see
                                 [Index advice](/guide/database-insights#index-advice)
POST   /api/addons/{id}/insights/indexes/advice/create   postgres (admin, scope addons):
                                 {schema,table,columns,database?} of a suggestion → runs the
                                 server's own CREATE INDEX CONCURRENTLY IF NOT EXISTS
                                 for them as the superuser (never SQL from the client):
                                 table (or materialized view) and columns checked in the
                                 catalog first (422; a partitioned table 422; an invalid
                                 or another table's index of that name 409), the session
                                 gate and the audit log as a console write →
                                 {statement,index,status ("created", "exists"),ms};
                                 202 with status "running" when the build outlasts the
                                 console's 30 s (it goes on in the database); a failed
                                 statement 422 with postgres's message
GET    /api/addons/{id}/insights/keys[?db=0]   redis (deployer): the biggest keys of a
                                 database number by MEMORY USAGE, a sample: the scan stops
                                 after 2 s or 20000 keys → {"db","keys" [{key,type,bytes,
                                 ttl_ms (-1: none)}] (top 50),"scanned","total","sampled"
                                 (stopped before the end),"ms"}
GET    /api/addons/{id}/insights/keys/browse[?db=0&pattern=*&cursor=0&count=100]   redis
                                 (deployer): a page of keys matching a SCAN pattern, at least
                                 count (1-500) unless the scan ends or 2 s pass (one SCAN step
                                 may add more) → {"db","pattern","cursor" (the next page's;
                                 "0": the end),"keys" [{key (text; escaped when not UTF-8),
                                 key_hex (the exact bytes),binary,type,ttl_ms (-1: none),
                                 bytes (MEMORY USAGE)}],"ms"}; 400 for a bad cursor or count
GET    /api/addons/{id}/insights/key?key=…|key_hex=…[&db=0]   redis (deployer): a key's preview
                                 → {"db","key","key_hex","binary","type","ttl_ms","bytes",
                                 "length" (string: bytes; collections: items; -1: unknown),
                                 "value" (string: {text,binary,size,truncated}, the first 1
                                 KiB),"items" (the first 50: list/set {value}, hash {field,
                                 value}, zset {value,score}, stream {id,fields [{field,
                                 value}]}; strings cut at 1 KiB),"more"}; 404 without the key
POST   /api/addons/{id}/insights/key   {"db","key"|"key_hex","action" expire|persist|delete,
                                 "ttl_s" (expire: 1-315360000)} redis (admin): EXPIRE, PERSIST
                                 or UNLINK → {"db","key","key_hex","action","changed","ttl_s"};
                                 404 without the key; in the audit log with the key; see
                                 [Key browser](/guide/database-insights#key-browser)
GET    /api/addons/{id}/schema[?schema=&q=&limit=200&offset=0]   postgres, mysql, mariadb
                                 (deployer): the schemas and a page of tables and views from
                                 the catalogs, by schema and name (q: a part of it, any case)
                                 → {"kind","database","schemas" [{name,tables,views}] (all,
                                 whatever the filter; mysql/mariadb: the database),"tables"
                                 [{schema,name,kind (table, partitioned table, view,
                                 materialized view, foreign table, sequence),rows (estimate;
                                 -1: unknown),bytes,engine,comment}],"total" (that match),
                                 "offset","limit" (1-1000),"truncated","schema","q"};
                                 partitions are left out; 400 for a name with control
                                 characters or backslashes; 422 for other kinds; `database`:
                                 one inside the add-on instead of the main one (404 without it)
GET    /api/addons/{id}/schema/table?name=…[&schema=public&database=]   (deployer) one table or view →
                                 the fields above and {"columns" [{position,name,type,
                                 nullable,default (null: none),primary,extra (identity,
                                 generated, auto_increment …),comment}],"indexes" [{name,
                                 columns,unique,primary,method,where,definition,bytes,valid}],
                                 "foreign_keys" [{name,columns,ref_schema,ref_table,
                                 ref_columns,on_update,on_delete}],"referenced_by" (the same
                                 with schema,table of the other side),"checks" [{name,
                                 definition}],"definition" (a view's query)}; 404 without it;
                                 see [Schema browser](/guide/database-insights#schema-browser)
POST   /api/addons/{id}/query     {"sql","write","database" (one inside the add-on)} (deployer; write: the project's admin) a statement
                                 in the primary (postgres, mysql, mariadb; redis, valkey: a command):
                                 {"columns","rows" [[string]],"truncated" (over 1000 rows),
                                 "message" (a statement without rows),"ms","write"}; read-only
                                 as flotila_console unless write; 422 with the database's error,
                                 409 when not running; in the audit log with the text; see
                                 [SQL console](/guide/database-insights#sql-console).
                                 With "explain": "plan"|"analyze" (postgres, mysql, mariadb;
                                 analyze: postgres, mariadb) one statement's plan instead:
                                 {"explain","kind","unit" (ms analyzed, else cost),"plan" {id,
                                 type,relation,index,rows,cost,actual_rows,actual_ms,loops,self,
                                 share (percent),hot,details,children},"hints" [{kind (seq_scan,
                                 estimate,filesort,temporary,disk_sort),node,message}],
                                 "planning_ms","execution_ms","raw" (the engine's JSON),"ms",
                                 "write"}; analyze runs it in a transaction that is rolled back,
                                 a statement that writes needs write (403 otherwise); 422 for
                                 more than one statement; see [Explain](/guide/database-insights#explain)
                                 With "saved": a saved query's ID or name instead of "sql" and
                                 "params" {name: value}: its text with each :name bound as a
                                 literal of the parameter's type (int, float, bool, string),
                                 run with the query's own write flag (writes: the project's
                                 admin); 422 for a missing or unknown parameter or a value
                                 not of its type; see [Saved queries](/guide/database-insights#saved-queries)
GET    /api/addons/{id}/queries     (viewer) {"queries":[{"id","name","description","sql","write",
                                 "params" [{name,type,default,help}],"kind","addon" (empty:
                                 every database of the kind),"shared","project","owner","by",
                                 "created","builtin","can_delete"}]}: the caller's own, the
                                 project's shared ones, then the built-in library of the kind
POST   /api/addons/{id}/queries     {"name","description","sql","write","params","shared","scope"
                                 (addon|kind)} (deployer; shared: in the project; write: the
                                 project's admin) save a query; every :name in the text must
                                 be a declared parameter and every parameter used; the same
                                 name in the same place replaces it; at most 50 per user and
                                 per project; in flotila/sql-queries/{project} and
                                 flotila/sql-queries/user/{name}
DELETE /api/addons/{id}/queries/{query}  (deployer) delete one's own or a shared query (one that
                                 writes: the project's admin); built-in ones 422
POST   /api/addons/{id}/connections/{pid}/cancel|terminate   (admin) cancel a client
                                 connection's query or close it; 404 for other processes;
                                 redis: /connections/{client id}/kill (CLIENT KILL ID);
                                 mysql, mariadb: KILL QUERY (cancel) or KILL CONNECTION
                                 (terminate) of a PROCESSLIST ID, in the audit log;
                                 mongodb: /connections/{opid}/kill (killOp of a client
                                 operation, 404 for others), in the audit log; rabbitmq,
                                 qdrant, redpanda: 422
GET    /api/addons/{id}/maintenance  postgres (deployer): {"schedule","next","running" (the run
                                 in progress or null),"runs" (the last 20, newest first:
                                 {"id","action","target","by","status","started","finished",
                                 "seconds","error"}),"warn_percent","fail_percent","data"
                                 {"xid_age","xid_percent" (of 2^31),"mxid_age","freeze_max_age",
                                 "autovacuum","tables" [{"schema","name","live_tuples",
                                 "dead_tuples","dead_pct","modified_since_analyze","last_vacuum",
                                 "last_autovacuum","last_analyze","last_autoanalyze",
                                 "vacuum_count","autovacuum_count","analyze_count",
                                 "autoanalyze_count","xid_age","autovacuum","bytes",
                                 "bloat_bytes","bloat_pct" (estimates; null without
                                 statistics)}],"indexes" [{"schema","table","name","method",
                                 "unique","primary","valid","scans","bytes","bloat_bytes",
                                 "bloat_pct"}],"running" (VACUUM and CREATE INDEX progress)}
                                 or null with "error" when the database is not running; 422
                                 for other kinds; see [Maintenance](/guide/database-insights#maintenance)
POST   /api/addons/{id}/maintenance  {"action":"vacuum|analyze|reindex","schema" (default
                                 public),"table" (vacuum, analyze; none: the whole
                                 database),"index" (reindex)} (admin): VACUUM (ANALYZE),
                                 ANALYZE or REINDEX INDEX CONCURRENTLY in the background, up
                                 to 2 hours → 202 with the run; 404 for a missing relation,
                                 422 for a wrong kind or a system schema, 409 while another
                                 run of the database is in progress or it is not running; in
                                 the audit log with the statement
GET    /api/addons/{id}/params  postgres, mysql, mariadb, mongodb, redis, valkey (deployer):
                                 {"addon","kind","params" [{"name","type" (int|float|bytes|
                                 duration|bool|enum|chars),"unit","min","max","values",
                                 "help","memory","set_parameter","min_major","value" (the
                                 database's),"current" (the running server's)}],"managed"
                                 [{"name","reason","current"}],"live_error" (not running or
                                 the read failed: no current values)}; 422 for other kinds
GET    /api/addon-params/{kind}    (viewer) a kind's allow list: {"kind","params" [{"name",
                                 "type","unit","min","max","values","help",…}],"managed"
                                 [{"name","reason"}]}; 404 for a kind without params
GET    /api/addons/{id}/extensions  postgres (deployer): {"addon","wanted" (pg_extensions),"allowed"
                                 (the allow list plus the image's extension),"pending" (wanted,
                                 not created yet),"tried","error" (the last create),
                                 "extensions" [{"name","default_version","installed_version"
                                 (empty: not installed),"comment","available" (in the image),
                                 "allowed","wanted","left" (installed, off the list),
                                 "droppable"}] (the allowed and the installed ones) or null
                                 with "live_error" when the database is not running; 422 for
                                 other kinds; see [Extensions in the database](/guide/database-engines#extensions-in-the-database)
DELETE /api/addons/{id}/extensions/{name}  (admin) DROP EXTENSION without CASCADE of one left
                                 installed → {"addon","dropped"}; 422 off the allow list, 409
                                 while it is in pg_extensions, pg_stat_statements while
                                 insights are on, objects depend on it or the database is
                                 not running; in the audit log
GET    /api/backups/repository  the primary backup repository (admin): {"configured",
                                 "repository" (a password in the URL masked as ***),
                                 "access_key_id","region","password_set",
                                 "secret_access_key_set","snapshots" (the Raft snapshot job is
                                 installed),"snapshots_encrypted" (it encrypts them to an
                                 operator's key),"backups" (databases and apps with scheduled
                                 backups),"test":{"req","status" (running, ok, initialized,
                                 failed),"init","by","started","finished","error"}}; the
                                 password and secret key are never returned
PUT    /api/backups/repository  {"repository","password" or "generate_password":true,
                                 "access_key_id","secret_access_key","region","init","test"}
                                 (admin): repository s3:… or rest:…; omitted (or empty)
                                 secrets keep the stored ones (access_key_id and region are set
                                 as sent); the masked address from GET
                                 keeps the stored one; then a test runs (unless "test":false;
                                 "init": create a repository when none is there) → the GET
                                 view plus "password" (a generated one, only here) and
                                 "warnings"; {"repository":""} removes it (409 while
                                 databases or apps back up); 409 while a key rotation runs,
                                 422 invalid fields, 502 when nomad/jobs cannot be written;
                                 see [The backup repository](/guide/database-backups#the-backup-repository)
POST   /api/backups/repository/test  {"init":false} (admin): test the primary repository
                                 again in a one-shot restic job (restic cat config; with
                                 init, restic init when there is none) → 202 {"test"}; 409
                                 when none is configured
GET    /api/backups/copy       the second backup repository (admin): {"configured","repository",
                                 "access_key_id","region","addons" (that copy to it)}; the
                                 password and secret key are never returned
PUT    /api/backups/copy       {"repository","password","access_key_id","secret_access_key",
                                 "region"} (admin): omitted secrets keep the stored ones; the
                                 copying databases' backup jobs get the new keys;
                                 {"repository":""} removes it (409 while databases copy);
                                 see [Backup retention and a second repository](/guide/database-backups#backup-retention-and-a-second-repository)
GET    /api/backups/repositories  (admin) the backup repositories [{"id" (primary, copy),
                                 "configured","repository","check":{"enabled","schedule",
                                 "read_data_percent","job","registered","running","next",
                                 "runs":[{"job","status","read_data_percent","error","started",
                                 "finished"}]},"rotation":{"id","status" (adding, storing,
                                 draining, removing, done, failed),"by","started","updated",
                                 "switched","finished","old_key","new_key","error","attempts",
                                 "waiting","retry"}}]; passwords are never returned
PUT    /api/backups/repositories/{repo}/check  {"enabled","schedule","read_data_percent"}
                                 (admin; omitted fields stay): the periodic restic check;
                                 schedule cron at most hourly (default "0 4 * * 0"), percent
                                 0-100 (default 5) → the repository; 422 otherwise
POST   /api/backups/repositories/{repo}/check  (admin) run a check now → 202 {"eval_id"};
                                 409 when the repository is not configured or checks are off
POST   /api/backups/repositories/{repo}/rotate-key  {"password"} optional (admin): start a key
                                 rotation → 202 {"rotation","password"} (the new password,
                                 only here); a failed one is retried with its password; 409
                                 while one is in progress or the repository is not
                                 configured, 422 for a password under 16 characters or the
                                 current one, 502 when the control plane may not write
                                 nomad/jobs; see [Repository checks and key rotation](/guide/database-backups#repository-checks-and-key-rotation)
POST   /api/addons/{id}/promote   {"member":1} (admin): that member becomes the primary; the
                                 old one restarts as its replica → {"primary","previous"};
                                 409 when it is the primary already
POST   /api/addons/{id}/move      {"pool":"db"} | {"node":"db-2"} (one server) | {"member":1,
                                 "node":"db-2"} (admin): copy the servers to other nodes while
                                 the database works → 202 {"addon","move":{"id","to","by",
                                 "status","reason","nodes","temp","held","moved","placement",
                                 "started","step_started"}}; status waiting, backing_up, moving,
                                 finishing or stopped (halfway: {} continues it, another target
                                 takes it elsewhere). GET /api/addons/{id} has it as addon.move,
                                 the last ones as addon.moves (succeeded, failed, stopped).
                                 422 for other kinds, a node without room, or one that holds
                                 another member; 409 while it moves, is busy or is there. Other
                                 changes of a moving database answer 409; see
                                 [Move a database](/guide/placement#move-a-database)
POST   /api/addons/{id}/resync    {"member":1} (admin): the replica copies the data from the
                                 primary again; 409 for the primary
POST   /api/addons/{id}/switch    {"from":"<db id>"} (deployer): the environment's apps that
                                 use "from" (links, ${{from.KEY}} in env and in the
                                 environment's env groups) use this database instead, and
                                 redeploy → {"apps","groups","skipped_groups","rollout","errors"}
POST   /api/addons/{id}/upgrade   {"name":"main-18","version":"18-alpine","switch":false} (admin):
                                 a major version upgrade into a new database (postgres, mysql,
                                 mariadb): backup, copy, row counts checked, switch → {"addon",
                                 "upgrade"}; 422 not a newer major, 409 name taken or an upgrade
                                 running; see [Major version upgrades](/guide/database-replicas#major-version-upgrades)
GET    /api/addons/{id}/upgrade   on the new database: {"upgrade": {from, from_version, status
                                 (backing_up | starting | copying | ready | switched | failed),
                                 error, tables: [{name, source, target}], switched, created,
                                 finished}, "logs"}; {} for other databases
POST   /hooks/{id}               push webhook; X-Hub-Signature-256 (GitHub)
                                 or X-Gitlab-Token, secret from GET /api/apps/{id}; → {"status":
                                 "building","build_id"} or {"status":"skipped","reason"} (no
                                 changed file matches source.watch_paths); a push to or the
                                 deletion of another branch of an app in previews.from answers
                                 the branch preview's result ({"status":"created"|"building"|
                                 "deleted"|"ignored","environment","branch",…})
                                 An event whose work takes longer than 7 s (opening a preview) is
                                 answered 202 {"status":"working"} and goes on; so for the two below
POST   /hooks/github/{name}      a GitHub App connection's webhook (push, pull_request)
POST   /hooks/git/{name}         a git connection's webhook (GitLab: push, tag push, merge
                                 request; Gitea/Forgejo: push, pull_request); a push answers
                                 {"status":"ok","builds":{app: build ID | "skipped: <reason>" |
                                 "error: ..."},"previews":{project: branch preview result}}
```

Git app: send `source` instead of `image`. The first PUT starts a build; the
app is deployed when it succeeds. `builder`: `auto` (default: the Dockerfile
when the context has one, Railpack otherwise), `dockerfile`, `railpack` or
`static` with `"static":{"dir","command","image","spa","redirects":[{"from","to","code"}]}`
(files served by Caddy, services without a command; see
[static sites](../guide/builds.md#static-sites)) ([git builds](../guide/builds.md)).
Later pushes build the pushed commit. `config_path`: a file in the
repository (services, cron, release, env) applied with each build
([config in the repository](../guide/builds.md#config-in-the-repository));
GET shows what the last build's file did in `repo_config`
(`build`, `path`, `managed`, `declared`, `missing`, `error`, `none`).
`keep_images` (1-1000): the newest build images kept in the build registry
(default: the cluster's, 20; [build images](../guide/builds.md#build-images)).
`watch_paths` (up to 50 globs from the repository root, `**`, `!` excludes):
a push builds only when one of its changed files matches; skipped pushes show
in the builds list ([watch paths](../guide/builds.md#watch-paths)).
`base_updates` (`off` default, `notify`, `rebuild`): each build records the
images its Dockerfile starts from (every stage's `FROM`, `COPY --from` of an
image) with their digests, or a Railpack plan's images; every 6 hours the
tag of each is looked up again, and a newer digest raises
`base_image_updated`; `rebuild` also starts a build of `ref`, at most once
a day (not for `upload` apps)
([base image updates](../guide/builds.md#base-image-updates)).
`build_args` (name -> value, plain, at most 50, values up to 4 KiB):
BuildKit build arguments (Railpack: plan variables). `build_secrets`: names
of the app's env keys given to the build as BuildKit secrets
(`RUN --mount=type=secret,id=NAME`); the values are never returned, and a
name not in the app's env (after env groups) is refused with 422, also by
`POST /api/apps/{id}/build`
([build arguments and secrets](../guide/builds.md#build-arguments-and-secrets)).
`platforms` (at most 4 of `linux/amd64`, `linux/arm64`, `linux/arm/v7`,
`linux/arm/v6`, `linux/386`, `linux/ppc64le`, `linux/s390x`,
`linux/riscv64`): build one image index with an image per platform; the
app's services, cron jobs, release and runs then run only on nodes of those
architectures (`${attr.cpu.arch}`). 422 when a service's pool has nodes but
none of them runs any of the platforms (a pool an autoscaling group serves
is not checked)
([multi-platform builds](../guide/builds.md#multi-platform-builds)).
`from_app` (alone, no other source field): the ID of a git app of the same
project (any environment) whose builds this app deploys: each successful
build of that app is deployed here too, through this app's freezes and
approvals; no builds, webhook or repository of its own. 422 for an app that
does not build (an image app, a follower: no chains) or one of another
project, and for a git app that others follow becoming a follower or an
image app. Saving one whose source has no image yet answers
`{"app","waiting":"build","from_app"}`. `GET /api/apps` lists `builds`
(a git app) and `from_app`
([apps that deploy another app's builds](../guide/builds.md#apps-that-deploy-another-app-s-builds)).

```json
PUT /api/apps/api
{
  "source": {"repo": "https://github.com/acme/api", "ref": "main", "builder": "auto",
             "dockerfile": "Dockerfile", "context": ".", "token": "<optional, write-only>"},
  "port": 8080,
  "domains": ["api.example.com"]
}
```

```json
PUT /api/apps/web
{
  "image": "ghcr.io/acme/web:1.4.2",
  "port": 3000,
  "domains": ["web.example.com"],
  "count": 2,
  "env": {"DATABASE_URL": "postgres://..."},
  "backup": {"kind": "postgres", "schedule": "0 3 * * *", "source": "postgres://..."}
}
```

Link a database: the app gets the connection URL as env (password never in
the job spec). Default env: `DATABASE_URL` (postgres/mysql), `REDIS_URL`.
`"replica": true` connects to a database's replicas (postgres, mysql, mariadb)
(read-only) instead; link it twice for both
(`{"addon": "maindb", "env": "DATABASE_REPLICA_URL", "replica": true}`).
`"pooled": true` connects through a postgres database's pooler (PgBouncer;
the database needs `pooler`; not together with `replica` or `database`).
`"database": "blog"` gives the app a database of its own inside the add-on
([A database per app](/guide/database-users#a-database-per-app)).

```json
PUT /api/apps/web
{"image": "ghcr.io/acme/web:1.4.2", "port": 3000,
 "addons": [{"addon": "maindb"}, {"addon": "cache", "env": "REDIS_URL"}]}
```

## Optimistic concurrency and idempotency keys

**ETags.** `GET /api/apps/{id}`, `GET /api/addons/{id}` and
`GET /api/projects/{project}` (and each project of `GET /api/projects`)
answer an `ETag` header and an `"etag"` field: a hash of the stored record
(an app's spec and the versions of its env and service env, never values).
Send it back as `If-Match` on `PUT`/`PATCH`/`DELETE` of the same record:
when somebody changed the record in between, the answer is `412` with
`{"error","code":"etag_mismatch","etag"}` (the current ETag, also in the
`ETag` header) and nothing is changed. The check and the write are one
check-and-set on the record's Nomad variable, so two writers with the same
ETag cannot both succeed. `If-Match: *` only requires the record to exist.
A successful write answers the new ETag. Requests without `If-Match`
behave as before. `flotila env set|unset` and `flotila apply` send it.

```sh
etag=$(curl -sI -H "Authorization: Bearer $T" $F/api/apps/shop--production--web | grep -i ^etag | cut -d' ' -f2 | tr -d '\r')
curl -X PATCH -H "Authorization: Bearer $T" -H "If-Match: $etag" \
  -d '{"image":"acme/web:1.5"}' $F/api/apps/shop--production--web   # 412 if it changed meanwhile
```

**Idempotency keys.** The POSTs that start or create something take an
`Idempotency-Key` header (1-255 printable ASCII characters, for example a
UUID): `POST /api/apps/{id}/build`, `/api/apps/{id}/runs`,
`/api/apps/{id}/backups`, `/api/apps/{id}/restore`, `/api/addons/{id}/backups`,
`/api/addons/{id}/restore`, `/api/addons/{id}/dumps`, `/api/import/compose|heroku|render`,
`/api/me/tokens` and `/api/users/{name}/tokens`. The first response is kept
for 24 hours per credential (API token, session, CI rule) and key; a retry
with the same key and the same request (method, path, query and body) gets
it again with `Idempotent-Replayed: true` instead of running twice. The
same key with a different request answers `422`; while the first request is
still running, `409` with `Retry-After`. Server errors (5xx), `409` and `429`
are not kept, so a retry runs again. The kept response is sealed with a key
derived from the Idempotency-Key, which is never stored.

## OpenAPI

`GET /api/openapi.json` (any signed-in user, token scope `read`) answers an
[OpenAPI 3.1](https://spec.openapis.org/oas/v3.1.0) document generated from
the control plane's own route table, so it always matches the running
version: every route with its method, path parameters, a summary from the
handler's name, the role it needs (`x-flotila-role`: viewer, deployer or
admin, in the request's project), the [token scope](/guide/sign-in#token-scopes)
(`x-flotila-scope`), the approval gate of writes that a protected environment
or a freeze can hold (`x-flotila-approval-gate`, answers 202 and 423), and the
routes without sign-in (`security: []`). The main records (`App`, `Database`,
`Project`, the app and database lists, `GET /api/system`) carry JSON Schemas
made from the Go types; other bodies are described in the list above.
Authentication: a bearer API token or the session cookie.

```sh
curl -H "Authorization: Bearer $FLOTILA_TOKEN" https://flotila.example.com/api/openapi.json > flotila-openapi.json
```

It works with OpenAPI tooling (client generators, Postman, Swagger UI) and as
the API's description for AI agents next to the [MCP endpoint](/guide/mcp).
The UI offers it as a download on the Account page.

## Response headers

Every response carries browser security headers (`Content-Security-Policy`,
`X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`,
`Referrer-Policy`, `Cross-Origin-Opener-Policy`, `Permissions-Policy`, and
`Strict-Transport-Security` over https); routes with a policy of their own,
such as public status pages, keep theirs. They only matter to browsers:
