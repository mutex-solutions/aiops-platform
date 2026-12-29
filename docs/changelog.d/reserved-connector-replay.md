### Fixed

- **The connector scenario replays more than one pack in a run of `aiopsctl`.** Each replay boots with modules of its own, so it carries nothing over from the command or from the replay before it.
- **The connector scenario replays the packs of `contrib/`** and checks their signature as `plugin install` does. A draft is signed with a throwaway key that only the home of its replay trusts; `plugin verify` and `index compose --check` replay the signed artifact and accept the release key alone.
