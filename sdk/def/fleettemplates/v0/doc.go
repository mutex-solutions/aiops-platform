// SPDX-License-Identifier: Apache-2.0

// Package fleettemplates is the registry of the templates of the agent configuration that a
// fleet serves (00-decisions.md:239; 04-c3-agent-fleet-gateway.md section 2.4). A template is a
// contribution: one row, one pipeline, with its feature key, its tier floor and its default. The
// provider of Key is the dispatcher, the only caller of a template, and Compose is a pure
// function of its Input: it reads the input and the templates that Input.Composer names, and
// nothing else, so every agent with one Input.Key gets the same bytes.
//
// The dispatcher holds what no template can skip: it escapes every string of a document, writes
// the four writers with their credentials, wraps each pipeline in a block of its own, parses what
// it composed before it returns, and composes nothing without the template SelfMonitoring.
package fleettemplates
