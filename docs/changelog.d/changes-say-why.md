### Upgrade notes

- **A node can no longer be cordoned where `kernel.leases` of the chart lists namespaces.** The upgrade takes the account `lease-cordon` and its right on nodes away, and `cordon-node` is no longer offered. Set `kernel.leases.nodes: true` in the values of the upgrade to keep it. Do so too while a node is still cordoned by an action whose rollback may be asked for: without the account you take the mark away by hand, with `kubectl uncordon`. A site with `allNamespaces: true`, and one without the chart, keeps the action. See #34.

### Added

- **`kernel.leases.nodes`** says whether an approved action may cordon a node, and `aiopsctl lease accounts --no-nodes` prints the accounts without that one. See #34.
- **A site can refuse a scale and a rollback of a workload that a GitOps controller owns**, with `kernel.leases.refuseManaged: true` or `refuseManaged` of the executor. Without it the plan names the owner and warns that the write will be undone, as before. See #34.

### Changed

- **A change that an executor refuses says why.** The refusal of `aiopsctl change request` and of `POST /v1/changes` has the reason, and so has the answer to a click in Slack. Where the target is the reason, such as a restart of a Deployment with the strategy `Recreate`, the request is also on record as a denied change, which `aiopsctl change show` and the timeline of the incident have. See #38.
- **The words of an executor in a change are scrubbed** of credentials and personal data, stand on one line and end after 1,000 characters. See #38.
