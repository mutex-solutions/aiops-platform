// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/repos"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

const pullUser, pullPassword, pullToken = "fixture-pull-user", "fixture-pull-password", "fixture-pull-token"

func serverCaller(host, file string) def.Caller {
	return def.Caller{Registries: []def.Registry{{Host: host, Credentials: file}}, Dial: (&net.Dialer{}).DialContext}
}

func pullConfig(t *testing.T, host, password string) string {
	t.Helper()
	return filepath.Join(dockerConfig(t, host, pullUser, password), "config.json")
}

func noPullCredential(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		basic := base64.StdEncoding.EncodeToString([]byte(pullUser + ":" + pullPassword))
		for _, s := range []string{pullUser, pullPassword, pullToken, basic} {
			if strings.Contains(err.Error(), s) {
				t.Fatal("a registry failure names a credential")
			}
		}
	}
}

func TestRegistryReadsTheExactCredentialOnEveryInspect(t *testing.T) {
	reg := ocitest.New(t, ocitest.Options{User: pullUser, Password: pullPassword})
	reg.Artifact("x", "1", artifactType, nil,
		ocitest.Layer{MediaType: layerManifest, Data: []byte("id: acme/x\nversion: 0.1.0\n")},
		ocitest.Layer{MediaType: layerBundle, Data: []byte("[]\n")})
	correct := pullConfig(t, reg.Host, pullPassword)
	rotated := pullConfig(t, reg.Host, "wrong-password")
	c := serverCaller(reg.Host, rotated)
	c.Env = env(map[string]string{"DOCKER_CONFIG": filepath.Dir(correct)}).Env
	r := def.SpecRequest{Caller: c, Spec: "oci://" + reg.Host + "/x:1"}
	l := Library{}
	if _, err := l.Inspect(t.Context(), r); !errors.Is(err, def.ErrUnreachable) {
		t.Fatal("a wrong password was not refused")
	} else {
		noPullCredential(t, err)
	}
	b, err := os.ReadFile(correct)
	if err == nil {
		err = os.WriteFile(rotated, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if in, err := l.Inspect(t.Context(), r); err != nil || in.ID != "acme/x" {
		noPullCredential(t, err)
		t.Fatalf("Inspect with the rotated file = %s, %v", in.ID, err)
	}
	r.Registries[0].Host = "unlisted.example"
	if _, err := l.Inspect(t.Context(), r); !errors.Is(err, def.ErrUnreachable) {
		t.Fatal("an unlisted registry got an environment credential")
	}
	r.Registries[0] = def.Registry{Host: reg.Host, Credentials: pullConfig(t, "https://"+reg.Host, pullPassword)}
	if _, err := l.Inspect(t.Context(), r); !errors.Is(err, def.ErrUnreachable) {
		t.Fatal("the credential for another auths key counted")
	}
	for _, file := range []string{rotated + ".missing", rotated} {
		r.Registries[0].Credentials = file
		if err := os.WriteFile(rotated, []byte(`{"auths":`+pullPassword), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := l.Inspect(t.Context(), r)
		noPullCredential(t, err)
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), reg.Host) || strings.Contains(err.Error(), file) {
			t.Fatal("an unreadable config did not name just the registry")
		}
	}
}

func TestRegistryRejectsADialWithoutTheServerDialer(t *testing.T) {
	reg := ocitest.New(t, ocitest.Options{})
	reg.Artifact("x", "1", artifactType, nil)
	r, err := repos.Open(def.Caller{Registries: []def.Registry{{Host: reg.Host}}}, reg.Host+"/x:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos.Resolve(t.Context(), r); !errors.Is(err, def.ErrUnreachable) || len(reg.Requests()) != 0 {
		t.Fatal("a server registry was reached without the dialer")
	}
}

func TestRegistrySendsCredentialsToTheRealmItNames(t *testing.T) {
	used := make(chan bool, 1)
	realm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		u, p, ok := q.BasicAuth()
		select {
		case used <- ok && u == pullUser && p == pullPassword:
		default:
		}
		fmt.Fprintf(w, `{"token":%q}`, pullToken)
	}))
	defer realm.Close()
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") == "Bearer "+pullToken {
			w.Header().Set("Content-Type", ocitest.ManifestType)
			w.Header().Set("Docker-Content-Digest", ocitest.Digest(nil))
			w.Header().Set("Content-Length", "2")
			return
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="registry"`, realm.URL+"/token"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer reg.Close()
	host := strings.TrimPrefix(reg.URL, "http://")
	r, err := repos.Open(serverCaller(host, pullConfig(t, host, pullPassword)), host+"/x:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos.Resolve(t.Context(), r); err != nil {
		noPullCredential(t, err)
		t.Fatalf("authenticated resolution: %v", err)
	}
	select {
	case ok := <-used:
		if !ok {
			t.Fatal("the named realm got no credential")
		}
	default:
		t.Fatal("the named realm was not reached")
	}
}

func TestRegistryRedirectNeitherCarriesNorChoosesCredentials(t *testing.T) {
	for _, challenged := range []bool{false, true} {
		name := "redirect after authentication"
		if challenged {
			name = "challenge from the redirect"
		}
		t.Run(name, func(t *testing.T) {
			hit := make(chan bool, 2)
			to := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				select {
				case hit <- q.Header.Get("Authorization") == "" && q.Header.Get("Referer") == "" && q.URL.Path == "/blob":
				default:
				}
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q`, "http://"+q.Host+"/token"))
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer to.Close()
			reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if u, pw, _ := q.BasicAuth(); challenged || u == pullUser && pw == pullPassword {
					http.Redirect(w, q, to.URL+"/blob", http.StatusTemporaryRedirect)
					return
				}
				w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer reg.Close()
			host := strings.TrimPrefix(reg.URL, "http://")
			r, err := repos.Open(serverCaller(host, pullConfig(t, host, pullPassword)), host+"/x:1")
			if err != nil {
				t.Fatal(err)
			}
			_, err = repos.Resolve(t.Context(), r)
			noPullCredential(t, err)
			if !errors.Is(err, def.ErrUnreachable) || len(hit) != 1 || !<-hit {
				t.Fatal("the redirect did not get just one anonymous request")
			}
		})
	}
}

func TestRegistryFailureOmitsTheRemoteErrorText(t *testing.T) {
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if _, _, ok := q.BasicAuth(); !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `{"errors":[{"code":"DENIED","message":%q}]}`, pullUser+" "+pullPassword+" "+pullToken)
	}))
	defer reg.Close()
	host := strings.TrimPrefix(reg.URL, "http://")
	r, err := repos.Open(serverCaller(host, pullConfig(t, host, pullPassword)), host+"/x:1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = repos.Resolve(t.Context(), r)
	noPullCredential(t, err)
	if !errors.Is(err, def.ErrUnreachable) {
		t.Fatal("the registry's refusal is not ErrUnreachable")
	}
}
