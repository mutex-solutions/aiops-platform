// SPDX-License-Identifier: Apache-2.0

package toolkubernetesread_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// TestMain names a proxy that nobody serves: net/http reads the variable once in a process, at the
// first request, so a test that sets it may come too late.
func TestMain(m *testing.M) {
	_ = os.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	os.Exit(m.Run())
}

// holdsNone fails the test when text has one of the words.
func holdsNone(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(text, w) {
			t.Errorf("the text holds %q:\n%s", w, text)
		}
	}
}

func holdsAll(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(text, w) {
			t.Errorf("the text holds no %q:\n%s", w, text)
		}
	}
}

// No Secret is read in any form, by its kind or through the name of something else, and no object of
// access control either. Nothing leaves for the cluster.
func TestNoSecretIsRead(t *testing.T) {
	srv := serve(t)
	shop(srv)
	srv.add("/api/v1/secrets", `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"shop"},"data":{"password":"aHVudGVyMg=="}}`)
	s := open(t, srv, nil)
	spec, err := s.tool().Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []object{
		{"operation": "get", "kind": "Secret", "namespace": "shop", "name": "db"},
		{"operation": "list", "kind": "Secret"},
		{"operation": "list", "kind": "secrets"},
		{"operation": "list", "kind": "ServiceAccount"},
		{"operation": "list", "kind": "ControllerRevision"},
		{"operation": "list", "kind": "Event"},
		{"operation": "rollout", "kind": "Secret", "namespace": "shop", "name": "db"},
		{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "../secrets/db"},
		{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "%2e%2e%2fsecrets%2fdb"},
		{"operation": "get", "kind": "Pod", "namespace": "shop/secrets/db?x=", "name": "x"},
		{"operation": "get", "kind": "Namespace", "name": "shop/secrets"},
		{"operation": "logs", "namespace": "shop", "pod": "../secrets/db", "container": "app", "since": "2026-12-23T07:00:00Z", "limit": 1},
		{"operation": "node", "name": "../secrets/db", "since": "2026-12-23T07:00:00Z", "limit": 1},
	} {
		if err := spec.CheckArgs(requests([]object{args})[0].Args); err == nil {
			t.Errorf("the spec takes %v", args)
		}
		s.ends(tools.Refused, args) // and so does the tool, without a dispatcher
	}
	if got := srv.requests(); len(got) != 0 {
		t.Errorf("the cluster was asked %q", got)
	}
}

// ADR-053 decision 13: of a ConfigMap the metadata, and for each key the name, the size and the first
// 12 digits of the hash, in every operation and in no other place of the answer.
func TestTheValuesOfAConfigMapAreWithheld(t *testing.T) {
	srv := serve(t)
	srv.add("/api/v1/configmaps", `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"app","namespace":"shop","labels":{"team":"payments"},`+
		`"managedFields":[{"manager":"kubectl","fieldsV1":{"f:data":{}}}],`+
		`"annotations":{"owner":"payments","kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"dsn\":\"postgres://u:hunter2@db\"}}",`+
		`"example.com/original":"{\"apiVersion\":\"v1\",\"data\":{\"dsn\":\"postgres://u:hunter2@db\"}}","example.com/packed":"`+strings.Repeat("hunter2", 100)+`"}},`+
		`"data":{"dsn":"postgres://u:hunter2@db","empty":""},"binaryData":{"blob":"aHVudGVyMg=="}}`)
	s := open(t, srv, nil)
	got := s.ends(tools.OK, object{"operation": "get", "kind": "ConfigMap", "namespace": "shop", "name": "app"})
	holdsNone(t, got, "hunter2", "aHVudGVyMg", "last-applied", "managedFields", "f:data")
	// The hashes are those of sha256sum over the bytes of each value.
	holdsAll(t, got, "team: payments", "owner: payments", "dsn: 23 bytes, sha256 ", "empty: 0 bytes, sha256 e3b0c44298fc\n", "blob: 7 bytes, sha256 f52fbd32b2b3\n",
		"example.com/original: ", "example.com/packed: 700 bytes, sha256 ")
	if !regexp.MustCompile(`dsn: 23 bytes, sha256 [0-9a-f]{12}\n`).MatchString(got) {
		t.Errorf("the digest of dsn is not 12 digits:\n%s", got)
	}
	got = s.ends(tools.OK, object{"operation": "list", "kind": "ConfigMap", "namespace": "shop"})
	holdsNone(t, got, "hunter2", "aHVudGVyMg")
	holdsAll(t, got, "app | 2 | 5d", "Name | Data | Age")
}

// The literal values of env are withheld wherever a pod template stands, and a reference is shown.
func TestTheValuesOfEnvAreWithheld(t *testing.T) {
	const template = `{"metadata":{"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"hunter2"}},"spec":{` +
		`"initContainers":[{"name":"init","image":"i:1","env":[{"name":"INIT","value":"hunter2"}]}],` +
		`"ephemeralContainers":[{"name":"debug","env":[{"name":"DEBUG","value":"hunter2"}]}],` +
		`"containers":[{"name":"app","image":"a:1","env":[{"name":"DSN","value":"hunter2"},{"name":"REF","valueFrom":{"configMapKeyRef":{"name":"app","key":"dsn"}}}],` +
		`"livenessProbe":{"httpGet":{"path":"/up","port":80,"httpHeaders":[{"name":"Authorization","value":"hunter2"}]}}}]}}`
	srv := serve(t)
	meta := func(name, uid, owner string) string {
		return `"metadata":{"name":"` + name + `","namespace":"shop","uid":"` + uid + `","labels":{"app":"x"},"ownerReferences":[{"uid":"` + owner + `"}]}`
	}
	srv.add("/apis/batch/v1/cronjobs", `{"apiVersion":"batch/v1","kind":"CronJob",`+meta("x", "c1", "")+`,"spec":{"jobTemplate":{"spec":{"template":`+template+`}}}}`)
	srv.add("/apis/apps/v1/statefulsets", `{"apiVersion":"apps/v1","kind":"StatefulSet",`+meta("x", "s1", "")+`,"spec":{"selector":{"matchLabels":{"app":"x"}},"template":`+template+`}}`)
	srv.add("/apis/apps/v1/controllerrevisions", `{`+meta("x-7", "r1", "s1")+`,"revision":7,"data":{"spec":{"template":`+template+`}}}`)
	s := open(t, srv, nil)
	got := s.ends(tools.OK, object{"operation": "get", "kind": "CronJob", "namespace": "shop", "name": "x"})
	holdsNone(t, got, "hunter2", "last-applied")
	holdsAll(t, got, "name: INIT", "name: DEBUG", "name: DSN", "name: REF", "name: Authorization", "value: '[withheld]'", "key: dsn")
	got = s.ends(tools.OK, object{"operation": "rollout", "kind": "StatefulSet", "namespace": "shop", "name": "x"})
	holdsNone(t, got, "hunter2", "last-applied")
	holdsAll(t, got, "- revision 7, x-7, made ", "init: image i:1", "app: image a:1")
}

// A password stands as often in a command line as in the env. Of the command, the arguments, an exec probe
// and a hook the program and the names of the options are shown, and no value.
func TestTheValuesOfArgumentsAreWithheld(t *testing.T) {
	srv := serve(t)
	srv.add("/apis/apps/v1/statefulsets", `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"x","namespace":"shop","uid":"s1"},"spec":{"selector":{"matchLabels":{"app":"x"}},"template":{"spec":{`+
		`"initContainers":[{"name":"init","command":["sh","-c","redis-cli -a hunter2 ping"],"args":["hunter2"]},{"name":"seed","command":["-phunter2"]}],`+
		`"containers":[{"name":"redis","command":["/usr/bin/redis-server","-phunter2","-a","hunter2"],"args":["--requirepass","hunter2","--db-password=hunter2","-config.file=/etc/hunter2","--hunter2 x","postgres://u:hunter2@db"],`+
		`"livenessProbe":{"exec":{"command":["redis-cli","-a","hunter2","ping"]}},"lifecycle":{"preStop":{"exec":{"command":["hunter2 and more","--now"]}}}}]}}}}`)
	s := open(t, srv, nil)
	got := s.ends(tools.OK, object{"operation": "get", "kind": "StatefulSet", "namespace": "shop", "name": "x"})
	holdsNone(t, got, "hunter2")
	holdsAll(t, got, "- sh\n", "- /usr/bin/redis-server\n", "- redis-cli\n", "- -a\n", "- --requirepass\n", "- --db-password=[withheld]\n", "- -config.file=[withheld]\n", "- --now\n", "- '[withheld]'\n", "name: seed")
}

// Other tools keep copies of an object in annotations of their own, in forms that no list of spellings
// covers: packed, as YAML, or a part of it. So an annotation is shown only where it is short and plain.
func TestACopyInAnAnnotationIsWithheld(t *testing.T) {
	const whole = `{"apiVersion":"v1","data":{"dsn":"postgres://u:hunter2@db"},"kind":"ConfigMap","metadata":{"labels":{"objectset.rio.cattle.io/hash":"bce283298811743a"},"name":"app","namespace":"shop"}}`
	var zipped bytes.Buffer
	w := gzip.NewWriter(&zipped)
	_, _ = w.Write([]byte(whole))
	_ = w.Close()
	packed := base64.RawStdEncoding.EncodeToString(zipped.Bytes())
	copies := map[string]string{
		"objectset.rio.cattle.io/applied": packed,
		"example.com/yaml":                "apiVersion: v1\nkind: ConfigMap\ndata:\n  dsn: postgres://u:hunter2@db\n",
		"example.com/part":                `{"dsn":"postgres://u:hunter2@db"}`,
		"example.com/flow":                "{dsn: hunter2}",
		"example.com/line":                "dsn: hunter2",
		"example.com/env":                 "DSN=hunter2",
	}
	plain := map[string]string{"owner": "payments", "deployment.kubernetes.io/revision": "41", "prometheus.io/path": "/metrics", "example.com/page": "https://example.com/runbooks/checkout",
		"kubectl.kubernetes.io/restartedAt": "2026-12-23T07:00:00+07:00", "kubernetes.io/change-cause": "release 2.9, by hand"}
	notes, _ := json.Marshal(copies)
	fine, _ := json.Marshal(plain)
	template := `{"metadata":{"annotations":` + string(notes) + `},"spec":{"containers":[{"name":"app","image":"a:1"}]}}`
	srv := serve(t)
	srv.add("/api/v1/configmaps", `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"app","namespace":"shop","annotations":`+string(notes)+`},"data":{"dsn":"postgres://u:hunter2@db"}}`,
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"plain","namespace":"shop","annotations":`+string(fine)+`}}`)
	srv.add("/apis/batch/v1/cronjobs", `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"x","namespace":"shop"},"spec":{"jobTemplate":{"spec":{"template":`+template+`}}}}`)
	s := open(t, srv, nil)
	for _, args := range []object{{"operation": "get", "kind": "ConfigMap", "namespace": "shop", "name": "app"}, {"operation": "get", "kind": "CronJob", "namespace": "shop", "name": "x"}} {
		got := s.ends(tools.OK, args)
		holdsNone(t, got, "hunter2", packed[:60])
		for name := range copies {
			holdsAll(t, got, name+": ")
		}
		holdsAll(t, got, fmt.Sprintf("applied: %d bytes, sha256 ", len(packed)))
	}
	got := s.ends(tools.OK, object{"operation": "get", "kind": "ConfigMap", "namespace": "shop", "name": "plain"})
	for _, v := range plain {
		holdsAll(t, got, v)
	}
}

// kubectl --record keeps a whole command line as the cause of a change, with the env that it sets.
func TestACauseThatHoldsAnEnvIsWithheld(t *testing.T) {
	for _, cause := range []string{
		`kubectl patch deployment pay --patch={"spec":{"template":{"spec":{"containers":[{"name":"app","env":[{"name":"DB_PASSWORD","value":"hunter2"}]}]}}}} --record=true`,
		"kubectl set env deployment/pay db_password=hunter2 --record=true",
	} {
		c, _ := json.Marshal(cause)
		srv := serve(t)
		srv.add("/apis/apps/v1/deployments", `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"pay","namespace":"shop","uid":"d9","annotations":{"kubernetes.io/change-cause":`+string(c)+`}},"spec":{"selector":{"matchLabels":{"app":"pay"}}}}`)
		srv.add("/apis/apps/v1/replicasets", `{"metadata":{"name":"pay-1","namespace":"shop","labels":{"app":"pay"},"annotations":{"deployment.kubernetes.io/revision":"1","kubernetes.io/change-cause":`+string(c)+`},"ownerReferences":[{"uid":"d9"}]},"spec":{"replicas":1}}`)
		s := open(t, srv, nil)
		for _, op := range []string{"get", "rollout"} {
			got := s.ends(tools.OK, object{"operation": op, "kind": "Deployment", "namespace": "shop", "name": "pay"})
			holdsNone(t, got, "hunter2")
			holdsAll(t, got, fmt.Sprintf("change-cause: %d bytes, sha256 ", len(cause)))
			if op == "rollout" {
				holdsAll(t, got, fmt.Sprintf(", because: %d bytes, sha256 ", len(cause)))
			}
		}
	}
}

// What each operation asks the cluster for and what it says, with what is missing at the end.
func TestTheAnswerOfEachOperation(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, map[string]any{"linkTemplate": "https://k.example.com/{namespace}/{kind}/{name}?op={operation}&from={from}&to={to}"})
	const read = ", read at 2026-12-23T08:00:00Z\n"
	c := calls()
	for i, want := range []struct {
		asked, body, link string
		notes             []string
		requests          []string
	}{
		{"get Pod shop/checkout-1", "apiVersion: v1\nkind: Pod\nmetadata:\n  labels:\n    app: checkout\n  name: checkout-1\n  namespace: shop\n  uid: p1\nstatus:\n  phase: Running\n",
			"https://k.example.com/shop/Pod/checkout-1?op=get&from=&to=", nil, []string{"GET /api/v1/namespaces/shop/pods/checkout-1"}},
		{"list Pod in all namespaces with app=checkout", "Namespace | Name | Data | Age\nshop | checkout-1 | 0 | 5d",
			"https://k.example.com//Pod/?op=list&from=&to=", nil, []string{"GET /api/v1/pods?labelSelector=app=checkout&limit=100"}},
		{"events in all namespaces since 2026-12-23T07:00:00Z", "2026-12-23T07:50:00Z Normal Node node-1 NodeReady (3 times): ready\n" +
			"2026-12-23T07:30:00Z Warning Pod shop/checkout-1 BackOff (12 times): back-off restarting failed container",
			"https://k.example.com///?op=events&from=2026-12-23T07%3A00%3A00Z&to=2026-12-23T08%3A00%3A00Z", nil, []string{"GET /api/v1/events"}},
		{"logs of the pod shop/checkout-1, container app, since 2026-12-23T07:00:00Z", "2026-12-23T07:57:40.2Z out of memory\n2026-12-23T07:57:41.3Z the end",
			"https://k.example.com/shop/Pod/checkout-1?op=logs&from=2026-12-23T07%3A00%3A00Z&to=2026-12-23T08%3A00%3A00Z",
			[]string{"The last 2 lines are shown, and the log has more in this time."},
			[]string{"GET /api/v1/namespaces/shop/pods/checkout-1/log?container=app&limitBytes=8388608&sinceTime=2026-12-23T07:00:00Z&tailLines=3&timestamps=true"}},
		{"rollout of Deployment shop/checkout", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: checkout\n  namespace: shop\n  uid: d1\n" +
			"status:\n  readyReplicas: 3\n  replicas: 4\n  updatedReplicas: 4\nspec:\n  replicas: 4\n  selector:\n    matchLabels:\n      app: checkout\n" +
			"revisions, the newest first:\n" +
			"- revision 41, checkout-new, made 2026-12-23T07:09:31Z, 3 of 4 ready, because: release 2.9\n  app: image checkout:2.9.0, limits cpu:1 memory:512Mi\n" +
			"- revision 40, checkout-old, made 2026-12-20T07:00:00Z, 0 of 0 ready\n  app: image checkout:2.8.1, limits memory:1Gi",
			"https://k.example.com/shop/Deployment/checkout?op=rollout&from=&to=", nil,
			[]string{"GET /apis/apps/v1/namespaces/shop/deployments/checkout", "GET /apis/apps/v1/namespaces/shop/replicasets?labelSelector=app=checkout"}},
		{"starts and ends on the node node-1 from 2026-12-23T07:00:00Z to 2026-12-23T08:00:00Z", "2026-12-23T07:41:10Z Pod infra/agent-1, container agent: ended, OOMKilled, exit code 137\n" +
			"2026-12-23T07:41:12Z Pod infra/agent-1, container agent: restarted (restart 2)",
			"https://k.example.com//Node/node-1?op=node&from=2026-12-23T07%3A00%3A00Z&to=2026-12-23T08%3A00%3A00Z",
			[]string{"Of a container the cluster keeps the last two runs, and of a pod that is gone the events alone, for an hour by default."},
			[]string{"GET /api/v1/pods?fieldSelector=spec.nodeName=node-1", "GET /api/v1/events?fieldSelector=source=kubelet"}},
	} {
		before := len(srv.requests())
		r, err := s.call(t.Context(), "acme", c[i])
		if err != nil || r.Status != tools.OK {
			t.Errorf("%v: %s %s, %v", c[i], r.Status, r.Body, err)
			continue
		}
		if r.Body != want.asked+read+want.body || !slices.Equal(r.Notes, want.notes) {
			t.Errorf("%v: the answer is\n%s\nwith the notes %q, want\n%s\n%q", c[i], r.Body, r.Notes, want.asked+read+want.body, want.notes)
		}
		ref := tools.Reference{Query: want.asked, Link: want.link}
		if from, ok := c[i]["since"]; ok {
			ref.From, _ = time.Parse(time.RFC3339, from.(string))
			ref.To = now
		}
		if r.Reference == nil || *r.Reference != ref {
			t.Errorf("%v: the reference is %+v, want %+v", c[i], r.Reference, ref)
		}
		if got := srv.requests()[before:]; !slices.Equal(got, want.requests) {
			t.Errorf("%v: the cluster was asked %q, want %q", c[i], got, want.requests)
		}
	}
	// Each connection ends with its call.
	for end := time.Now().Add(20 * time.Second); len(s.dialer.Inventory()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%v outlived the calls", s.dialer.Inventory())
		}
	}
}

// A program that attaches to every new process of its node was killed for its memory each time that other pods started there. The
// killed pod shows none of that. One of the two others is gone, and the events alone have it.
func TestWhatStartedOnTheNodeOfAKill(t *testing.T) {
	event := func(uid, kind, name, host, reason, message, at string) string {
		return fmt.Sprintf(`{"metadata":{"name":"e","namespace":"jobs"},"involvedObject":{"kind":%q,"name":%q,"uid":%q},"source":{"component":"kubelet","host":%q},"type":"Normal","reason":%q,"message":%q,"lastTimestamp":%q}`,
			kind, name, uid, host, reason, message, at)
	}
	job := func(uid, name, node, started, ended string) string {
		return fmt.Sprintf(`{"metadata":{"name":%q,"namespace":"jobs","uid":%q},"spec":{"nodeName":%q},"status":{"initContainerStatuses":[{"name":"wait","state":{"waiting":{"reason":"PodInitializing"}}}],`+
			`"containerStatuses":[{"name":"run","state":{"terminated":{"exitCode":0,"reason":"Completed","startedAt":%q,"finishedAt":%q}}}]}}`, name, uid, node, started, ended)
	}
	srv := serve(t)
	srv.add("/api/v1/pods", agent, job("j1", "report", "node-1", "2026-12-23T07:41:04Z", "2026-12-23T07:43:00Z"), job("j2", "elsewhere", "node-2", "2026-12-23T07:41:05Z", "2026-12-23T07:41:06Z"),
		`{"metadata":{"name":"loops","namespace":"jobs","uid":"j3"},"spec":{"nodeName":"node-1"},"status":{"containerStatuses":[{"name":"run","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}},`+
			`"lastState":{"terminated":{"exitCode":1,"startedAt":"2026-12-23T07:20:00Z","finishedAt":"2026-12-23T07:20:01Z"}}}]}}`)
	srv.add("/api/v1/events", event("j1", "Pod", "report", "node-1", "Started", "Started container run", "2026-12-23T07:41:04Z"),
		event("j9", "Pod", "sync", "node-1", "Started", "Started container run", "2026-12-23T07:40:49Z"), event("j9", "Pod", "sync", "node-1", "Pulled", "pulled", "2026-12-23T07:40:48Z"),
		event("j8", "Pod", "other", "node-2", "Started", "Started container run", "2026-12-23T07:40:50Z"),
		event("node-1", "Node", "node-1", "node-1", "SystemOOM", "System OOM encountered,\nvictim process: agent", "2026-12-23T07:41:10Z"))
	s := open(t, srv, nil)
	asks := func(more object) object {
		out := object{"operation": "node", "name": "node-1", "since": "2026-12-23T07:20:00Z", "limit": 20}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	const kill = "2026-12-23T07:41:10Z Pod infra/agent-1, container agent: ended, OOMKilled, exit code 137\n2026-12-23T07:41:10Z Normal Node node-1 SystemOOM: System OOM encountered, victim process: agent\n"
	got := s.ends(tools.OK, asks(object{"until": "2026-12-23T07:41:12Z"}))
	holdsAll(t, got, "from 2026-12-23T07:20:00Z to 2026-12-23T07:41:12Z, read at", "\n2026-12-23T07:20:00Z Pod jobs/loops, container run: restarted (restart 4)\n"+
		"2026-12-23T07:20:01Z Pod jobs/loops, container run: ended, no reason given, exit code 1\n"+
		"2026-12-23T07:40:49Z Normal Pod sync Started: Started container run\n2026-12-23T07:41:04Z Pod jobs/report, container run: started\n"+kill+
		"2026-12-23T07:41:12Z Pod infra/agent-1, container agent: restarted (restart 2)\n")
	holdsNone(t, got, "hunter2", "elsewhere", "other", "Completed", "Pulled")

	got = s.ends(tools.OK, asks(object{"until": "2026-12-23T09:00:00Z", "limit": 1})) // the future is now
	holdsAll(t, got, "to 2026-12-23T08:00:00Z", "\n2026-12-23T07:43:00Z Pod jobs/report, container run: ended, Completed, exit code 0\n", "The last 1 are shown, and the node has 7 earlier ones in this time.")
	holdsAll(t, s.ends(tools.OK, asks(object{"since": "2026-12-23T07:50:00Z"})), tools.Nothing, "Nothing started or ended on the node in this time.")
	holdsAll(t, s.ends(tools.OK, asks(object{"name": "node-9"})), tools.Nothing, "No pod is on a node of this name.")

	// Without the events the pods still say when they started, and without the pods there is no answer.
	refuses := func(what string) {
		srv.answers(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, what) {
				status(w, 403, "Forbidden", `User "reader" cannot list resource `+what)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[` + agent + `]}`))
		})
	}
	refuses("/events")
	holdsAll(t, s.ends(tools.OK, asks(nil)), "ended, OOMKilled", "The events are not read. ", "cannot list resource /events")
	refuses("/pods")
	holdsAll(t, s.ends(tools.Refused, asks(nil)), "cannot list resource /pods")
}

// The rest of what an answer says: that there is more, that there is nothing, and what was left out.
func TestAnAnswerSaysWhatIsMissing(t *testing.T) {
	srv := serve(t)
	shop(srv)
	for _, n := range []string{"a", "b", "c"} {
		srv.add("/api/v1/services", `{"apiVersion":"v1","kind":"Service","metadata":{"name":"`+n+`","namespace":"shop","labels":{"tier":"web"}}}`)
	}
	srv.add("/apis/apps/v1/daemonsets", `{"apiVersion":"apps/v1","kind":"DaemonSet","metadata":{"name":"agent","namespace":"shop","uid":"a1"},"spec":{"selector":{"matchLabels":{"app":"agent"}}}}`)
	srv.add("/apis/apps/v1/controllerrevisions")
	srv.logs["shop/quiet"] = nil
	big := strings.Repeat("a line of a crash dump", 5000)
	srv.add("/api/v1/pods", `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"big","namespace":"shop"},"status":{"message":"`+big[:60000]+`","reason":"`+big[:60000]+`"}}`)
	s := open(t, srv, nil)
	since := "2026-12-23T07:00:00Z"
	for _, c := range []struct {
		args object
		want []string
	}{
		{object{"operation": "list", "kind": "Service", "limit": 2}, []string{"shop | a | 0 | 5d\nshop | b | 0 | 5d", "The first 2 are shown, and the cluster has 1 more."}},
		{object{"operation": "list", "kind": "Service", "limit": 2, "selector": object{"tier": "web"}}, []string{"The first 2 are shown, and the cluster has more."}},
		{object{"operation": "list", "kind": "Service", "namespace": "other"}, []string{"list Service in the namespace other", tools.Nothing}},
		{object{"operation": "list", "kind": "Service", "name": "a", "previous": true}, []string{"What the call says beside them changed nothing: name, previous."}},
		{object{"operation": "list", "kind": "Node", "namespace": "shop"}, []string{"list Node, read", "node-1 | 0 | 5d"}},
		{object{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "gone"}, []string{tools.Nothing, "There is no such object."}},
		{object{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "big"}, []string{" bytes as text, and the first "}},
		{object{"operation": "rollout", "kind": "Deployment", "namespace": "shop", "name": "gone"}, []string{tools.Nothing, "There is no such object."}},
		{object{"operation": "rollout", "kind": "DaemonSet", "namespace": "shop", "name": "agent"}, []string{"It has no revision yet."}},
		{object{"operation": "events", "since": since, "limit": 1}, []string{"NodeReady", "The newest 1 are shown, and the cluster has 1 older ones"}},
		{object{"operation": "events", "since": since, "limit": 9, "name": "checkout-1", "namespace": "shop"}, []string{"events in the namespace shop about checkout-1 since", "BackOff"}},
		{object{"operation": "events", "since": since, "limit": 9, "name": "nobody"}, []string{tools.Nothing, "The cluster keeps an event for an hour by default."}},
		{object{"operation": "logs", "namespace": "shop", "pod": "gone", "since": since, "limit": 9}, []string{tools.Nothing, "There is no such pod."}},
		{object{"operation": "logs", "namespace": "shop", "pod": "quiet", "container": "app", "since": since, "limit": 9, "previous": true}, []string{"before its last restart", tools.Nothing}},
	} {
		got := s.ends(tools.OK, c.args)
		holdsAll(t, got, c.want...)
		// The line stands alone, where a reader of a transcript looks for it, and in no answer with data.
		if slices.Contains(strings.Split(got, "\n"), tools.Nothing) != slices.Contains(c.want, tools.Nothing) {
			t.Errorf("%v: %s", c.args, got)
		}
	}
	if r, _ := s.call(t.Context(), "acme", object{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "big"}); len(r.Body) > 64<<10+200 {
		t.Errorf("an object is shown with %d bytes", len(r.Body))
	}
	if got := s.ends(tools.Refused, object{"operation": "logs", "namespace": "shop", "pod": "checkout-1", "since": since, "limit": 9}); !strings.Contains(got, "choose one of: [app proxy]") {
		t.Errorf("a pod of two containers: %s", got)
	}
}

// The warnings of the API server stand in its words, and what the credential may not read is refused.
// A rollout whose revisions the role does not reach still says how far it is.
func TestWarningsAndDenials(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, nil)
	srv.answers(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/deployments/checkout") {
			status(w, 403, "Forbidden", `replicasets is forbidden: User "reader" cannot list resource`)
			return
		}
		w.Header().Set("Warning", `299 - "apps/v1 goes away"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(deployment))
	})
	holdsAll(t, s.ends(tools.OK, calls()[4]), "readyReplicas: 3", "The cluster warns: apps/v1 goes away", "The revisions are not shown.", "cannot list resource")
	holdsAll(t, s.ends(tools.Refused, calls()[1]), "cannot list resource")
}

// A warning that repeats the credential shows no part of it.
func TestAWarningHoldsNoCredential(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, nil)
	srv.answers(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Warning", `299 - "`+r.Header.Get("Authorization")+`"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pod))
	})
	got := s.ends(tools.OK, calls()[0])
	holdsNone(t, got, "token-of-acme")
	holdsAll(t, got, "The cluster warns: Bearer [credential]")
}

// Controls in a pod log line and an event message are escaped, and a long line is cut at 2 KiB.
func TestNoControlInALogOrAnEvent(t *testing.T) {
	srv := serve(t)
	srv.logs["shop/checkout-1"] = []string{"2026-12-23T07:57:40.2Z a\rb\x1b[2Jc", "2026-12-23T07:57:41.3Z " + strings.Repeat("x", 2<<10)}
	srv.add("/api/v1/events",
		`{"metadata":{"name":"a","namespace":"shop"},"involvedObject":{"kind":"Pod","namespace":"shop","name":"checkout-1"},"type":"Warning","reason":"BackOff","message":"a\u001b[2Jb\nc","lastTimestamp":"2026-12-23T07:30:00Z"}`)
	s := open(t, srv, nil)
	const since = "2026-12-23T07:00:00Z"
	got := s.ends(tools.OK, object{"operation": "logs", "namespace": "shop", "pod": "checkout-1", "container": "app", "since": since, "limit": 10})
	holdsNone(t, got, "\r", "\x1b")
	holdsAll(t, got, `a\rb\x1b[2Jc`, "1 lines are longer than 2048 bytes and are cut there.")
	got = s.ends(tools.OK, object{"operation": "events", "since": since, "limit": 10})
	holdsNone(t, got, "\r", "\x1b")
	holdsAll(t, got, `a\x1b[2Jb c`)
}

// The credential is that of the tenant of the call, read for each call. A tenant with none is not
// offered the tool, and reaches no cluster (00-decisions.md section 5.4; ADR-053 decision 14).
func TestTheCredentialIsReadForEachCall(t *testing.T) {
	srv, other := serve(t), serve(t)
	shop(srv)
	other.token = "token-of-globex"
	other.add("/api/v1/pods", strings.ReplaceAll(pod, "Running", "Pending"))
	s := open(t, srv, nil)
	s.holds("globex", other.kubeconfig("token-of-globex"))
	get := calls()[0]
	says := func(tenant, want string) {
		t.Helper()
		if r, err := s.call(t.Context(), tenant, get); err != nil || !strings.Contains(r.Body, "phase: "+want) {
			t.Errorf("%s reads %s, %v; want %s", tenant, r.Body, err, want)
		}
	}
	says("acme", "Running")
	says("globex", "Pending")
	srv.mu.Lock()
	srv.token = "rotated"
	srv.mu.Unlock()
	if r, err := s.call(t.Context(), "acme", get); r.Status != tools.Failed || err == nil {
		t.Errorf("a token that the cluster takes no more: %s %s, want a failure", r.Status, r.Body)
	} else {
		holdsNone(t, r.Body, "token-of-acme")
	}
	s.holds("acme", srv.kubeconfig("rotated"))
	says("acme", "Running")
	before := len(srv.requests()) + len(other.requests())
	for _, tenant := range []string{"initech", "default"} {
		if _, err := s.tool().Describe(tenantsfake.As(t.Context(), tenant)); !errors.Is(err, tools.ErrPrerequisite) {
			t.Errorf("Describe for %s, which has no secret: %v, want ErrPrerequisite", tenant, err)
		}
		if _, err := s.call(t.Context(), tenant, get); !errors.Is(err, tools.ErrPrerequisite) {
			t.Errorf("a call for %s, which has no secret: %v, want ErrPrerequisite", tenant, err)
		}
	}
	if after := len(srv.requests()) + len(other.requests()); after != before {
		t.Errorf("%d requests for tenants with no secret", after-before)
	}
	for _, c := range s.dialer.Calls() {
		if c.Tenant != "acme" && c.Tenant != "globex" {
			t.Errorf("a dial of the tenant %q", c.Tenant)
		}
	}
}

// A kubeconfig is text of a customer. None starts a program, names a file of this host, a proxy or a
// server that nobody can tell, and no error repeats what it holds.
func TestRefusedKubeconfigs(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, nil)
	mark := filepath.Join(t.TempDir(), "ran")
	file := filepath.Join(t.TempDir(), "hidden")
	if err := os.WriteFile(file, []byte("token-of-acme"), 0o600); err != nil {
		t.Fatal(err)
	}
	const token = "token: hidden"
	for name, c := range map[string]struct {
		raw  []byte
		says string
	}{
		"nothing":            {nil, "no current context"},
		"no kubeconfig":      {[]byte("hidden: [hidden"), "does not parse"},
		"another context":    {[]byte(strings.Replace(string(srv.kubeconfig("hidden")), "current-context: site", "current-context: hidden", 1)), "no current context"},
		"a program":          {kubeconfig(srv.URL, srv.ca(), "exec: {apiVersion: client.authentication.k8s.io/v1, command: touch, args: ["+mark+"], interactiveMode: Never}", ""), "a program"},
		"a provider":         {kubeconfig(srv.URL, srv.ca(), "auth-provider: {name: hidden}", ""), "a program"},
		"a token file":       {kubeconfig(srv.URL, srv.ca(), "tokenFile: "+file, ""), "a file"},
		"a certificate file": {kubeconfig(srv.URL, srv.ca(), "client-certificate: "+file+"\n    client-key: "+file, ""), "a file"},
		"an authority file":  {kubeconfig(srv.URL, "", token, "\n    certificate-authority: "+file), "a file"},
		"no check":           {kubeconfig(srv.URL, "", token, "\n    insecure-skip-tls-verify: true"), "skips the check"},
		"a proxy":            {kubeconfig(srv.URL, srv.ca(), token, "\n    proxy-url: http://hidden:3128"), "a proxy"},
		"no TLS":             {kubeconfig("http://hidden", srv.ca(), token, ""), "https"},
		"a user in the URL":  {kubeconfig("https://me:hidden@localhost", srv.ca(), token, ""), "https"},
		"a broken authority": {kubeconfig(srv.URL, "aGlkZGVu", token, ""), "certificate"},
	} {
		s.holds("acme", c.raw)
		r, err := s.call(t.Context(), "acme", calls()[0])
		if err == nil || r.Status != tools.Failed || !strings.Contains(r.Body, c.says) {
			t.Errorf("%s: %s %s, %v; want a failure that says %q", name, r.Status, r.Body, err, c.says)
		}
		holdsNone(t, r.Body, "hidden", "aGlkZGVu", mark)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the program of a kubeconfig ran")
	}
	if got := s.dialer.Calls(); len(got) != 0 {
		t.Errorf("the dials %v", got)
	}
}

// A client certificate in a kubeconfig is shown to the server.
func TestAClientCertificate(t *testing.T) {
	srv := serve(t)
	pair := srv.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	asks := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 1 {
			status(w, 401, "Unauthorized", "Unauthorized")
			return
		}
		reply(w, object{"kind": "Pod", "status": object{"phase": "Running"}})
	}))
	asks.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	asks.StartTLS()
	t.Cleanup(asks.Close)
	encode := func(kind string, der []byte) string {
		return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	s := open(t, srv, nil)
	s.holds("acme", kubeconfig(asks.URL, encode("CERTIFICATE", asks.Certificate().Raw),
		"client-certificate-data: "+encode("CERTIFICATE", pair.Certificate[0])+"\n    client-key-data: "+encode("PRIVATE KEY", key), ""))
	holdsAll(t, s.ends(tools.OK, calls()[0]), "phase: Running")
}

// Every connection is one of dialer, by the name that the kubeconfig has, so an address that it refuses
// is not reached. No proxy of the environment is asked, which TestMain names.
func TestTheDialerDials(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, nil)
	const host = "cluster.example.com:6443" // the certificate of the stand-in has *.example.com
	s.holds("acme", kubeconfig("https://"+host, srv.ca(), "token: token-of-acme", ""))
	s.dialer.Route(host, srv.Listener.Addr().String())
	s.ends(tools.OK, calls()[0])
	if got := s.dialer.Calls(); !slices.Equal(got, []dialerfake.Call{{Network: "tcp", Host: host, Tenant: "acme"}}) {
		t.Errorf("the dials %v", got)
	}
	s.dialer.Refuse(host)
	before := len(srv.requests())
	s.ends(tools.Unavailable, calls()[0])
	if len(srv.requests()) != before {
		t.Error("a cluster that the dialer refuses was reached")
	}
}

// A redirect is not followed: it would carry the credential elsewhere.
func TestNoRedirectIsFollowed(t *testing.T) {
	srv, other := serve(t), serve(t)
	shop(other)
	s := open(t, srv, nil)
	srv.answers(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	})
	s.ends(tools.Failed, calls()[0])
	if asked, got := srv.requests(), other.requests(); len(asked) != 1 || len(got) != 0 {
		t.Errorf("the cluster was asked %q and the other server %q, want one request and none", asked, got)
	}
}

// What a call can change is refused, and what it cannot is a failure of the tool, whose breaker counts it.
func TestTheStatusOfAnError(t *testing.T) {
	srv := serve(t)
	s := open(t, srv, nil)
	for code, want := range map[int]tools.Status{400: tools.Refused, 401: tools.Failed, 403: tools.Refused, 418: tools.Failed, 422: tools.Refused,
		429: tools.Unavailable, 500: tools.Unavailable, 503: tools.Unavailable, 504: tools.Unavailable} {
		srv.answers(func(w http.ResponseWriter, r *http.Request) {
			status(w, code, "", "it says "+r.Header.Get("Authorization"))
		})
		holdsNone(t, s.ends(want, calls()[1]), "token-of-acme")
	}
	srv.answers(func(w http.ResponseWriter, _ *http.Request) { reply(w, []string{"no", "object"}) })
	for _, c := range calls() {
		if c["operation"] != "logs" {
			s.ends(tools.Failed, c)
		}
	}
}

func TestTheBoundsAreThoseOfTheRow(t *testing.T) {
	srv := serve(t)
	shop(srv)
	s := open(t, srv, map[string]any{"maxBytes": int64(60)})
	holdsAll(t, s.ends(tools.Refused, calls()[0]), "longer than 60 bytes")
	long := calls()[3]
	long["limit"] = 9
	holdsAll(t, s.ends(tools.OK, long), "The log is cut at 60 bytes") // the kubelet cuts it, so it is no error

	s = open(t, srv, map[string]any{"timeout": "50ms"})
	srv.answers(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if r, _ := s.call(ctx, "acme", calls()[0]); r.Status != tools.Timeout || ctx.Err() != nil {
		t.Errorf("a cluster that stalls: %s %s, want a timeout long before the end of the call", r.Status, r.Body)
	}
}

// A call under way ends with the row, and does not hold its unload for the time that it may take.
func TestACallEndsWithTheRow(t *testing.T) {
	srv := serve(t)
	s := open(t, srv, nil)
	there := make(chan struct{}, 1)
	srv.answers(func(_ http.ResponseWriter, r *http.Request) { there <- struct{}{}; <-r.Context().Done() })
	ended := make(chan error, 1)
	go func() { _, err := s.call(t.Context(), "acme", calls()[0]); ended <- err }()
	select {
	case <-there:
	case err := <-ended:
		t.Fatalf("the call ends with %v before the cluster answers", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := s.row.Dispose(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a call under way = %v, want kernel.ErrInactive", err)
	}
}

func TestRefusedConfigs(t *testing.T) {
	for _, c := range []struct {
		field string
		cfg   map[string]any
	}{
		{"kubeconfig", map[string]any{"kubeconfig": "apiVersion: v1\nhidden"}},
		{"linkTemplate", map[string]any{"linkTemplate": "file:///hidden"}},
		{"linkTemplate", map[string]any{"linkTemplate": "https://me:hidden@k.example.com/{name}"}},
		{"linkTemplate", map[string]any{"linkTemplate": "https://k.example.com/{hidden}"}},
		{"pillars", map[string]any{"pillars": []any{"incident", "incident"}}},
		{"timeout", map[string]any{"timeout": "0s"}},
		{"maxBytes", map[string]any{"maxBytes": int64(0)}},
		{"maxBytes", map[string]any{"maxBytes": int64(64<<20 + 1)}},
	} {
		s := mount(t, c.cfg, true)
		if err := s.row.Await(t.Context()); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v: the row loads with %v, want an error that names %s", c.cfg, err, c.field)
		}
	}
}
