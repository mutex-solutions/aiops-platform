// SPDX-License-Identifier: Apache-2.0

// Package sidecars is the definition of the sidecars key in its process form: the
// endpoint of the shared process of a remote plugin, or of an optional plugin that
// drives an upstream process, "available to a caller only while that instance is
// ready, so its consumer is PENDING and never FAILED" (03-c3-kernel.md:113). It is
// built at S2b, where the proxy of a remote plugin is its first consumer (ADR-063
// decision 39), with the two methods of ADR-041 decision 18 and the rest of ADR-047
// decisions 61 to 67. The key is class `-` (open).
//
// A consumer names the instances it waits for in its need, with
// kernel.NeedWith(Key, Instances{name}). A provider reads them with kernel.Intercepts
// from the caller of its availability check and of its view, admits the consumer
// while every instance it names is ready, and refuses Endpoint and Report of a name
// that the consumer did not declare. A consumer that names no instance is admitted
// while the provider is ACTIVE and can look nothing up.
//
// Ready is the provider's word. A consumer that gets no answer at an endpoint says so
// with Report(name, attempt); the provider holds the instance as not ready against
// that attempt value alone, asks the kernel to run the availability check again,
// which refuses the consumer, and offers the endpoint again later. A lookup that
// finds the name not ready returns ErrNotReady, and the provider asks for the check
// again in the same way. A provider asks through the key sidecarsRecheck of launch
// (ADR-041 decision 49); a test asks through Root.Notify of Key on the root of
// kerneltest (ADR-047 decision 67, its note of 2026-12-05).
//
// What a consumer does with ErrNotReady in its Apply (ADR-047 decision 67, its note of
// 2026-12-05): it holds that instance as not ready, makes no call to it, returns no
// error for it and waits. The check that the provider asked for refuses the consumer
// and the kernel unloads it, so the consumer is PENDING; a consumer that returned the
// error would be FAILED.
//
// Not declared here: the bound view per tenant, the leader and an instance per tenant,
// which stay with their steps (ADR-063 decision 39; ADR-041 decision 36).
//
// The package imports the standard library and sdk/kernel only.
package sidecars
