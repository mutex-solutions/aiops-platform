// SPDX-License-Identifier: Apache-2.0

// A Go file in the directory of a Python plugin: a plugin.toml directory is a Python
// plugin, so step 3 runs no Go rule on it and step 4 runs no Go test of it (ADR-061
// decision 51; ADR-063 decision 17). The test beside it fails, so a step that runs it
// reports the failure.
package pyprobe
