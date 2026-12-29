### Upgrade notes

- **The four stores of the chart have an init container** with the image of `objectStore`. With `global.imageRegistry`, give `tracesStore.initContainers` again with the image of your registry, or set it to `null` for no wait. The chart does not render before that, and says so.

### Fixed

- **The stores wait for the object store** in place of ending and starting again until it answers. At the first start of a site, that of profiles, of logs or of traces could end when the object store came up later.
- **`aiopsctl dist build` gives some 2.5 GB of memory back** before it compiles, which it held after its scan of the program.
