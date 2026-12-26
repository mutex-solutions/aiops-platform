// SPDX-License-Identifier: Apache-2.0

// Command gitops posts one notification with the code of a GitOps controller, for the sender-retry
// cases of test/senders: the notification engine that one controller links, with the ConfigMap
// that the plugin ships, or the forwarder of another one. It is a module of its own, whose path is
// under that of the second, since the forwarder is internal to it; nothing of the product links
// either.
//
//	gitops template <config map> <application.json> <url> <token>
//	gitops controller <event.json> <url> <token> <key>
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/argoproj/notifications-engine/pkg/api"
	"github.com/argoproj/notifications-engine/pkg/services"
	"github.com/fluxcd/notification-controller/internal/notifier"
	eventv1 "github.com/fluxcd/pkg/apis/event/v1beta1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 5 && args[0] == "template":
		return template(args[1], args[2], args[3], args[4])
	case len(args) == 5 && args[0] == "controller":
		return controller(args[1], args[2], args[3], args[4])
	}
	return fmt.Errorf("usage: gitops template <config map> <application> <url> <token> | gitops controller <event> <url> <token> <key>")
}

func read(name string, to any) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(b, to)
}

func template(config, application, url, token string) error {
	var cm corev1.ConfigMap
	var app, vars map[string]any
	if err := read(config, &cm); err != nil {
		return err
	}
	if err := read(application, &app); err != nil {
		return err
	}
	if err := yaml.Unmarshal([]byte(cm.Data["context"]), &vars); err != nil {
		return err
	}
	// The one thing that a site changes in the file.
	cm.Data["service.webhook.aiops"] = strings.Replace(cm.Data["service.webhook.aiops"], "https://aiops.example.com/v1/ingest/pillar-change:signal-ingest-gitops-webhook", url, 1)
	cfg, err := api.ParseConfig(&cm, &corev1.Secret{Data: map[string][]byte{"aiops-ingest-token": []byte(token)}})
	if err != nil {
		return err
	}
	engine, err := api.NewAPI(*cfg, func(obj map[string]any, _ services.Destination) map[string]any {
		return map[string]any{"app": obj, "context": vars}
	})
	if err != nil {
		return err
	}
	results, err := engine.RunTrigger("aiops-change", app)
	if err != nil {
		return err
	}
	for _, r := range results {
		if r.Triggered {
			return engine.Send(app, r.Templates, services.Destination{Service: "aiops"})
		}
	}
	return fmt.Errorf("the trigger does not fire")
}

func controller(event, url, token, key string) error {
	b, err := os.ReadFile(event)
	if err != nil {
		return err
	}
	var e eventv1.Event
	if err := json.Unmarshal(b, &e); err != nil {
		return err
	}
	f, err := notifier.NewForwarder(url, "", map[string]string{"Authorization": "Bearer " + token}, nil, []byte(key))
	if err != nil {
		return err
	}
	return f.Post(context.Background(), e)
}
