# The web interface

The server has pages for people, under `/ui/` of its public listener: **Now** (tickets that wait, pages that
nobody acknowledged, whether anybody can be paged at all, open incidents), **Incidents**, and one incident with
its alerts, what the investigation found, its change, its pages and its history. The pages read. Acknowledging,
investigating and approving stay with `aiopsctl`, the API and chat. The design is [ADR-072](../adr/ADR-072-web-interface.md).

It is the row `web`, which ships **switched off**: it needs the address of your site and a client of your
issuer.

## What you need first

- **HTTPS in front of the public listener.** The server speaks plain HTTP, and the Compose files put no HTTPS in
  front of it. The cookie of a session is `Secure`, so put a proxy or an ingress with a certificate there.
- **The row `identity-oidc`**, which you have if people can sign in with `aiopsctl`. It says who a person is.
- **A client at your issuer** for these pages: confidential, authorization code flow with PKCE, with the redirect
  URL `<the address of the site>/ui/sign-in/back`.
- **The same audience.** `identity-oidc` takes the ID token of this client only if the client id is the audience
  of that row. If it is not, have the issuer put the audience of that row into an access token of this client,
  and set `token: access_token`. Do not add a second `identity-oidc` row for the same issuer with another
  audience: the two refuse each other's tokens.

## Switch it on

1. Hand the secret of the client to the site, on the internal listener, with a token of a `tenant-admin`:

   ```sh
   curl --cacert <certificate> -X PUT -H "Authorization: Bearer $AIOPS_API_TOKEN" --data-binary @client-secret \
     "https://localhost:8081/v1/admin/secrets/aiops%2Fweb/client-secret"
   ```

2. Add the row to the patch of the kernel (with Helm, under `kernel.patch` of the values), and start the kernel
   with it:

   ```yaml
   - id: web
     enabled: true
     config:
       publicURL: "https://aiops.example.com"   # as people type it, with no path
       issuer: "https://login.example.com"      # that of identity-oidc, byte for byte
       clientID: "aiops-web"
       clientSecret: "${secret:client-secret}"
   ```

3. Open `https://aiops.example.com/`.

| Field | Default | What it is |
|---|---|---|
| `publicURL` | | The https address of the public listener. `http` is taken for `localhost` alone |
| `issuer`, `clientID`, `clientSecret` | | The issuer and the client. The secret is required |
| `scopes` | none | Asked for beside `openid` |
| `token` | `id_token` | Or `access_token`, see above |
| `session` | `8h` | How long a session lasts from the sign-in, `24h` at most. Use does not make it longer |

## Who sees what

Each section of a page asks for the permission of the API route of the same data, by the roles that you bind
(`viewer`, `operator`, `approver`, `tenant-admin`): incidents, changes and pages need `viewer`, `operator` or
`approver`, and tickets `approver` or `tenant-admin`. A person with no role gets a page that names the subject to
bind.

Signing out ends the session here, not at your issuer. A new client secret ends every session. A person
whom the issuer locks out keeps a session until it ends; take the role away to stop them at once.
