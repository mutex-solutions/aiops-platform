# External on-call provider

`aiops/on-call-provider-external` pages with an on-call engine that you run: GoAlert. The engine keeps the
schedules, the escalation and the ways to reach a person, and it goes on paging while the platform is down.
The platform keeps the incident, and this plugin joins the two. It was written after the API of v0.35.0.

The row is in the release image and in the bundle `aiops-oncall-external`, which no profile lists. Nothing
of the engine is in an image of ours.

## What it does

| Method | What becomes of it |
|---|---|
| The policy of a binding | A service of the engine, by its id, the last part of the address of its page. Whom it asks is its escalation policy |
| Page | One alert on that service for each incident. Its summary is the title of the page. Its details have the key, the priority and the link of the incident |
| Acknowledge | The alert is acknowledged, and the engine asks nobody more |
| Resolve | The alert is closed |
| Status | Open, acknowledged with the name of who did it, or closed. An open alert counts as unanswered once the last step of the last repeat had its time, or where the policy has no step |
| Who is on call | The users of each step of the service, the first step first |
| Heartbeat | A beat of a heartbeat monitor, and the address of a second one for the alert router |

An alert carries the tenant and the incident in its metadata, under the key `aiops`. By that the plugin finds
the alert again after an answer that was lost, also when somebody closed it meanwhile. It looks at the last
1000 alerts of the service. By that it also refuses a page of another tenant on the same engine.

What a person does with the engine reaches the incident within half a minute.

## Setup

Once, at the engine, as an administrator:

1. **Services.** Make a service with an escalation policy for each group of people that is to be paged.
2. **The key.** Under *Admin*, *API Keys*, make a GraphQL API key with the role `user` and exactly the
   document below. The engine binds the key to this text, so the key can do these six things and nothing
   else. A key has an end: write down when it is, since no page can leave after that. The monitor below
   pages for it.
3. **Heartbeat monitors**, optional. Make two on the service that is to hear of a dead alerting path, each
   with a timeout of 10 minutes: one that the platform beats, and one that the alert router beats itself.
   They are two so that a broken way to the platform is not hidden by the beats of the router. Without
   them a silence is told to the notifiers and pages nobody.

```graphql
query AiopsWho($service: ID!) {
  service(id: $service) { id onCallUsers { userID userName stepNumber } }
}
query AiopsFind($service: ID!) {
  service(id: $service) { id }
  alerts(input: {filterByServiceID: [$service], sort: dateID, first: 1000}) { nodes { id metaValue(key: "aiops") } }
}
mutation AiopsPage($input: CreateAlertInput!) {
  createAlert(input: $input) { id }
}
query AiopsLook($page: Int!) {
  alert(id: $page) {
    status
    metaValue(key: "aiops")
    state { lastEscalation stepNumber repeatCount }
    service { escalationPolicy { repeat steps { stepNumber delayMinutes } } }
    recentEvents(input: {limit: 100}) { nodes { message } }
  }
}
mutation AiopsSet($page: Int!, $status: AlertStatus!) {
  updateAlerts(input: {alertIDs: [$page], newStatus: $status}) { id }
}
query AiopsMonitor($monitor: ID!) {
  heartbeatMonitor(id: $monitor) { href timeoutMinutes muted }
}
```

Then at the platform:

1. `aiopsctl plugin install aiops-oncall-external` appends the bundle to the bundles of your profile, with the row off.
   Give the row its config in the profile layer, and turn it on with
   `aiopsctl plugin enable on-call-provider-external`:

       - id: on-call-provider-external
         config:
           endpoint: https://oncall.example.com
           heartbeat: {monitor: <id>, direct: <id>}

   On a site of the chart, put the row into `kernel.patch` and upgrade:

       kernel:
         patch: |
           - insert: [{id: on-call-provider-external, plugin: aiops/on-call-provider-external, roles: [worker], config: {endpoint: https://oncall.example.com, heartbeat: {monitor: <id>, direct: <id>}}}]

2. Store the key as the secret `api-key` of the plugin, for each tenant:
   `PUT /v1/admin/secrets/aiops%2Fon-call-provider-external/api-key`, whose body is the key alone, with no line
   end. A new key counts from the next call on.
3. Bind a service: `PUT /v1/oncall/bindings` with
   `{"match": "*", "provider": "on-call-provider-external", "policy": "<id of the service>", "pageMinPriority": "P2"}`.

## Config

| Field | Meaning |
|---|---|
| `endpoint` | The address of the engine, with the path that it is served under. With none the row uses the process `oncall-engine` of the site |
| `ca` | The PEM text of the authorities to trust in place of those of the system, normally `${file:...}` |
| `heartbeat.monitor` | The id of the monitor that the platform beats, the last part of its address |
| `heartbeat.direct` | The id of the monitor that the alert router beats |

Each tenant has a copy of the row and a key of its own. The engine knows no tenants: whoever has a key for this
document may page on every service. Tenants that must not see one another need an engine each. Where tenants have
monitors of their own, write `${secret:monitor}` in the config and store the id as that secret of each tenant.

## The engine beside the kernel

The chart and `deploy/compose/self-host-full.yaml` can run one engine as `oncall-engine`. Nothing runs unless
you name its image, by digest, at the registry of its project. For v0.35.0 that is
`docker.io/goalert/goalert:v0.35.0@sha256:f090a90538d7e61446aad245c21a7a1694d36d7b4f6c56fc55e9cc7405d9c03f`.
The engine needs a PostgreSQL database that you run, and a way out to whatever carries its messages.

In the chart, with the Secret `oncall-engine` holding `GOALERT_DB_URL` and `GOALERT_DATA_ENCRYPTION_KEY`:

    oncallEngine:
      image: docker.io/goalert/goalert:v0.35.0@sha256:f090a90538d7e61446aad245c21a7a1694d36d7b4f6c56fc55e9cc7405d9c03f
      port: 8081
      env: {GOALERT_LISTEN: ":8081", GOALERT_PUBLIC_URL: "https://oncall.example.com", GOALERT_DISABLE_HTTPS_REDIRECT: "true"}
      envSecret: oncall-engine
      egress: []   # the database and the carriers

In compose, set `AIOPS_ONCALL_ENGINE_IMAGE`, start the profile `oncall-engine`, and add a file of your own that
gives the service the same environment and a network with its database and a way out.

Leave `endpoint` empty and write the line of the process into `remote/sidecars.json` of the home of the site. The
attempt is 32 hexadecimal digits:

    {"tableVersion": 1, "endpoints": [{"name": "oncall-engine", "address": "oncall-engine:8081", "attempt": "00000000000000000000000000000001"}]}

Until the line is there, and while the process does not answer, the row registers no provider, and a page waits
and loses none of its attempts. The kernel speaks plain HTTP to the process on its own network, so the engine
must not redirect it, which is what `GOALERT_DISABLE_HTTPS_REDIRECT` is for.

## Tests

The tests reach no engine. `testdata/engine.cassette.jsonl` was written by hand after the schema and the source
of v0.35.0. `testdata/suite.cassette.jsonl` has the exchanges of the suite of `oncallProviders` with the engine
in memory of `internal/oncallreplay`. Nobody has run the plugin against a real engine in this repository.
