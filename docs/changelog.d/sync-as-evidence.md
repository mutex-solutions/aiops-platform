### Fixed

- **An investigation shows the GitOps sync it cites.** The incident in the web interface, the Incident dashboard and `aiopsctl incident show` give the application, revision, destination cluster and namespace, and sync time. The change opens in the web interface, in the Changes dashboard and with `aiopsctl change show`. See #46.
