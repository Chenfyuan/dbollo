# Single sign-on (OIDC / OAuth2, CAS, LDAP)

English | [中文](SSO.md)

Dbollo can use your company's identity system, so people sign in to the console with their company account:

| Type | For | How people sign in |
| --- | --- | --- |
| `oidc` | Keycloak, Okta, Azure AD / Entra ID, Authing, other IDaaS, and any in-house SSO that speaks OpenID Connect | Redirected to the identity system |
| `oauth2` | Older systems with OAuth 2.0 authorization code and a user-info endpoint but no OIDC | Redirected to the identity system |
| `cas` | Apereo CAS and anything speaking CAS 2.0 / 3.0 (common in Chinese companies and universities) | Redirected to CAS |
| `ldap` | OpenLDAP, Active Directory | Directory user name and password on Dbollo's login page |

You can configure several at once; the login page lists them all. Dbollo's own password login stays, and can be kept for administrators only as an emergency way in.

Everything company-specific (addresses, client id, secrets, bind account, filters) lives in one YAML file that whoever deploys Dbollo fills in. None of it is in the code or the image.

## Contents

- [Quick start](#quick-start)
- [The config file](#the-config-file)
- [OIDC](#oidc)
- [OAuth 2.0](#oauth-20)
- [CAS](#cas)
- [LDAP / Active Directory](#ldap--active-directory)
- [Accounts and role mapping](#accounts-and-role-mapping)
- [Password login and the emergency way in](#password-login-and-the-emergency-way-in)
- [Signing out](#signing-out)
- [Replicas and reverse proxies](#replicas-and-reverse-proxies)
- [Security](#security)
- [Troubleshooting](#troubleshooting)
- [Trying it locally and tests](#trying-it-locally-and-tests)
- [Known limitations](#known-limitations)

## Quick start

1. Register Dbollo as an application in your identity system, with the callback (redirect) address `https://<dbollo>/api/auth/<id>/callback`, where `<id>` is the provider's `id` below.
2. Write `auth.yaml`:

   ```yaml
   publicUrl: https://dbollo.example.com
   passwordLogin: admins          # only admins may still use a Dbollo password
   providers:
     - id: corp
       type: oidc
       name: Company account
       issuer: https://sso.example.com/realms/main
       clientId: dbollo
       clientSecret: ${DBOLLO_OIDC_SECRET}
       groupsAttribute: groups
       adminGroups: [dbollo-admins]
   ```

3. Start Dbollo with it, passing secrets as environment variables:

   ```bash
   DBOLLO_OIDC_SECRET='...' dbollo -auth-config /etc/dbollo/auth.yaml
   # or DBOLLO_AUTH_CONFIG=/etc/dbollo/auth.yaml
   ```

   The start-up log lists what was loaded:

   ```
   single sign-on: corp (oidc, Company account)
   single sign-on: password login for admins
   ```

4. Open the console: the login page shows "使用 Company account 登录". The account is created on first sign-in.

## The config file

Named by `-auth-config` or `DBOLLO_AUTH_CONFIG`. Without it there is no single sign-on and nothing changes.

**Environment variables**: any value may be written as `${NAME}` and is replaced with that environment variable at start-up. A variable that is not set stops Dbollo from starting, so a missing secret shows up at once instead of at the first sign-in. The substitution happens after the YAML is parsed, so a secret containing quotes, `#` or `: ` cannot break the file.

**Typos**: unknown keys (say `clientID` for `clientId`) are an error, and Dbollo refuses to start.

### Top level

| Key | Default | Meaning |
| --- | --- | --- |
| `publicUrl` | required with OIDC, OAuth2 or CAS | The address people open the console at, e.g. `https://dbollo.example.com`. Callback, CAS service and post-logout addresses are built from it, never from the request's `Host` or `X-Forwarded-Host` (a client can forge both, which allowed taking over CAS accounts). Dbollo refuses to start with one of these providers and no `publicUrl`; with LDAP only it may stay empty |
| `passwordLogin` | `all` | Who may still sign in with a Dbollo password: `all`; `admins` (recommended, as the emergency way in); `off` (needs at least one provider) |
| `providers` | none | The sign-in methods |

### Keys every provider has

| Key | Default | Meaning |
| --- | --- | --- |
| `id` | required | Lower-case letters, digits, `_`, `-`, up to 32. Part of the callback address and recorded on accounts as their source: **do not change it once in use** |
| `type` | required | `oidc`, `oauth2`, `cas` or `ldap` |
| `name` | the `id` | Label on the login page |
| `usernameAttribute` | per type | Claim / attribute used as the Dbollo user name |
| `displayAttribute` | per type | Claim / attribute used as the display name |
| `groupsAttribute` | none | Claim / attribute holding groups, roles or departments, for role mapping |
| `keepUsernameCase` | `false` | User names are lower-cased by default, so `Alice` and `alice` are one account; `true` keeps them as sent |
| `autoCreate` | `true` | Create the account on first sign-in. With `false`, an administrator creates it first (see below) |
| `linkLocalUsers` | `false` | Let single sign-on take over a Dbollo password account of the same name; see [same-name local accounts](#same-name-local-accounts) |
| `linkProviders` | none | Let this provider sign in to accounts of the same name created by other providers (their `id`s); see [same names in several providers](#same-names-in-several-providers) |
| `shortGroupNames` | `false` | Also match DN and path groups by their short name (the `cn` value or the last part of the path); see [app roles](#app-roles). Only for identity systems where only admins create groups |
| `allowUnverifiedEmail` | `false` | Let an OIDC sign-in that uses `email` as the user name through when the identity system has not verified the address (`email_verified` is not `true`) |
| `allowedGroups` | none | When set, only members of these groups may sign in |
| `adminGroups` | none | Members of these groups are Dbollo administrators |
| `roles` | none | Group to app role mapping |
| `defaultRoles` | none | App roles everyone signing in this way gets |

Nested claims use dots, such as Keycloak's `realm_access.roles`; a claim whose own name has dots (`https://example.com/groups`) also works.

User names may contain letters, digits and `_ . @ -`, up to 64 characters, so an e-mail address works as a user name.

## OIDC

```yaml
- id: corp
  type: oidc
  name: Company account
  issuer: https://sso.example.com/realms/main
  clientId: dbollo
  clientSecret: ${DBOLLO_OIDC_SECRET}
  scopes: [openid, profile, email, groups]   # default openid profile email
  usernameAttribute: preferred_username     # default; email, sub or an employee id claim also work, see below
  displayAttribute: name                    # default
  groupsAttribute: groups
```

| Key | Meaning |
| --- | --- |
| `issuer` | Required. Dbollo reads `{issuer}/.well-known/openid-configuration` for the authorization, token, user-info, logout and key endpoints |
| `clientId` / `clientSecret` | Required / optional. A public client may leave the secret out; Dbollo always uses PKCE |
| `redirectUrl` | Default `{publicUrl}/api/auth/{id}/callback` |
| `scopes` | Default `openid profile email`. Some identity systems need an extra scope, such as `groups`, to send groups |
| `authUrl` / `tokenUrl` / `userInfoUrl` / `logoutUrl` | Usually left out; override the discovered endpoints |
| `authStyle` | Where the client secret goes: `auto` (default, tries both), `header` (HTTP Basic) or `params` (form fields) |

**Flow**: authorization code with PKCE (S256), `state` and `nonce`. Dbollo checks the ID token's signature against the published keys, its issuer, audience, expiry and nonce. Many identity systems leave groups out of the ID token; Dbollo then asks the user-info endpoint for them (and checks both have the same `sub`).

**Which claim to use as the user name**: the user name decides which Dbollo account someone signs in to, so pick a claim people cannot change themselves.

- `preferred_username` (default): section 5.7 of the OIDC spec says it is neither unique nor stable, and some identity systems let users edit it. Keycloak does not by default (realm setting "Edit username" off); in Azure AD it is the UPN, which admins manage. Use it once you know your identity system does not let users change it;
- `email`: Dbollo requires the identity system to have verified the address, that is `email_verified` is `true` in the ID token or user info; otherwise sign-in is refused, since many systems let people type any address, a colleague's included. If your system sends no such claim and admins manage the addresses, set `allowUnverifiedEmail: true`;
- `sub` or an employee id claim: the safest, but user names are then ids.

Dbollo refuses an ID token without `sub`, and user info without `sub` or with a different one.

**In the identity system**:

- Redirect URI: `https://dbollo.example.com/api/auth/corp/callback`
- Post-logout redirect URI: `https://dbollo.example.com/login`
- Put groups in the ID token or user info: in Keycloak add a "Group Membership" mapper to the client (turn off Full group path); in Azure AD add a groups claim under Token configuration; in Okta add a `groups` claim to the authorization server

**Keycloak roles instead of groups**: `groupsAttribute: realm_access.roles` (realm roles) or `resource_access.dbollo.roles` (client roles).

**Azure AD / Entra ID**: `issuer: https://login.microsoftonline.com/<tenant id>/v2.0`, usually `usernameAttribute: preferred_username` (the UPN). Group claims are object ids by default; use the ids in `roles`.

## OAuth 2.0

For systems without OIDC that offer an authorization code flow and a user-info endpoint (some in-house SSOs, Gitea, and so on).

```yaml
- id: legacy
  type: oauth2
  name: Unified login
  clientId: dbollo
  clientSecret: ${DBOLLO_OAUTH_SECRET}
  authUrl: https://sso.example.com/oauth2/authorize
  tokenUrl: https://sso.example.com/oauth2/token
  userInfoUrl: https://sso.example.com/oauth2/userinfo
  scopes: [user]
  usernameAttribute: username        # default username
  displayAttribute: name             # default name
  groupsAttribute: data.departments  # dots for nested fields
  logoutUrl: https://sso.example.com/logout   # optional, opened on sign-out
```

`authUrl`, `tokenUrl` and `userInfoUrl` are required. The user-info endpoint must return a JSON object; Dbollo calls it with `Authorization: Bearer <access_token>`. PKCE and `state` are used here too.

## CAS

```yaml
- id: cas
  type: cas
  name: Campus login
  serverUrl: https://cas.example.com/cas
  casVersion: 3                # default 3 (/p3/serviceValidate, with attributes); 2 for old servers
  usernameAttribute: ""        # default: <cas:user>; or an attribute such as employeeNumber
  displayAttribute: cn         # default cn
  groupsAttribute: memberOf
```

| Key | Meaning |
| --- | --- |
| `serverUrl` | Required: the CAS root (`/login`, `/logout`, `/p3/serviceValidate` are under it) |
| `serviceUrl` | Default `{publicUrl}/api/auth/{id}/callback` |
| `casVersion` | `3` (default) or `2`. CAS 2's `/serviceValidate` usually returns no attributes, so groups cannot be mapped |

**In CAS**: register Dbollo as a service whose `serviceId` matches the callback address (Dbollo appends `?state=...`) and the post-logout address, e.g. `^https://dbollo\.example\.com/(api/auth/.*|login)$`, and release the display-name and group attributes (such as `cn`, `memberOf`) in its attribute release policy.

When attribute values are LDAP DNs (`cn=pay-team,ou=groups,dc=example,dc=com`), role rules may name either the full DN or just `pay-team`.

## LDAP / Active Directory

LDAP does not redirect: people pick it on Dbollo's login page and enter their directory user name and password.

```yaml
- id: ad
  type: ldap
  name: Domain account
  url: ldaps://ad.example.com:636        # or ldap://...:389 with startTLS
  bindDN: CN=svc-dbollo,OU=Service,DC=example,DC=com
  bindPassword: ${DBOLLO_LDAP_BIND_PASSWORD}
  baseDN: OU=Staff,DC=example,DC=com
  userFilter: (&(objectClass=user)(sAMAccountName={username}))
  usernameAttribute: sAMAccountName
  displayAttribute: displayName
  groupsAttribute: memberOf              # AD lists groups on the user entry
  # memberOf holds full DNs, so the rules name full DNs too
  allowedGroups: ["CN=Dbollo-Users,OU=Groups,DC=example,DC=com"]
  adminGroups: ["CN=Dbollo-Admins,OU=Groups,DC=example,DC=com"]
```

A typical OpenLDAP setup searches group entries for the member:

```yaml
- id: ldap
  type: ldap
  name: LDAP
  url: ldap://ldap.example.com:389
  startTLS: true
  bindDN: cn=dbollo,dc=example,dc=org
  bindPassword: ${DBOLLO_LDAP_BIND_PASSWORD}
  baseDN: ou=people,dc=example,dc=org
  userFilter: (uid={username})                 # default
  groupBaseDN: ou=groups,dc=example,dc=org
  groupFilter: (|(member={dn})(uniqueMember={dn})(memberUid={username}))   # default
  groupNameAttribute: cn                       # default
```

| Key | Default | Meaning |
| --- | --- | --- |
| `url` | required | `ldap://host:389` or `ldaps://host:636` |
| `startTLS` | `false` | Upgrade `ldap://` to TLS |
| `caFile` | system roots | PEM bundle for a self-signed or internal CA |
| `insecureSkipVerify` | `false` | Skip certificate checks; testing only |
| `bindDN` / `bindPassword` | anonymous | Service account used to find users and groups; set both. Read-only is enough |
| `baseDN` | required | Where users live |
| `userFilter` | `(uid={username})` | Must contain `{username}`. AD: `(sAMAccountName={username})` or `(userPrincipalName={username})` |
| `groupBaseDN` | none | When set, groups are searched here |
| `groupFilter` | see above | May use `{dn}` (the user's DN) and `{username}` |
| `groupNameAttribute` | `cn` | Attribute holding a group's name |
| `timeout` | `10s` | Connect and query timeout |

**Flow**: bind as the service account → find the user with `userFilter` (exactly one entry) → bind as the user's DN with the password given → search groups as the service account. The user name is escaped for LDAP filters, so it cannot inject one; an empty password is refused outright (many servers treat it as an anonymous bind and "succeed").

A wrong user name and a wrong password get the same message, so nobody can probe which accounts exist. Configuration problems (wrong service password, server unreachable) are shown on the login page and logged on the server.

## Accounts and role mapping

### Accounts are created on first sign-in

Dbollo creates the account from the user name and display name the identity system sends, and records its source (the provider `id`; updated to the latest one if the same person signs in another way). Such accounts:

- have no Dbollo password and cannot use password login; Account settings shows no password form;
- are tagged "单点登录 · id" on the Users page;
- get their display name refreshed on every sign-in.

With `autoCreate: false`, someone without an account is told the account has not been opened in Dbollo yet. If an administrator creates the account in the console, `linkLocalUsers: true` is also needed for single sign-on to use it (next section).

### Same-name local accounts

If the identity system's user name matches an existing Dbollo password account, sign-in is **refused** by default ("用户名已被 Dbollo 本地账号占用"). Otherwise anyone called `admin` in the identity system would become Dbollo's admin.

When you know both are the same person (say, while moving from passwords to single sign-on), set `linkLocalUsers: true` so single sign-on uses that account. After that:

- the account's password still works;
- `adminGroups` **never** changes a password account's admin flag, so the emergency admin cannot be demoted;
- app roles are synced from groups as usual.

### Same names in several providers

With several providers, a single sign-on account only takes sign-ins from the provider that created it (shown as "单点登录 · id" in the user list). A user of another provider with the same name is **refused** by default ("账号属于身份源 xxx，不能用 yyy 登录"). The same name in two identity systems is not necessarily the same person: on an OAuth2 site with self-service sign-up or editable nicknames, anyone can take an admin's name.

When you know the users of both systems are the same people (say, moving from CAS to OIDC with employee ids as user names), list on the new provider which providers' accounts it may use:

```yaml
- id: corp           # the new OIDC provider
  type: oidc
  linkProviders: [cas]
```

`corp` may then sign in to accounts `cas` created; the accounts still belong to `cas`. For the other way round as well, add `linkProviders: [corp]` to `cas`. A linked provider with `adminGroups` also syncs those accounts' admin flag.

### Administrators

With `adminGroups`, a single sign-on account's admin flag follows the groups on every sign-in: granted while in a group, removed at the next sign-in after leaving it. Without it the flag is left alone (new accounts start as normal users).

### App roles

```yaml
roles:
  - { group: pay-team,  app: payment-gateway, role: editor }
  - { group: pay-leads, app: payment-gateway, role: owner }
  - { group: sre,       app: "*",             role: viewer }   # * means every app
defaultRoles:
  - { app: docs-site, role: viewer }
```

- Roles are `viewer`, `editor` and `owner`;
- when several rules match, each app gets the highest role;
- group names match without regard to case, by the full name: when the identity system sends DNs (`cn=pay-team,ou=groups,dc=x`) or paths (`/dept/pay-team`), rules name the full DN or path too. For LDAP groups found under `groupBaseDN`, the value of `groupNameAttribute` (default `cn`) counts as a name as well, so point `groupBaseDN` at a place where only admins create groups;
- with `shortGroupNames: true`, DNs and paths also match by their short name (the `cn` value or the last part), as in 1.3 and earlier. Only turn it on where only admins create groups: otherwise anyone who creates a group of that name anywhere (a Keycloak subgroup, a delegated AD OU) gets its roles, admin included;
- an `app` that does not exist is ignored and takes effect at the first sign-in after it is created; `*` covers the apps that exist at sign-in.

**Sync**: on every sign-in Dbollo works out the roles the person should have from their groups.

- Roles granted by mapping are raised, lowered or removed as groups change;
- roles an owner set by hand under "成员与权限" in the console **win**: sync never touches them, and setting one by hand turns that entry into a manual one;
- sync never leaves an app without an owner; in that case the role stays;
- each change is audited (`member.sso_sync`); new accounts are audited as `user.sso_create`.

Sync happens only at sign-in. After someone leaves a group, sessions they already have stay valid until they sign in again or the session expires (12 hours by default). To take access away at once, change it in the console.

## Password login and the emergency way in

`passwordLogin` controls Dbollo's own passwords:

| Value | Login page | When |
| --- | --- | --- |
| `all` | Sign-in buttons and the password form | During a migration, with local accounts and single sign-on side by side |
| `admins` | Sign-in buttons; the password form sits behind "管理员用 Dbollo 密码登录" and only admins may use it | **Recommended**. Admins can still get in when the identity system is down |
| `off` | Single sign-on only | Everything goes through the identity system; nobody can open the console while it is down (clients fetching config are not affected) |

LDAP sign-in is not affected by `passwordLogin`: it checks the directory password.

Keep the `admin` account as the emergency way in, with a strong password (`DBOLLO_ADMIN_PASSWORD`), and don't use it day to day.

## Signing out

- OIDC: the browser goes to the identity system's `end_session_endpoint` (with `id_token_hint`), which ends its session and returns to Dbollo's login page. Register `{publicUrl}/login` as a post-logout redirect URI;
- OAuth 2.0: the same when `logoutUrl` is set; otherwise only Dbollo's session ends;
- CAS: the browser goes to `{serverUrl}/logout?service={publicUrl}/login`;
- LDAP: only Dbollo's session ends.

Logout initiated by the identity system (OIDC back-channel logout, CAS single logout callbacks) is not supported yet: signing out there does not end the Dbollo session at once.

## Replicas and reverse proxies

- The short-lived sign-in state (state, nonce, PKCE verifier) is kept encrypted in a browser cookie, sealed with the master key all replicas share, so a sign-in started on one replica can finish on another. No sticky sessions needed;
- give every replica the same `auth.yaml`;
- with OIDC, OAuth2 or CAS, `publicUrl` is required: set it to the address people open in the browser (the reverse proxy's public address), the same on every replica. The sign-in state cookie is `Secure` over HTTPS (including `X-Forwarded-Proto: https` from the proxy);
- Dbollo honours `HTTPS_PROXY` / `NO_PROXY` when calling the identity system; add an internal identity system to `NO_PROXY`.

## Security

- OIDC / OAuth2 always use the authorization code flow with PKCE (S256) and a single-use `state`; OIDC also checks the `nonce`, signature, issuer, audience and expiry;
- CAS carries the `state` inside the service address, so a ticket issued to someone else cannot finish a sign-in in your browser;
- sign-in state cookie: AES-GCM encrypted, HttpOnly, `SameSite=Lax`, sent only under `/api/auth/`, expires after 10 minutes, single use;
- after the callback Dbollo only returns to paths inside the console (`//evil.com`, `https://...` and `/api/...` are refused);
- the session cookie is still HttpOnly and `SameSite=Strict`. Since the callback arrives from the identity system's site, the callback page moves on with a same-site navigation so the Strict cookie is sent on the next request;
- LDAP escapes the user name in filters, refuses empty passwords and gives the same answer for a wrong user name or password;
- same-name local accounts are not taken over by default, and group rules never demote a local admin; neither are same-name accounts of another provider (`linkProviders`);
- groups match by their full DN or path, not their short name; OIDC needs `email_verified` when the email is the user name, and `sub` in both the ID token and user info;
- secrets can come from environment variables only and need not be written in the file; the sign-in methods endpoint returns only each provider's `id`, type and name.

## Troubleshooting

When sign-in fails, the login page shows why and the server logs `sign-in via <id> failed: ...`. Common cases:

| Message | Cause |
| --- | --- |
| 连不上身份系统 (cannot reach the identity system) | Wrong `issuer`, or Dbollo cannot reach it (internal DNS, proxy, certificates). `issuer` must equal the discovery document's `issuer` exactly, trailing `/` included |
| 用授权码换令牌失败：invalid_client | Wrong client id or secret, or `authStyle` should be `header` / `params` |
| 用授权码换令牌失败：invalid_grant | The callback address differs from the registered one, or the code was used already (the callback page was reloaded) |
| 身份系统没有返回用户名 (no user name) | The `usernameAttribute` claim is missing; check the claims in the identity system's token tools |
| 登录状态不匹配 / 已过期 (state mismatch / expired) | The login page was open for more than 10 minutes, or the browser blocked the cookie; start again from the login page |
| 你的账号没有使用 Dbollo 的权限 (not allowed) | Not in `allowedGroups`; check that `groupsAttribute` really reads the groups |
| 用户名已被 Dbollo 本地账号占用 (name taken by a local account) | See [same-name local accounts](#same-name-local-accounts) |
| CAS 票据校验失败：INVALID_SERVICE | The `serviceId` registered in CAS does not match Dbollo's callback address |
| LDAP 服务账号绑定失败 (service bind failed) | Wrong `bindDN` / `bindPassword` |
| LDAP 里有多个同名用户 (several users match) | `userFilter` is too broad; add conditions such as `objectClass` |

If groups have no effect, first check that the identity system actually sends them: for OIDC look at the claim names in the ID token or user info; for CAS, the attribute release policy; for LDAP, run `ldapsearch` with the same filter.

## Trying it locally and tests

[`deploy/sso-dev`](../deploy/sso-dev) has test identity systems: Keycloak (OIDC), Apereo CAS and OpenLDAP, with users alice / bob / carol and a few groups.

```bash
cd deploy/sso-dev
docker compose up -d
KEYCLOAK_SECRET=dbollo-dev-secret LDAP_BIND_PASSWORD=dbollo-bind \
  go run ../../server/cmd/dbollo -demo -auth-config auth.yaml
# open http://localhost:8080 and sign in as alice / alice123 or bob / bob123
```

`./run.sh` starts them and Dbollo, then goes through sign-in, account creation, group mapping, manual roles winning, sign-out (checking the identity system's session ended too) and the refusals the way a browser does: 30 checks. CI runs it on every push.

Unit tests need no outside services: `server/internal/sso/ssotest` is a fake OIDC + CAS server, and `go test ./...` uses it to test the whole flow and the attacks (forged callback, wrong or replayed state, wrong nonce, redirects off-site). LDAP tests run when `DBOLLO_TEST_LDAP_URL` is set.

## Known limitations

- No SAML 2.0;
- no logout pushed by the identity system (back-channel logout, CAS single logout);
- groups and roles are synced at sign-in only, never fetched on a schedule;
- users deleted or disabled in the identity system are not removed: they can no longer sign in, but their Dbollo account and existing sessions (up to 12 hours) remain. To cut them off at once, an admin disables or deletes the account under Users & environments: their sessions end right away, single sign-on refuses them from then on, and a deleted account is never recreated;
- LDAP sign-in has no per-account attempt limit and relies on the directory's own lockout policy; each replica slows down an address that keeps failing;
- changing `auth.yaml` needs a restart.
