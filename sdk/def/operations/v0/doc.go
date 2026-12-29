// SPDX-License-Identifier: Apache-2.0

// Package operations is the operations definition (ADR-061 decisions 14 to 19): the
// one library that writes a home, $AIOPS_HOME, under one write lock, and that the
// command rows of aiopsctl consume, and from S6a the plugin manager. The row that
// serves it is plugins/operations; the in-memory fake is in the fake package and the
// suite in the conformance package.
//
// At this minor the key serves the methods whose every step is built: Home, Render,
// VerifyProfile, InitProfile and SanitizeProfile (the profile commands, through the
// launcher's toolbox), AddTrust (trust add), GenerateKey (key generate), SignDist and
// UseDist (dist sign and dist use, on an OCI image reference), Pack, Sign, Push,
// Inspect and Verify (the OCI artifact of ADR-047 decision 1, its signature and its
// attestation as referrers, ADR-020 decisions 2, 9 and 24), New and Check (plugin new
// and plugin check, through the toolbox), and Gate, Install, Enable, Disable and
// Remove (plugin gate --against and the plugins of a profile, which ask the plugin
// manager of the process that runs the profile, ADR-067 decision 2). Pack and Verify run the suites of plugin check as Check runs
// them, and a binary that does not carry them reports the suite step as not built
// (ADR-060 decision 46). Build, added at 0.3, is dist build through the builder of
// the toolbox (ADR-044); Smoke, added at 0.4, is plugin smoke through the same builder,
// with which Verify builds in-process code since 0.4. Start and RenewKernel, added at
// 0.5, are plugin start and plugin renew-kernel, through Unit of the toolbox (ADR-061
// decisions 45, 46, 70 and 73); since 0.5 New, Check, Verify, Smoke and Inspect serve
// remote code too (ADR-061 decisions 50, 51 and 53 to 56). Purge, added at 0.7, is plugin
// purge, which the running process answers in the same way (ADR-061 decision 86).
// Agent, added at 0.8, is agent render and agent check, through the parts Run and Agent of the
// toolbox (ADR-061 decisions 89 and 90). AddIndex, ComposeIndex, SignIndex, VerifyIndex, Search
// and Resolve, of 0.8 too, are the index commands and plugin search (ADR-061 decision 88).
// ShowKey, added at 0.9, is key show: the fingerprint of a key file (ADR-073 decision 17).
// Caller.Patches, of 0.9 too, carries the running profile's --patch files into the composition;
// ErrLayer refuses a switch that the site layer or a --patch file overrides (ADR-073 decision 21).
// Site, also of 0.9, reads the site's additions, their rows and layers, and trust without writing or
// reporting config values (ADR-073 decisions 21 and 23). Suite revision 28 adds O72 and Site to G4.
package operations
