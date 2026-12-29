### Added

- **What happened on a node.** `tool-kubernetes-read` has the operation `node`: what started, ended or restarted on one node, by time, over all namespaces. An investigation of a container that was killed for memory now looks at its neighbours too. See #56.

### Fixed

- **The last answer knows how long it may be.** The model reads the number of tokens that its last answer may have, what it reasons included, and gives the cause and the next steps first. A site with its own words for the notice `answer-now` adds `{tokens}` to them. See #57.
