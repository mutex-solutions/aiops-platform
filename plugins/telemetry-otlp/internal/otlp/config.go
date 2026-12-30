// SPDX-License-Identifier: Apache-2.0

package otlp

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Config is the row config.
type Config struct {
	// Metrics, Traces and Logs are the receivers of the three signals. One with no endpoint is
	// not exported, and at least one has an endpoint.
	Metrics Target `json:"metrics" title:"Metrics receiver" description:"Where to export metrics. Leave its endpoint blank to disable metrics exports."`
	Traces  Target `json:"traces" title:"Trace receiver" description:"Where to export traces. Leave its endpoint blank to disable trace exports."`
	Logs    Target `json:"logs" title:"Log receiver" description:"Where to export logs. Leave its endpoint blank to disable log exports."`
	// Interval is the time between two exports of the series, and Flush the one between two of
	// the spans and of the log records. telemetry keeps the last 1,024 spans and log-export the
	// last 4,096 records, so more than that in one Flush are lost.
	Interval time.Duration `json:"interval" default:"15s" title:"Metrics export interval" description:"Time between metrics exports."`
	Flush    time.Duration `json:"flush" default:"1s" title:"Trace and log export interval" description:"Time between trace and log exports. Longer intervals can exceed the in-memory buffers and lose records."`
	// Timeout bounds one request.
	Timeout time.Duration `json:"timeout" default:"10s" title:"Export timeout" description:"Maximum time for one export request."`
}

// Target is one receiver.
type Target struct {
	// Endpoint is its whole address, such as https://collector.example.com:4318/v1/metrics.
	Endpoint string `json:"endpoint" title:"Receiver endpoint" description:"Full HTTP or HTTPS receiver URL, including its signal path, with no credentials or query string."`
	// Headers go with every request. A credential is a ${file:...} reference.
	Headers map[string]string `json:"headers" title:"Request headers" description:"Headers to send with each request. Put credential values in secret references, not inline text."`
	// CA is the PEM text of the certificates to trust in place of those of the system,
	// normally a ${file:...} reference.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificates to trust instead of the system certificate authorities for HTTPS."`
}

// check returns why t is refused. An error names the field and never its value.
func (t Target) check() error {
	u, err := url.Parse(t.Endpoint)
	switch {
	case t.Endpoint == "" && (len(t.Headers) > 0 || t.CA != ""):
		return errors.New("headers and ca belong to an endpoint, and there is none")
	case t.Endpoint == "":
		return nil
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || strings.Trim(u.Path, "/") == "":
		return errors.New("endpoint must be the whole http or https URL of the receiver, with its path")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("endpoint must hold no user, query or fragment: a credential goes in headers")
	case t.CA != "" && (u.Scheme != "https" || !x509.NewCertPool().AppendCertsFromPEM([]byte(t.CA))):
		return errors.New("ca must be PEM certificates, for an https endpoint")
	}
	for k, v := range t.Headers {
		if k == "" || strings.Trim(strings.ToLower(k), "abcdefghijklmnopqrstuvwxyz0123456789-") != "" ||
			strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) {
			return errors.New("headers must have names of letters, digits and hyphens, and values of printable ASCII with no line end")
		}
	}
	return nil
}

// Check returns why cfg is refused.
func (cfg *Config) Check() error {
	for name, t := range map[string]Target{"metrics": cfg.Metrics, "traces": cfg.Traces, "logs": cfg.Logs} {
		if err := t.check(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	switch {
	case cfg.Metrics.Endpoint == "" && cfg.Traces.Endpoint == "" && cfg.Logs.Endpoint == "":
		return errors.New("metrics, traces and logs have no endpoint: disable the row to export nothing")
	case cfg.Interval <= 0 || cfg.Flush <= 0 || cfg.Timeout <= 0:
		return errors.New("interval, flush and timeout must be more than 0")
	}
	return nil
}
