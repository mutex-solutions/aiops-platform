# `make check` runs locally what the `test` job of .github/workflows/ci.yml runs.
# Keep the two in step. The docs also call `make check` the plugin check: its last
# step, `make plugin-check`, runs the built aiopsctl's plugin check on every plugin.
MOD := github.com/mutex-solutions/aiops-platform
KC  := go run ./tools/kernelcheck
# Every build has the tag grpcnotrace, which drops golang.org/x/net/trace and the two
# handlers its init registers on http.DefaultServeMux (ADR-020 decision 27); plugingen
# lists the graph of a signed manifest with the same flags (plugingen.BuildFlags).
export GOFLAGS ?= -mod=readonly -tags=grpcnotrace
# No step builds in a workspace: a go.work file in or above the tree would take a module
# of every build from elsewhere than its go.mod says (ADR-054 decisions 6 and 28), and
# the builder runs with none either. U7 reads the builds the same way.
export GOWORK := off

# `make s1-suites` is the s1-suites job: the failure matrix, the recomposition suite, the
# loader smoke test, the install of a pack into a running process through aiopsctl and
# the outcomes of enable on a running process (ADR-062 decision 18), on the built test
# binary. `make check` skips them (-short) and runs the cells of S2b in a step of its own
# (ADR-063 decision 37). Here the failure matrix runs every cell whose step
# is S1 or S2b, including all five S2b cells without marks (ADR-063 decisions 20 and 29).
# -race in GOFLAGS reaches the suites' nested go build, so the binary is race-built too.
# A cell passes whatever the binary prints and the harness kills it, so GORACE writes
# every race report to a file and any report fails the target.
.PHONY: s1-suites
s1-suites:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	r=$$(mktemp -d); s=0; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 ./test/failure-matrix/... ./test/recomposition/... ./test/loader-smoke/... || s=$$?; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -run '^(TestInstallAndEnableReachARunningProcess|TestEnableOutcomesOnARunningProcess)$$' ./cmd/aiopsctl || s=$$?; \
	if ls $$r/report.* >/dev/null 2>&1; then cat $$r/report.*; echo 's1-suites: a race-built process reported a data race'; s=1; fi; \
	rm -rf $$r; exit $$s

# `make templates` is the templates job (ADR-060 decisions 24 and 36): through the
# aiopsctl built in the repository, on a throwaway home that trusts it with a key made
# in the test (ADR-020 decision 13), plugin new writes a plugin from the template of each
# registry, which compiles, passes T0 and the generated tests, and fails plugin check
# against the test distribution with exactly one line per obligation. The connector
# template writes a pack of the test distribution's instantiable echoer, whose plugin
# check names the suite binary that this aiopsctl does not carry; the builder job runs
# the case on the aiopsctl of the test release (ADR-060 decision 24, note of
# 2026-11-26). The Python template of each contrib registry is a case too, which runs the
# template through aiops-sdk manifest on the pinned interpreter, so this target needs
# python-env and runs under its environment (G4-D2, G4-D45). It builds Go in modules of
# its own, which reach the modules of this repository through the module cache, so `make
# check` (-short) skips it. It fails, and does not skip, when the case does not run.
.PHONY: templates
templates: python-env
	set -a; . $(PYENV); set +a; \
	go mod download || exit 1; \
	out=$$(go test -count=1 -v -run '^(TestTemplateJob|TestPythonTemplateNotices|TestPythonPipNoticeNamesItsMember|TestPythonPipNoticeCarriesTheVendorTexts|TestPythonExampleMatchesTheTemplate)$$' ./internal/authoring 2>&1); s=$$?; \
	printf '%s\n' "$$out"; [ $$s -eq 0 ] && ! printf '%s\n' "$$out" | grep -q -- '--- SKIP' && \
		[ $$(printf '%s\n' "$$out" | grep -c -- '^--- PASS: Test') -eq 5 ]

# `make builder` is the builder job (ADR-060 decisions 22 and 36; ADR-044): the corpus of
# the licence classifier is what tools/spdxcorpus writes from the pinned SPDX data; the
# cases of the builder that read the tree of the pinned toolchain module, the licence
# report of aiops and aiopsctl among them, with THIRD_PARTY_LICENSES/, the NOTICE texts
# and the MPL-2.0 lines written for each as for an image, and the deny-list scan of the
# whole program; dist build on the local path, then dist sign and dist use of what it
# wrote, which builds two binaries from nothing; and the test release of
# test/release/dist.yaml built in two phases with a throwaway release key (ADR-060
# decision 38). Both modules come from the module proxy into the module cache, so `make
# check` (-short) skips these cases; here they fail, and do not skip, when they do not
# run. The count of PASS lines is 7: the five cases of the builder and the two of the test
# release (G3-D33).
TOOLCHAIN := golang.org/toolchain@v0.0.1-go1.26.8.linux-amd64
SPDXDATA  := github.com/spdx/license-list-data@v3.29.0+incompatible
.PHONY: builder
builder:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	go mod download $(TOOLCHAIN) $(SPDXDATA); \
	go run ./tools/spdxcorpus .; \
	out=$$(go test -count=1 -v -timeout 30m -run '^(TestBoringReading|TestStdNotices|TestLicenceReport|TestGRPCNeedsTheTag|TestToolchainLicenceFiles)$$' ./internal/builder 2>&1 && \
		go test -count=1 -v -timeout 40m -run '^(TestDistBuildSignAndUse|TestTestRelease)$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && ! echo "$$out" | grep -q -- '--- SKIP' && \
		[ $$(echo "$$out" | grep -c -- '--- PASS') -eq 7 ]

# `make builder-image` is the builder-image job (ADR-060 decisions 22 and 36; ADR-044
# decisions 1, 3 to 6 and 17; ADR-020 decision 13): the release built in two phases from
# the served modules, the builder image written from dist/builder/image.yaml on no base
# layer, the licence report of the release image and of the release aiopsctl, with
# THIRD_PARTY_LICENSES/, the NOTICE texts and the MPL-2.0 lines, the MPL-2.0 release
# check of ADR-044 decision 6 (tools/mplsources), and a site's dist build on the image
# path, which runs that builder image in a container runtime, compared with the local
# path. It needs docker and the module cache of the builder job, so `make
# check` (-short) skips it; here it fails, and does not skip, when it does not run. It
# removes the image it pulls and pushes nothing outside the job.
.PHONY: builder-image
builder-image:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	go mod download $(TOOLCHAIN) && \
	out=$$(go test -count=1 -v -timeout 40m -run '^TestReleaseAndBuilderImage$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '--- PASS: TestReleaseAndBuilderImage'

# `make s2a-exit` is the S2a exit (ADR-060 decisions 30, 31 and 36): test/authoring builds
# the test release of test/release/dist.yaml in two phases with a throwaway release key,
# from the modules it serves at a pre-release version in a file-based module proxy, runs
# the pinned registry image, and drives the author's repository, the pack author's
# machine and the clean machine, each as containers on a network of its own that reaches
# the registry and, from the author's repository, the module proxy, which a container
# serves over HTTP; the clean machine and, on the image path, the author's repository
# have a container runtime of their own on that network, a daemon of the job's runtime
# in a privileged container. EXIT_BUILDERS names the path of the clean machine's
# builds, each run in turn: image, the CI job s2a-exit, and local, its local-toolchain
# variant s2a-exit-local. The test binary is race-built, GORACE writes every race report
# of a race-built process to a file, and any report fails the target, as s1-suites does;
# so does a skip. It needs a container runtime, whose daemon programs are on PATH, and
# the module cache of the builder job, so `make check` (-short) skips it. It removes the
# containers, with their volumes, and the networks and images it makes or pulls.
EXIT_BUILDERS ?= image local
.PHONY: s2a-exit
s2a-exit:
	go mod download $(TOOLCHAIN)
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	r=$$(mktemp -d); s=0; \
	for b in $(EXIT_BUILDERS); do \
		out=$$(AIOPS_EXIT_BUILDER=$$b GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
			go test -count=1 -v -timeout 120m -run '^TestS2aExit$$' ./test/authoring 2>&1); c=$$?; \
		echo "$$out"; \
		if [ $$c -ne 0 ] || echo "$$out" | grep -q -- '--- SKIP' || ! echo "$$out" | grep -q -- '^--- PASS: TestS2aExit'; then \
			echo "s2a-exit: the exit on the $$b path did not pass"; s=1; fi; \
	done; \
	if ls $$r/report.* >/dev/null 2>&1; then cat $$r/report.*; echo 's2a-exit: a race-built process reported a data race'; s=1; fi; \
	rm -rf $$r; exit $$s

# The S2b exit uses the pinned programs in its private environments. Only
# the CI job sets up the outer engine. No local target replaces a daemon.
# Keep race reports from child processes as well as the test's exit status
# (ADR-063 decisions 27 and 37).
.PHONY: s2b-exit
s2b-exit: runtime-files python-env
	go mod download $(TOOLCHAIN)
	set -a; . "$(PYENV)"; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	r=$$(mktemp -d) || exit 1; s=0; \
	AIOPS_RUNTIME_DIR="$(abspath $(RUNTIME_DIR))" AIOPS_PYDIR="$(abspath $(PYDIR))" \
		GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -v -timeout 150m -run '^TestS2bExit$$' ./test/remote >"$$r/out" 2>&1 || s=$$?; \
	cat "$$r/out"; \
	if grep -q -- '--- SKIP' "$$r/out" || ! grep -q '^--- PASS: TestS2bExit (' "$$r/out"; then \
		echo 's2b-exit: the exit did not pass in full'; s=1; fi; \
	if ls "$$r"/report.* >/dev/null 2>&1; then cat "$$r"/report.*; echo 's2b-exit: a race-built process reported a data race'; s=1; fi; \
	rm -rf "$$r"; exit $$s

# `make cosign` is the cosign job (ADR-060 decision 36; ADR-020 decisions 1, 2 and 4):
# cosign verifies an artifact and a distribution manifest that aiopsctl signs, and
# aiopsctl verifies ones that cosign signs, in key mode, on a registry inside the case.
# cosign is a CI tool that no artifact carries (ADR-060 decision 34): it is built from
# its module at the pin with go install, by the toolchain that the go 1.27 of its go.mod
# needs, each fetched through the module proxy and checked against the checksum
# database, into a temporary directory that the target removes. `make check` skips the
# case, which needs the binary; here it fails, and does not skip, when it does not run.
COSIGN           := github.com/sigstore/cosign/v3/cmd/cosign@v3.1.4
COSIGN_TOOLCHAIN := go1.27.4
.PHONY: cosign
cosign:
	b=$$(mktemp -d); s=0; \
	GOFLAGS= GOTOOLCHAIN=$(COSIGN_TOOLCHAIN) GOBIN=$$b go install -trimpath $(COSIGN) || s=$$?; \
	out=$$(AIOPS_COSIGN=$$b/cosign go test -count=1 -v -run '^TestCosignInterop$$' ./cmd/aiopsctl 2>&1) || s=$$?; \
	echo "$$out"; rm -rf $$b; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '--- PASS: TestCosignInterop'

# The pinned container runtime of the jobs that pack, start and verify remote code
# (ADR-054 decision 34, its note of 2026-12-07; ADR-063 decision 37; G3-D7): the Docker
# static release with its engine, client, containerd, runc and docker-init, its build
# plugin buildx and Compose, each fetched by version and by the SHA-256 that its release
# publishes into $(RUNTIME_DIR), outside the checkout on a runner of CI. The sum of the
# archive covers each program in it, whose own sums the register entry
# container-runtime records.
DOCKER_VERSION  := 29.10.0
DOCKER_SHA256   := 7c1ebadc65c716cdc6d35fc78759ed0e4317debf43c21dd12f066f2006999def
BUILDX_VERSION  := v0.39.1
BUILDX_SHA256   := 903090816da68f8bc1a2ff5346dd163a5adacfce4548d003c75df42cd47a9bf4
COMPOSE_VERSION := v5.8.1
COMPOSE_SHA256  := cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359
RUNTIME_DIR     ?= $(if $(RUNNER_TEMP),$(RUNNER_TEMP)/aiops-runtime,$(CURDIR)/.runtime)
PLUGINS_DIR     := $(RUNTIME_DIR)/config/cli-plugins
# The packages whose cases TestRemote* make remote-runtime runs; a package joins the
# list in the commit that creates it (G3-D8).
REMOTE_PKGS     := ./cmd/aiopsctl ./internal/container

# `make runtime-files` fetches the programs alone. It needs no sudo and never
# starts or stops a daemon (ADR-054 decision 34; ADR-063 decision 27). Check cached
# files too: a stamp cannot say whether a file is still there or complete.
# Stage the unpacked programs beside bin/ and replace only a different file,
# by rename: a job may already be running the engine it fetched earlier.
.PHONY: runtime-files
runtime-files:
	@set -eu; \
	mkdir -p "$(RUNTIME_DIR)/bin" "$(PLUGINS_DIR)"; \
	stage=$$(mktemp -d "$(RUNTIME_DIR)/fetch.XXXXXXXX"); \
	trap 'rm -rf "$$stage"' EXIT; \
	fetch() { \
		if [ -f "$$1" ] && [ ! -L "$$1" ] && printf '%s  %s\n' "$$2" "$$1" | sha256sum --check --status; then return; fi; \
		curl -fsSLo "$$stage/download" "$$3"; \
		printf '%s  %s\n' "$$2" "$$stage/download" | sha256sum --check; \
		mv -fT "$$stage/download" "$$1"; \
	}; \
	fetch "$(RUNTIME_DIR)/docker.tgz" $(DOCKER_SHA256) https://download.docker.com/linux/static/stable/x86_64/docker-$(DOCKER_VERSION).tgz; \
	fetch "$(PLUGINS_DIR)/docker-buildx" $(BUILDX_SHA256) https://github.com/docker/buildx/releases/download/$(BUILDX_VERSION)/buildx-$(BUILDX_VERSION).linux-amd64; \
	fetch "$(PLUGINS_DIR)/docker-compose" $(COMPOSE_SHA256) https://github.com/docker/compose/releases/download/$(COMPOSE_VERSION)/docker-compose-linux-x86_64; \
	tar -xzf "$(RUNTIME_DIR)/docker.tgz" -C "$$stage"; \
	for src in "$$stage"/docker/*; do \
		dst="$(RUNTIME_DIR)/bin/$${src##*/}"; \
		if [ -L "$$dst" ] || [ ! -f "$$dst" ] || ! cmp -s "$$src" "$$dst"; then mv -fT "$$src" "$$dst"; fi; \
		if [ ! -x "$$dst" ]; then chmod 0755 "$$dst"; fi; \
	done; \
	for dst in "$(PLUGINS_DIR)/docker-buildx" "$(PLUGINS_DIR)/docker-compose"; do \
		if [ ! -x "$$dst" ]; then chmod 0755 "$$dst"; fi; \
	done

# Never run `make container-runtime` on a shared host. It is the first step of CI jobs
# (G3-D7): it calls runtime-files, stops the runner's own docker.service and
# docker.socket, which avoids two daemons over the bridge and the packet filter, and
# starts the pinned engine with sudo as a transient unit of the service manager, on a
# socket, a configuration, a data root, an exec root and a pidfile of its own, the
# socket's group the user's. It writes $(RUNTIME_DIR)/env, the client's environment:
# DOCKER_HOST, the pinned client first on PATH, and DOCKER_CONFIG, which holds the two
# plugins; and it fails unless docker, docker buildx and docker compose report the
# pinned versions. Since it stops the docker service of the machine, it refuses to run
# unless CI is "true": it is for the runners of CI alone (decided under the owner's
# delegation of 2026-12-05, S2b report §4).
.PHONY: container-runtime
container-runtime:
	@[ "$$CI" = true ] || { echo 'container-runtime: it stops the docker service of the machine, so it runs where CI is "true" alone'; exit 1; }
	$(MAKE) --no-print-directory runtime-files
	sudo systemctl stop docker.socket docker.service
	echo '{}' > $(RUNTIME_DIR)/daemon.json
	sudo systemd-run --unit=aiops-dockerd --setenv=PATH=$(RUNTIME_DIR)/bin:/usr/sbin:/usr/bin:/sbin:/bin \
		$(RUNTIME_DIR)/bin/dockerd --config-file=$(RUNTIME_DIR)/daemon.json --host=unix://$(RUNTIME_DIR)/docker.sock \
		--data-root=$(RUNTIME_DIR)/data --exec-root=$(RUNTIME_DIR)/exec --pidfile=$(RUNTIME_DIR)/docker.pid --group=$$(id -gn)
	printf 'DOCKER_HOST=unix://%s/docker.sock\nDOCKER_CONFIG=%s/config\nPATH=%s/bin:%s\n' \
		$(RUNTIME_DIR) $(RUNTIME_DIR) $(RUNTIME_DIR) "$$PATH" > $(RUNTIME_DIR)/env
	set -a; . $(RUNTIME_DIR)/env; set +a; \
	for i in $$(seq 60); do docker version >/dev/null 2>&1 && break; sleep 1; done; \
	docker version && docker buildx version && docker compose version && \
	[ "$$(docker version --format '{{.Client.Version}} {{.Server.Version}}')" = '$(DOCKER_VERSION) $(DOCKER_VERSION)' ] && \
	docker buildx version | grep -q ' $(BUILDX_VERSION) ' && [ "$$(docker compose version --short)" = '$(COMPOSE_VERSION:v%=%)' ] || \
		{ sudo journalctl -u aiops-dockerd --no-pager | tail -n 50; echo 'container-runtime: the pinned runtime does not answer at its versions'; exit 1; }

# `make remote-runtime` is the remote-runtime job (ADR-063 decision 37; G3-D8): the cases
# TestRemote* of $(REMOTE_PKGS), on the client and the engine that $(RUNTIME_DIR)/env
# names where make container-runtime wrote it, and on the default engine otherwise, so
# that it runs on a developer's machine too (decided under the owner's delegation of
# 2026-12-05, S2b report §4). AIOPS_REMOTE_RUNTIME=docker makes the cases run, which
# -short and `make check` skip. The test binaries are race-built and GORACE writes every
# race report to a file; the target fails on a skip, on a race report, and on a count
# of top-level passes other than the number of cases that go test -list lists over the
# same packages, so no count is written by hand. The toolchain module that
# TestRemoteVerifyAndSmoke builds the test release with is downloaded first, as the
# builder target does. The remote Python example's own cases are the template job's and
# plugin check's, and no case of this target names it (the first confirmation round of
# group 4).
.PHONY: remote-runtime
remote-runtime:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	go mod download $(TOOLCHAIN); \
	r=$$(mktemp -d); s=0; \
	if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	docker version --format 'docker: client {{.Client.Version}}, engine {{.Server.Version}}' && docker buildx version && \
		docker compose version || s=1; \
	want=$$(go test -list '^TestRemote' $(REMOTE_PKGS) | grep -c '^TestRemote'); \
	out=$$(AIOPS_REMOTE_RUNTIME=docker GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -v -timeout 110m -run '^TestRemote' $(REMOTE_PKGS) 2>&1) || s=$$?; \
	echo "$$out"; got=$$(echo "$$out" | grep -c -- '^--- PASS: TestRemote'); \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo 'remote-runtime: a case skipped'; s=1; fi; \
	if [ "$$want" -eq 0 ] || [ "$$got" -ne "$$want" ]; then echo "remote-runtime: $$got cases passed of the $$want that go test -list lists"; s=1; fi; \
	if ls $$r/report.* >/dev/null 2>&1; then cat $$r/report.*; echo 'remote-runtime: a race-built process reported a data race'; s=1; fi; \
	rm -rf $$r; exit $$s

# The pinned machine of the systemd job (ADR-063 decision 50; G3-D9): Fedora Cloud Base
# 45, the image of the runs of ADR-047, by the SHA-256 that its release's checksum
# file, signed by the Fedora 45 key, lists; the two packages of polkit of the release
# of Fedora 45, which the image lacks, so that the policy rule of G3-D30 has the
# service that reads it; and QEMU, the package of Ubuntu 24.04 at the revision of its
# release pocket, which the job installs with apt-get, so that apt checks it through
# the signed archive. FEDORA_DIR is where the image is read from, or fetched to where
# it is absent; MACHINE_DIR holds one machine, which the target deletes at its end.
FEDORA_IMAGE  := Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2
FEDORA_SHA256 := 50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0
FEDORA_URL    := https://dl.fedoraproject.org/pub/fedora/linux/releases/45
POLKIT_RPMS   := polkit-127-5.fc45.x86_64.rpm:c4a3f94ce1f1af0dcd1ebefe53e80e8ea70d007c5441a04dbfd3b589051bd6a1 \
	polkit-libs-127-5.fc45.x86_64.rpm:79523b708e6a0bcec060f2b946e5554cf798315b72d6f3d78d1523d345d7198d
QEMU_PACKAGE  := 1:8.2.2+ds-0ubuntu1
FEDORA_DIR    ?= $(RUNTIME_DIR)
MACHINE_DIR   ?= $(RUNTIME_DIR)/machine

# The job of the machine, which cloud-init runs as root from the seed: the pinned Docker
# with its plugins, polkit, the site user with lingering, the rules of G3-D30 (polkit
# for the start, stop and restart of remote-plugin-*.service; sudo for exactly the
# install of a unit file, daemon-reload, enable --now and enable-linger, whose arguments
# sudo matches as one regular expression each, so that no word spans words), a line of the
# registries configuration that lets the site user's Podman pull from the registry of
# a case on the loopback address, and the pinned engine as a service of the machine,
# with the packet filter that the image has (nftables). Then, as the site user, the
# cases TestSystemdUnits* and their list, with the systemd version in the log (ADR-054
# decision 53), and the journal, all into the share.
define MACHINE_JOB
s=/mnt/share
exec > $$s/job.log 2>&1
set -x
mkdir -p $(CURDIR)
mount -t 9p -o trans=virtio,version=9p2000.L,ro repo $(CURDIR)
install -m 0755 $$s/docker/* /usr/local/bin/
mkdir -p /usr/local/lib/docker/cli-plugins
install -m 0755 $$s/docker-buildx $$s/docker-compose /usr/local/lib/docker/cli-plugins/
rpm -i --nosignature $$s/rpms/*.rpm
useradd -m site
printf '%s\n' 'polkit.addRule(function(action, subject) {' \
  '  if (action.id == "org.freedesktop.systemd1.manage-units" && subject.user == "site" &&' \
  '      /^remote-plugin-[^\/]*\.service$$/.test(action.lookup("unit")) &&' \
  '      ["start", "stop", "restart"].indexOf(action.lookup("verb")) >= 0) {' \
  '    return polkit.Result.YES;' \
  '  }' \
  '});' > /etc/polkit-1/rules.d/50-remote-plugin.rules
printf '%s\n' 'site ALL=(root) NOPASSWD: /usr/bin/install ^-o root -g root -m 0644 /[A-Za-z0-9/._-]+ /etc/systemd/system/remote-plugin-[a-z0-9-]+[.]service$$, /usr/bin/systemctl daemon-reload, /usr/bin/systemctl ^enable --now remote-plugin-[a-z0-9-]+[.]service$$, /usr/bin/loginctl enable-linger site' > /etc/sudoers.d/50-remote-plugin
chmod 0440 /etc/sudoers.d/50-remote-plugin
visudo -c
printf '[[registry]]\nlocation = "127.0.0.1"\ninsecure = true\n' > /etc/containers/registries.conf.d/50-loopback.conf
loginctl enable-linger site
sysctl -w net.ipv4.ip_forward=1
printf '[Service]\nExecStart=/usr/local/bin/dockerd --group=site --firewall-backend=nftables\n' > /etc/systemd/system/docker.service
systemctl daemon-reload
systemctl start polkit.service
systemctl start docker.service
systemctl start podman.socket
chgrp site /run/podman /run/podman/podman.sock
chmod 0710 /run/podman
chmod 0660 /run/podman/podman.sock
uid=$$(id -u site); home=$$(getent passwd site | cut -d: -f6)
for i in $$(seq 60); do [ -S /run/user/$$uid/bus ] && [ -S /var/run/docker.sock ] && break; sleep 1; done
systemctl --version | head -n 1
docker version; docker buildx version; docker compose version
rpm -q --qf '%{NAME} %{VERSION}-%{RELEASE} %{LICENSE}\n' podman netavark aardvark-dns crun conmon passt polkit polkit-libs systemd
cd $(CURDIR)/cmd/aiopsctl
as() { runuser -u site -- env -i HOME=$$home USER=site PATH=$$s/go/bin:/usr/local/bin:/usr/bin XDG_RUNTIME_DIR=/run/user/$$uid \
  DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$$uid/bus GORACE=log_path=$$home/race/report GOFLAGS= GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOMODCACHE=$$s/mod AIOPS_CASE_PACKED=$$s/case AIOPS_CASE_RELEASED=$$s/release AIOPS_REMOTE_RUNTIME=systemd "$$@"; }
as podman version
install -d -o site -m 0700 $$home/race
as $$s/aiopsctl.test -test.list '^TestSystemdUnits' > $$s/list.txt
as $$s/aiopsctl.test -test.v -test.count=1 -test.timeout=60m -test.run '^TestSystemdUnits' > $$s/test.log 2>&1
echo $$? > $$s/test.exit
mkdir -p $$s/race && cp $$home/race/report.* $$s/race/
journalctl -b --no-pager > $$s/journal.txt
endef
export MACHINE_JOB

# `make systemd-units` is the systemd-units job (ADR-063 decisions 37 and 50; G3-D9 and
# G3-D30): the cases TestSystemdUnits* of cmd/aiopsctl, as the site user, inside one
# throwaway machine of the pinned image under QEMU, with KVM where /dev/kvm can be
# opened and with emulation otherwise. The machine runs on an overlay of the image,
# with a NoCloud seed that SMBIOS names and that QEMU gives as a FAT disk of a directory,
# and two 9p shares: one carries in the test binary and aiopsctl, built static, the
# pinned programs, the packages of polkit and a copy of the Go toolchain of the job,
# which builds the stand-in of the cases, with the modules of the build list of the root
# module, copied from the module cache of the job with no proxy, so that the cases of the
# unit build the kernel image there, and the artifact of the remote example, which the
# aiopsctl of the job packs and signs on the host, since step 4 of the pack runs the tests
# of the plugin under -race, which needs a C toolchain that the machine lacks; the test
# release, which the job builds on the host with the pinned toolchain module of its module
# cache, and whose aiopsctl, which embeds the binary that drives a remote process, runs
# plugin verify of the example on Podman in the machine (G3-D25); and carries out the
# report and the journal;
# the other is the checkout, read-only, at its own path, in which the cases run as go
# test runs them. The test binary is race-built on the host, with cgo, and needs only the
# C library of the machine; GORACE writes each race report into the machine, and the job
# copies them into the share (ADR-063 decision 37, its note of 2026-12-07). The packages of polkit are checked by their SHA-256 before they
# enter, since the image holds no key of Fedora to check their signatures. The job opens
# the socket of rootful Podman to the group of the site user, a host where rootful Podman
# answers on a socket that the site user reaches, on which a case refuses to start a
# unit (S2b report §4 (at) 7). Its network
# is QEMU's user network, restricted, so the machine reaches no other host. The target
# fails on a skip, on a race report and on a count of top-level passes other than the
# number of cases that -test.list lists. It needs no sudo on the host: the rule that gives /dev/kvm to
# the user and the install of QEMU are steps of the job (decided under the owner's
# delegation of 2026-12-05, S2b report §4). The steps on the host, the pack of the
# example, whose image buildx builds, and the test release, run on the client and the
# engine that $(RUNTIME_DIR)/env names where make container-runtime wrote it, as the job
# of CI does before this target, and on the default engine otherwise, as remote-runtime
# does; the toolchain module that the test release builds with is downloaded first.
.PHONY: systemd-units
systemd-units:
	$(MAKE) --no-print-directory runtime-files
	go mod download $(TOOLCHAIN)
	@# Each download lands under a temporary name, and only one whose SHA-256 is the pinned
	@# one is renamed into place, so that a download cut off leaves no file that a later
	@# run takes as fetched.
	[ -f $(FEDORA_DIR)/$(FEDORA_IMAGE) ] || { curl -fsSLo $(FEDORA_DIR)/$(FEDORA_IMAGE).part $(FEDORA_URL)/Cloud/x86_64/images/$(FEDORA_IMAGE) && \
		echo '$(FEDORA_SHA256)  $(FEDORA_DIR)/$(FEDORA_IMAGE).part' | sha256sum -c - && mv $(FEDORA_DIR)/$(FEDORA_IMAGE).part $(FEDORA_DIR)/$(FEDORA_IMAGE); }
	echo '$(FEDORA_SHA256)  $(FEDORA_DIR)/$(FEDORA_IMAGE)' | sha256sum -c -
	for p in $(POLKIT_RPMS); do f=$(RUNTIME_DIR)/$${p%%:*}; \
		[ -f $$f ] || { curl -fsSLo $$f.part $(FEDORA_URL)/Everything/x86_64/os/Packages/p/$${p%%:*} && echo "$${p##*:}  $$f.part" | sha256sum -c - && mv $$f.part $$f; } || exit 1; \
		echo "$${p##*:}  $$f" | sha256sum -c - || exit 1; done
	if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	if [ -f $(TEST_STORES_ENV) ]; then set -a; . $(TEST_STORES_ENV); set +a; fi; \
	m=$(MACHINE_DIR); s=0; rm -rf $$m; mkdir -p $$m/seed $$m/share/docker $$m/share/rpms && \
	cp $(RUNTIME_DIR)/bin/* $$m/share/docker/ && cp $(PLUGINS_DIR)/docker-buildx $(PLUGINS_DIR)/docker-compose $$m/share/ && \
	for p in $(POLKIT_RPMS); do cp $(RUNTIME_DIR)/$${p%%:*} $$m/share/rpms/ || exit 1; done && \
	go test -race -c -o $$m/share/aiopsctl.test ./cmd/aiopsctl && CGO_ENABLED=0 go build -o $$m/share/aiopsctl ./cmd/aiopsctl && \
	cp -RL $$(go env GOROOT) $$m/share/go && chmod -R u+w $$m/share/go && \
	mkdir -p $$m/share/case && AIOPS_CASE_PACK=$$m/share/case go test -count=1 -run '^TestPackTheRemoteExample$$' ./cmd/aiopsctl && \
	mkdir -p $$m/share/release && AIOPS_CASE_RELEASE=$$m/share/release go test -count=1 -timeout 40m -run '^TestBuildTheTestRelease$$' ./cmd/aiopsctl && chmod -R a+rX $$m/share/release && \
	src=$$(go env GOMODCACHE) && GOMODCACHE=$$m/share/mod GOPROXY=file://$$src/cache/download GOSUMDB=off GOFLAGS=-modcacherw go mod download && chmod -R a+rX $$m/share/mod && \
	printf '%s\n' "$$MACHINE_JOB" > $$m/share/job.sh && \
	printf 'instance-id: aiops-systemd-units\nlocal-hostname: aiops-machine\n' > $$m/seed/meta-data && \
	printf '%s\n' '#cloud-config' 'runcmd:' "  - [sh, -c, 'mkdir -p /mnt/share && mount -t 9p -o trans=virtio,version=9p2000.L share /mnt/share; sh /mnt/share/job.sh; sync; poweroff']" > $$m/seed/user-data && \
	qemu-img create -q -f qcow2 -F qcow2 -b $(abspath $(FEDORA_DIR))/$(FEDORA_IMAGE) $$m/disk.qcow2 20G || s=1; \
	if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then a='-machine q35,accel=kvm -cpu host'; else a='-machine q35,accel=tcg -cpu max'; fi; \
	echo "systemd-units: $$a; $$(qemu-system-x86_64 --version | head -n 1)"; \
	[ $$s -ne 0 ] || timeout 80m qemu-system-x86_64 $$a -smp 4 -m 6144 -display none -monitor none -serial file:$$m/console.log \
		-drive if=virtio,file=$$m/disk.qcow2 \
		-drive if=virtio,format=raw,readonly=on,file.driver=vvfat,file.dir=$$m/seed,file.label=CIDATA \
		-virtfs local,path=$$m/share,mount_tag=share,security_model=none \
		-virtfs local,path=$(CURDIR),mount_tag=repo,security_model=none,readonly=on \
		-smbios type=1,serial=ds=nocloud -netdev user,id=n0,restrict=on -device virtio-net-pci,netdev=n0,romfile= || s=1; \
	cat $$m/share/job.log $$m/share/test.log 2>/dev/null; \
	want=$$(grep -c '^TestSystemdUnits' $$m/share/list.txt 2>/dev/null); got=$$(grep -c -- '^--- PASS: TestSystemdUnits' $$m/share/test.log 2>/dev/null); \
	if [ "$$(cat $$m/share/test.exit 2>/dev/null)" != 0 ]; then echo 'systemd-units: the cases did not pass in the machine'; s=1; fi; \
	if grep -q -- '--- SKIP' $$m/share/test.log 2>/dev/null; then echo 'systemd-units: a case skipped'; s=1; fi; \
	if [ "$${want:-0}" -eq 0 ] || [ "$${got:-0}" -ne "$$want" ]; then echo "systemd-units: $$got cases passed of the $$want that -test.list lists"; s=1; fi; \
	if ls $$m/share/race/report.* >/dev/null 2>&1; then cat $$m/share/race/report.*; echo 'systemd-units: the race-built test binary reported a data race'; s=1; fi; \
	if [ $$s -ne 0 ]; then tail -n 200 $$m/share/journal.txt $$m/console.log 2>/dev/null; fi; \
	rm -rf $$m; exit $$s

# `make peer-check` is the peer-credential step of the `test` job (ADR-062 decision 18):
# a client run as root is refused by reload-socket and one run as another user cannot
# open its socket. It needs passwordless sudo, so `make check` does not run it. It fails,
# and does not skip, when it cannot run the cases.
.PHONY: peer-check
peer-check:
	out=$$(AIOPS_PEER_SUDO=1 go test -count=1 -v -run '^TestPeerCredentialsAcrossUsers$$' ./plugins/reload-socket 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '--- PASS: TestPeerCredentialsAcrossUsers'

# `make plugin-check` is standing rule 2 (ADR-060 decisions 32 and 36; ADR-020 decision
# 13; ADR-061 decision 23), which `make check` runs last and the `test` job runs as a
# step: a Go test builds aiopsctl, makes a throwaway $AIOPS_HOME trust the manifest it
# embeds through a key made in the test, and runs plugin check on every plugin under
# plugins/ and examples/; a T3 boot runs a row of each, in the test binary or in the cli
# profile of that aiopsctl. -short skips both cases, so this target fails, and does not
# skip, when they do not run. make check needs no container runtime: on a host with
# none, step 7 of plugin check of remote code is not run, which the case prints and
# passes, unless AIOPS_PLUGIN_CHECK_RUNTIME is "required", the switch of ADR-061
# decision 62 that the test job of CI sets, with the pinned runtime, so that a step
# that did not run fails it. From T4 the plugins it checks include the remote Python
# stamper, examples/stamper-remote, which step 4 starts on the pinned interpreter and
# whose step 7 packs its image from the base image by digest and the wheels that this
# target fills before the case runs (ADR-063 decisions 19 and 31; ADR-044 decision 37,
# Q18: the Python examples need the interpreter on the machine that runs the target). The
# target therefore needs python-env and runs under its environment (G4-D3, G4-D24, G4-D25).
.PHONY: plugin-check
plugin-check: python-env
	set -a; . $(PYENV); set +a; \
	rm -rf examples/stamper-remote/wheels; mkdir -p examples/stamper-remote/wheels; \
	cp $(WHEELHOUSE)/grpcio-*.whl $(WHEELHOUSE)/protobuf-*.whl $(WHEELHOUSE)/typing_extensions-*.whl \
		$(PYLOCAL)/wheelhouse/aiops_sdk-*.whl examples/stamper-remote/wheels/; \
	out=$$(go test -count=1 -v -timeout 20m -run '^(TestPluginCheckOnEveryPlugin|TestBootOfEachPluginsRow)$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && ! echo "$$out" | grep -q -- '--- SKIP' && \
		[ $$(echo "$$out" | grep -c -- '^--- PASS: Test') -eq 2 ]

# The pinned interpreter (ADR-041 decisions 30 and 46; ADR-063 decisions 27, 34 and 37;
# G4-D2): CPython 3.12.16 of python-build-standalone release 20261201, the one supported
# interpreter, fetched by URL and by the SHA-256 that the release's SHA256SUMS lists, and
# unpacked in a cache outside the tree. The archive is never copied into the repository,
# never baked into an image, and no program runs where it was fetched: every one runs from
# the unpacked cache.
PY_VERSION := 3.12.16
PY_RELEASE := 20261201
PY_ARCHIVE := cpython-$(PY_VERSION)+$(PY_RELEASE)-x86_64-unknown-linux-gnu-install_only.tar.gz
PY_URL     := https://github.com/astral-sh/python-build-standalone/releases/download/$(PY_RELEASE)/cpython-$(PY_VERSION)%2B$(PY_RELEASE)-x86_64-unknown-linux-gnu-install_only.tar.gz
PY_SHA256  := ed82eead6b80ced86c75b6c7ecaa204e2dc4cb5b780eea0475f68414595afe55
# What every checkout shares, keyed by its hash (G4-D45): the unpacked interpreter and,
# from the commit that adds the dependency set, the wheelhouse and the kept grpcio sdist.
PYDIR      ?= $(HOME)/.cache/aiops-platform/python-$(PY_VERSION)-$(PY_RELEASE)
# A pin change selects a new wheelhouse. A matching directory alone does not prove that
# the download completed or that each wheel still matches its hash.
WHEELHOUSE := $(PYDIR)/wheelhouse-$(shell sha256sum python/constraints.txt | cut -c1-16)
# What belongs to one checkout (G4-D45), in the ignored /.python at the repository root,
# outside python/ so that no line count, U1 or U2 walk reads it: the venv with this
# checkout's aiops-sdk, its wheel, dist/, the environment file and the stamp.
PYLOCAL    := $(CURDIR)/.python
PY         := $(PYLOCAL)/venv/bin/python
PYDIST     ?= $(PYLOCAL)/dist
PYENV      := $(PYLOCAL)/env
PYSTAMP    := $(PYLOCAL)/stamp
# The console script of the wheel, which aiopsctl starts as a program (G4-D13); the
# aiopsctl of the repository, which reads a manifest through boot's reader (G4-D15); and
# the throwaway home that the tests read one on (G4-D38, its note of 2026-12-11 at
# ADR-048 decision 27).
AIOPSSDK   := $(PYLOCAL)/venv/bin/aiops-sdk
AIOPSCTL   := $(PYLOCAL)/bin/aiopsctl
PYHOME     := $(PYLOCAL)/home
PYFETCHED  := $(PYDIR)/fetched-$(PY_VERSION)-$(PY_RELEASE)
# The kept sdist of the gRPC runtime (ADR-054 decision 50; G4-D32): fetched by its SHA-256
# into the shared cache and copied unmodified into the release output, never compiled.
GRPCIO_VERSION      := 1.85.4
GRPCIO_SDIST        := grpcio-$(GRPCIO_VERSION).tar.gz
GRPCIO_SDIST_URL    := https://files.pythonhosted.org/packages/90/c7/37a4a43210ef2ecbf570a84e66c61c8a197db3c4057dc23b20263875f9af/grpcio-$(GRPCIO_VERSION).tar.gz
GRPCIO_SDIST_SHA256 := 45c4efd77dbfbb92cfebe493518c7e2a97ef3f4da2673508f81214b7493d7cca

$(PYFETCHED):
	mkdir -p $(PYDIR)
	curl -fsSLo $(PYDIR)/$(PY_ARCHIVE) '$(PY_URL)'
	printf '%s  %s\n' $(PY_SHA256) $(PYDIR)/$(PY_ARCHIVE) | sha256sum -c -
	tar -xzf $(PYDIR)/$(PY_ARCHIVE) -C $(PYDIR)
	touch $@

# `make python-env` prepares the interpreter of one checkout (ADR-063 decision 37; G4-D2
# and G4-D45). The archive is fetched once into $(PYDIR), which every checkout shares,
# checked against its SHA-256 and unpacked there; this checkout then makes its own venv
# from it under /.python, and writes $(PYLOCAL)/env, which the targets that run Python
# source. The network is used here alone (G4-D39). The stamp keys the venv to the
# archive's hash, the pin file and the tree of python/, and what the targets copy from the
# cache. Check the shared wheels independently of the installed packages and the caller's
# pip configuration, including on a stamp hit. The stamp is removed before the venv it
# names, so a failed rebuild leaves none behind.
.PHONY: python-env
python-env: export PYTHONDONTWRITEBYTECODE := 1
python-env: $(PYFETCHED)
	@mkdir -p $(PYLOCAL)
	@stamp=$$({ sha256sum $(PYDIR)/$(PY_ARCHIVE); cat python/constraints.txt 2>/dev/null; \
		find python -type f -print | LC_ALL=C sort | xargs -r sha256sum; } | sha256sum | cut -d' ' -f1); \
	wheels_ready() { \
		[ -d $(WHEELHOUSE) ] && PIP_CONFIG_FILE=/dev/null $(PY) -I -m pip --isolated install \
			--dry-run --ignore-installed --require-hashes --no-index --only-binary=:all: --no-deps \
			--find-links $(WHEELHOUSE) -r python/constraints.txt >/dev/null 2>&1; \
	}; \
	if [ -f $(PYSTAMP) ] && [ "$$(cat $(PYSTAMP))" = "$$stamp" ] && [ -x $(AIOPSSDK) ] && \
		wheels_ready; then \
		echo 'python-env: the environment of this checkout is current'; exit 0; fi; \
	echo "python-env: the environment of this checkout is absent or stale; making it"; \
	rm -f $(PYSTAMP); \
	rm -rf $(PYLOCAL)/venv; \
	$(PYDIR)/python/bin/python3 -I -m venv $(PYLOCAL)/venv || exit 1; \
	if ! wheels_ready; then \
		$(PY) -I -m pip download --require-hashes --only-binary=:all: --no-deps \
			-d $(WHEELHOUSE) -r python/constraints.txt || exit 1; fi; \
	mkdir -p $(PYDIR)/sdist; \
	if [ ! -f $(PYDIR)/sdist/$(GRPCIO_SDIST) ]; then \
		curl -fsSLo $(PYDIR)/sdist/$(GRPCIO_SDIST) '$(GRPCIO_SDIST_URL)' || exit 1; fi; \
	printf '%s  %s\n' $(GRPCIO_SDIST_SHA256) $(PYDIR)/sdist/$(GRPCIO_SDIST) | sha256sum -c - || exit 1; \
	PIP_CONFIG_FILE=/dev/null $(PY) -I -m pip --isolated install --require-hashes --no-index --only-binary=:all: --no-deps \
		--find-links $(WHEELHOUSE) -r python/constraints.txt || exit 1; \
	rm -f $(PYLOCAL)/wheelhouse/aiops_sdk-*.whl; \
	$(PY) -I -m pip wheel --no-deps --no-index --no-build-isolation ./python \
		-w $(PYLOCAL)/wheelhouse || exit 1; \
	$(PY) -I -m pip install --no-deps --no-index --find-links $(PYLOCAL)/wheelhouse aiops-sdk || exit 1; \
	$(PY) -I -m pip check || exit 1; \
	printf 'PATH=%s/venv/bin:$$PATH\nAIOPS_PYTHON=%s\nAIOPS_SDK=%s/venv/bin/aiops-sdk\nPYTHONDONTWRITEBYTECODE=1\n' \
		$(PYLOCAL) $(PY) $(PYLOCAL) > $(PYENV); \
	printf '%s\n' "$$stamp" > $(PYSTAMP).tmp && mv -f $(PYSTAMP).tmp $(PYSTAMP) || exit 1

# `make python` is the Python job (ADR-063 decisions 36 and 37): the standard library that
# the pinned interpreter reports against tools/python-stdlib.txt, which U2 reads, the
# keywords that tools/internal/pynames/keywords.txt holds against keyword.kwlist of the
# same interpreter (G4-D10), and the line count of the hand-written Python, over the same
# arguments that the check target holds it to (G4-D1); the manifest parity of every
# plugin.toml directory that git ls-files names, which aiops-sdk manifest writes (ADR-048
# decision 26; G4-D46); and the tests of python/tests, which read a manifest through
# boot's reader on the throwaway home that the case AIOPS_TEST_HOME writes (G4-D38, its
# note of 2026-12-11 at ADR-048 decision 27). It fails on any step that skips, and it
# uses the network in python-env alone (G4-D39).
.PHONY: python
python: python-env
	$(PY) -I -c 'import sys; print("\n".join(sorted(sys.stdlib_module_names)))' > $(PYLOCAL)/stdlib.txt
	sed '/^#/d' tools/python-stdlib.txt | diff -u - $(PYLOCAL)/stdlib.txt
	$(PY) -I -c 'import keyword; print("\n".join(sorted(keyword.kwlist)))' > $(PYLOCAL)/keywords.txt
	sed '/^#/d' tools/internal/pynames/keywords.txt | diff -u - $(PYLOCAL)/keywords.txt
	$(KC) lines python 4300 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests
	$(PY) -I -m pip check
	$(MAKE) --no-print-directory python-dist
	@# ADR-048 decisions 26 and 27, and G4-D46: the command writes the whole of plugin.yaml,
	@# so the file of every plugin.toml directory that git ls-files names is the file that it
	@# writes now, byte for byte.
	@tmp=$$(mktemp -d) || exit 1; trap 'rm -rf "$$tmp"' EXIT; \
	for dir in $$(git ls-files -- '*plugin.toml' | sed 's|/plugin.toml$$||' | LC_ALL=C sort -u); do \
		PYTHONPATH=$(CURDIR)/python/tests $(AIOPSSDK) manifest --out "$$tmp/plugin.yaml" "$$dir" || exit 1; \
		cmp "$$dir/plugin.yaml" "$$tmp/plugin.yaml" || exit 1; \
	done
	@# G4-D38, its note of 2026-12-11 at ADR-048 decision 27: the throwaway home that the
	@# tests read a manifest through, written by the case beside builtAiopsctl, and the
	@# aiopsctl of the repository, both exported for the tests and for aiopsctl itself.
	@mkdir -p $(PYLOCAL)/bin
	go build -trimpath -tags=grpcnotrace -o $(AIOPSCTL) ./cmd/aiopsctl
	AIOPS_TEST_HOME=$(PYHOME) go test -count=1 -run '^TestPythonHome$$' ./cmd/aiopsctl
	@# -p pytester gives the case of the fixture the pytester plugin, and the pytest11
	@# entry point of the wheel loads aiops_sdk.testing._plugin, which registers the fixture
	@# named host (ADR-041 decision 33; G4-D14). The step fails on a skip, since the job
	@# runs every case.
	@out=$$(AIOPSCTL=$(AIOPSCTL) AIOPS_SDK=$(AIOPSSDK) AIOPS_HOME=$(PYHOME) PYTHONPATH=$(CURDIR)/python/tests \
		PATH=$(PYLOCAL)/venv/bin:$$PATH \
		$(PY) -I -B -m pytest -p no:cacheprovider -p pytester -q python/tests 2>&1); s=$$?; echo "$$out"; \
	[ $$s -eq 0 ] || exit $$s; \
	if echo "$$out" | grep -qE '[0-9]+ skipped'; then \
		echo 'python: a case of python/tests skipped, and the Python job runs every case'; exit 1; fi
	@# ADR-063 decision 37 and the note of 2026-12-11 under it (G4-D22): the Go cross tests
	@# of serve() run race-built on the pinned interpreter, and the job fails on a skip, on a
	@# race report, or on a PASS count other than the one go test -list gives.
	@r=$$(mktemp -d); trap 'rm -rf "$$r"' EXIT; \
	for t in './test/remotewire:^TestPython' './test/recomposition:^TestPythonStamperVolatile$$'; do \
		pkg=$${t%%:*}; run=$${t#*:}; \
		want=$$(AIOPS_PYTHON=$(PY) go test -list "$$run" "$$pkg" | grep -c '^Test'); \
		out=$$(AIOPS_PYTHON=$(PY) GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
			go test -count=1 -v -run "$$run" "$$pkg" 2>&1); s=$$?; echo "$$out"; \
		[ $$s -eq 0 ] || exit $$s; \
		if echo "$$out" | grep -q -- '--- SKIP'; then \
			echo "python: a cross test of $$pkg skipped, and the Python job runs every one"; exit 1; fi; \
		if ls $$r/report.* >/dev/null 2>&1; then cat $$r/report.*; echo "python: a cross test of $$pkg reported a data race"; exit 1; fi; \
		got=$$(echo "$$out" | grep -c '^--- PASS: Test'); \
		[ $$got -eq $$want ] || { echo "python: $$got PASS lines of $$pkg, and go test -list names $$want"; exit 1; }; \
	done

# `make python-dist` writes the release output of aiops-sdk (ADR-041 decision 34; ADR-044
# decision 6; G4-D32) into $(PYDIST), with AIOPS_RELEASE setting the version, and keeps the
# grpcio sdist of the pin in mpl-sources/ beside the APSL-2.0 text of 10.5 (b) and the
# notice of Lucent Technologies of 10.5 (c), unmodified, as ADR-054 decision 50 has it. It
# fetches nothing: the sdist comes from the shared cache (G4-D39).
.PHONY: python-dist
python-dist: python-env
	@mkdir -p $(PYDIST)/mpl-sources
	$(PY) -I -B -c 'import sys; sys.path.insert(0, "python/_build"); import backend; print(backend.build_wheel("$(PYDIST)")); print(backend.build_sdist("$(PYDIST)"))'
	cp $(PYDIR)/sdist/$(GRPCIO_SDIST) $(PYDIST)/mpl-sources/$(GRPCIO_SDIST)
	cp python/THIRD_PARTY_LICENSES/cares-APSL-2.0.txt $(PYDIST)/mpl-sources/APSL-2.0.txt
	cp python/THIRD_PARTY_LICENSES/re2-dtoa-notice $(PYDIST)/mpl-sources/dtoa.txt
	printf '%s  %s\n' $(GRPCIO_SDIST_SHA256) $(PYDIST)/mpl-sources/$(GRPCIO_SDIST) | sha256sum -c -

TEST_STORES_ENV := $(RUNTIME_DIR)/stores.env

# `make test-stores` starts the throwaway stores, PostgreSQL and the object store, through
# tools/teststores and writes $(RUNTIME_DIR)/stores.env (ADR-064 decisions 36 and 55). It does not call the local
# container-runtime target, which stops the host daemon with sudo; where a runtime is
# present it uses it, and an existing AIOPS_TEST_DSN or AIOPS_TEST_S3 is passed through.
# With no runtime it fails and names the variable of the store that is missing.
.PHONY: test-stores test-stores-clean
test-stores:
	@mkdir -p $(RUNTIME_DIR)
	@if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	umask 077; envfile=$$(mktemp "$(TEST_STORES_ENV).XXXXXXXX") || exit 1; \
	trap 'rm -f "$$envfile"' EXIT; \
	CGO_ENABLED=0 go run ./tools/teststores -state "$(RUNTIME_DIR)/stores.owner" > "$$envfile" && mv -f "$$envfile" "$(TEST_STORES_ENV)"
test-stores-clean:
	@if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	go run ./tools/teststores -state "$(RUNTIME_DIR)/stores.owner" -clean

# `make infra-suites` is the infra-suites job (ADR-064 decision 55): the S3 group-1
# store-backed cases that exist, with stores.env from `make test-stores` sourced for the
# run and the stores it started removed on exit. It fails, and does not skip, when the
# DSN or the S3 endpoint is unset or one of the required cases does not pass: output is kept with -v and a
# `--- SKIP` line, a failing go test, or a missing PASS line fails the target.
# The T3 boot includes the remote Python example, even on a fresh CI runner.
.PHONY: infra-suites
infra-suites: python-env test-stores
	@set -a; . $(PYENV) || exit 1; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	if [ -z "$$AIOPS_TEST_DSN" ]; then echo 'infra-suites: AIOPS_TEST_DSN is unset; the group-1 store-backed suites need the test store' >&2; exit 1; fi; \
	if [ -z "$$AIOPS_TEST_S3" ]; then echo 'infra-suites: AIOPS_TEST_S3 is unset; the group-4 store-backed suites need the object test store' >&2; exit 1; fi; \
	s=0; \
	go test -count=1 ./internal/container ./tools/teststores || s=$$?; \
	out=$$(go test -count=1 -v -run '^TestObjectStoreAnswersOnS3$$' ./tools/teststores 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestObjectStoreAnswersOnS3 ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(cd sdk/testkit && go test -race -count=1 -v ./sqlfake 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOpenOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestProvisionSchemaOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestTwoInstancesOnOneServerOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestFourKeysOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestConformanceOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestTypedOperationsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestProvisionThroughAMigratorOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestAFileReachesTheRowsOfEveryTenantOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestApplyNamespaceAfterAnEndBetweenStepsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestNamespaceVersionsAndRightsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestGrantNamespaceRunsAgainAfterADeadlockOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestTwoInstancesOfAnEventsProviderOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestBootstrap(OnDSN|TwoDBConnectIsolationOnDSN|RoleSwitchingOnDSN)$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBootstrapOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBootstrapTwoDBConnectIsolationOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBootstrapRoleSwitchingOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(SQLPlatform|LeaseDoneClosesOnSessionLoss|ReleasedLeaseFreesTheLock)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSQLPlatformOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestLeaseDoneClosesOnSessionLossOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestReleasedLeaseFreesTheLockOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestConformance$$' ./plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/limiter ./plugins/jobs-queue ./plugins/events-outbox ./test/dist/plugins/events-poll ./plugins/secrets 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	[ "$$(printf '%s\n' "$$out" | grep -c -- '^--- PASS: TestConformance ')" -eq 8 ] || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestConformance$$' ./plugins/blob-s3 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '^--- PASS: TestConformance ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(Durable(OnDSN|LeaderLockOnDSN)|StaticMigratorOnDSN|IdleLeaderLosesLockOnDSN|KVPostgresOnDSN|KVPostgresSuiteOnDSN|LimiterSuiteOnDSN|LimiterOnDSN|SecretsSuiteOnDSN|SecretsOnDSN)$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurableOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurableLeaderLockOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestStaticMigratorOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestIdleLeaderLosesLockOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestKVPostgresOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestKVPostgresSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestLimiterSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestLimiterOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSecretsSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSecretsOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(JobsQueue(Suite|Schema|Replica|StopKeepsWork|Retention|Bucket|TenantColumn|RunsAConsumer|UniqueUnderLoad|UnloadsInAnOutage|IdleKind|OldJobIsNotHeldBack|Rescue)|StatefulTx)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueSchemaOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueReplicaOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueStopKeepsWorkOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueRetentionOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueBucketOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueTenantColumnOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueRunsAConsumerOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueUniqueUnderLoadOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueUnloadsInAnOutageOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueIdleKindOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueOldJobIsNotHeldBackOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestJobsQueueRescueOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestStatefulTxOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestEventsOutbox(Suite|RegistersAgain|KeepsUp|Restarts|TwoProcesses|)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxRegistersAgainOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxKeepsUpOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxRestartsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsOutboxTwoProcessesOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestPassOnDSN$$' ./plugins/events-outbox/internal/core 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPassOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(MigratorSchemaKeepsItsOwnRights|OldBinaryRunsOnNewerSchema|ParticipantWithoutSchemaGetsItsRole|BadModuleDoesNotStopTheOthers|MigrationCannotCommit|RegistryKeepsNamespaces|PluginThatLeavesTheDriverAppliesItsNextVersion)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestMigratorSchemaKeepsItsOwnRightsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOldBinaryRunsOnNewerSchemaOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestParticipantWithoutSchemaGetsItsRoleOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBadModuleDoesNotStopTheOthersOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestMigrationCannotCommitOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRegistryKeepsNamespacesOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(StandbyIsActiveAndWithholdsDurable|StandbyTakesOver|LeaderRecoversAfterSessionLoss|ExpansionRetriesAfterAnOutage|RefusedRowIsNotTriedAgain|DetachIsTriedAgainAfterAnOutage|RestoredCandidateLosesItsRoles|RowMountedDuringTheFirstTerm|RestoredCandidateOfALostTerm|LeaderRefusesACatalogWithoutItsColumn|SlowRowTakesNoTimeOfTheOthers|RowThatNeverEndsHoldsUpNothing|OperationWaitsOnceForSlowRows|DurableSuite)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestStandbyIsActiveAndWithholdsDurableOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestStandbyTakesOverOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestLeaderRecoversAfterSessionLossOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestExpansionRetriesAfterAnOutageOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRefusedRowIsNotTriedAgainOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDetachIsTriedAgainAfterAnOutageOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRestoredCandidateLosesItsRolesOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurableSuiteOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRowMountedDuringTheFirstTermOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRestoredCandidateOfALostTermOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestLeaderRefusesACatalogWithoutItsColumnOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSlowRowTakesNoTimeOfTheOthersOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRowThatNeverEndsHoldsUpNothingOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOperationWaitsOnceForSlowRowsOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(DurablePurge|InterruptedPurge|RegistryFollowsTheVersionTable|PurgeAfterRestartNamesTheMissingKind|PurgeKeepsTheSchemaOfAnotherTenant|PurgeForAnUnknownTenantDropsNothing|PurgeOfAProviderKeepsTheSharedOutbox|PurgeEndsWithItsContext)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurablePurgeOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestInterruptedPurgeOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRegistryFollowsTheVersionTableOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPurgeAfterRestartNamesTheMissingKindOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPurgeEndsWithItsContextOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestPurgeForAnUnknownTenantDropsNothingOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(RemoveDetachesDisableKeeps|StandbyBootsAndServes|RefusedMigrationIsNamedToTheOperator|SlowMigrationDoesNotStopBoot|DurableRemountedInAnOutage|ReloadWithAWrongDSNIsRolledBack|SecretRefBehindTheLeaderNamesTheCycle)OnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRemoveDetachesDisableKeepsOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestStandbyBootsAndServesOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRefusedMigrationIsNamedToTheOperatorOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSlowMigrationDoesNotStopBootOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurableRemountedInAnOutageOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestReloadWithAWrongDSNIsRolledBackOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSecretRefBehindTheLeaderNamesTheCycleOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestOutbox(NamespaceOnDSN|SQL(OnDSN|PassesTheSuiteOnDSN|RelayRegistersAgainOnDSN))$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOutboxNamespaceOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOutboxSQLOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOutboxSQLRelayRegistersAgainOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestOutboxSQLPassesTheSuiteOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestDurableReloadOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDurableReloadOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestRemoteDurableOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRemoteDurableOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestKVSwapThatRestartsItsDatabaseOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestKVSwapThatRestartsItsDatabaseOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestKVSwapOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestKVSwapOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestEventsSwapOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEventsSwapOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestEnableEventsPollLiveOnDSN$$' ./test/dist 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestEnableEventsPollLiveOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestRelayOnDSN$$' ./test/dist/plugins/events-poll 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRelayOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestSQLPostgresOnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSQLPostgresOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(AsRestoresTheCallersRole|AsRestoresAfterErrorAndPanic|UnloadWaitsForAnAdmittedCommit|CommitRefusedAfterUnload|MaintainTakesNoCallerLease|ListenLeavesNoSessionState|UpsertKeepsTwoTenantsApart|SameTableNameInTwoSchemas|Arbitration|DrainedAnswersAfterUnload)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestAsRestoresTheCallersRoleOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestAsRestoresAfterErrorAndPanicOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestUnloadWaitsForAnAdmittedCommitOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestCommitRefusedAfterUnloadOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestMaintainTakesNoCallerLeaseOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestListenLeavesNoSessionStateOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestUpsertKeepsTwoTenantsApartOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSameTableNameInTwoSchemasOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestArbitrationOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestDrainedAnswersAfterUnloadOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(cd sdk && go test -race -count=1 -v -run '^Test(CheckCatalogRefusesMissingTableAndColumn|UpsertWithoutTenantIndexRefused)OnDSN$$' ./def/sql/v0/driver 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestCheckCatalogRefusesMissingTableAndColumnOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestUpsertWithoutTenantIndexRefusedOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestRolePoolIsResetOnSchemaNotice$$' ./plugins/sql-postgres 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestRolePoolIsResetOnSchemaNotice ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^Test(SQLDriverWaitsForRolesAndNamespaces|ParticipantWithoutSchemaReachesNoTableByName|CatalogOfTheBinaryIsChecked|FullPoolHoldsUpNoCheck|NoTenantReachesNoRow|MigrationEndsWithItsConsumer)OnDSN$$' ./cmd/aiopsctl/smokeboot 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestSQLDriverWaitsForRolesAndNamespacesOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestParticipantWithoutSchemaReachesNoTableByNameOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestCatalogOfTheBinaryIsCheckedOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestFullPoolHoldsUpNoCheckOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestNoTenantReachesNoRowOnDSN ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestMigrationEndsWithItsConsumerOnDSN ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestBoot$$' ./internal/authoring 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBoot ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestBootsTheShippedDevProfile$$' ./cmd/aiops 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBootsTheShippedDevProfile ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestBootOfEachPluginsRow$$' ./cmd/aiopsctl 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestBootOfEachPluginsRow ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(go test -race -count=1 -v -run '^TestPluginCheckOnEveryPlugin$$/^plugins$$/^(durable|sql-postgres|sql-platform|tenant-handle)$$' ./cmd/aiopsctl 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	for p in durable sql-postgres sql-platform tenant-handle; do printf '%s\n' "$$out" | grep -q -- "--- PASS: TestPluginCheckOnEveryPlugin/plugins/$$p " || ok=0; done; \
	[ $$ok -eq 1 ] || s=1; \
	out=$$(MATRIX_STEP=S3 go test -race -count=1 -v -run '^Test(FailureMatrix|KernelDBOutage)$$' ./test/failure-matrix 2>&1); c=$$?; printf '%s\n' "$$out"; \
	ok=1; [ $$c -eq 0 ] || ok=0; printf '%s\n' "$$out" | grep -q -- '--- SKIP' && ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestFailureMatrix ' || ok=0; \
	printf '%s\n' "$$out" | grep -q -- '--- PASS: TestKernelDBOutage ' || ok=0; \
	[ $$ok -eq 1 ] || s=1; \
	exit $$s

# `make check` runs its steps in one recipe under a shell trap that stops the stores
# that test-stores started, on success and on failure (ADR-064 decision 55).
.PHONY: check
check: test-stores
	@set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	trap '$(MAKE) --no-print-directory test-stores-clean' EXIT INT TERM; \
	$(MAKE) --no-print-directory check-steps

.PHONY: check-steps
check-steps:
	test -z "$$(gofmt -l . | tee /dev/stderr)"
	go build ./...
	go vet ./...
	@# The race-built tests of the operations library take 465 to 590 s beside two
	@# other copies and nine runs of the line passed go test's default bound of ten
	@# minutes under load (§4 (as), its closing paragraph). The package runs with
	@# a bound of its own; every other package of the root module runs as before.
	go test -race -short -count=1 $$(go list ./... | grep -v '/plugins/operations/internal/operations$$')
	go test -race -short -count=1 -timeout 30m ./plugins/operations/internal/operations
	cd sdk/kernel && go build ./... && go vet ./... && go test -race -count=1 ./...
	cd sdk/testkit && go build ./... && go vet ./... && go test -race -count=1 ./...
	cd sdk && go build ./... && go vet ./... && go test -race -count=1 ./...
	@# ADR-063 decisions 37 and 43: the two nested modules of the remote protocol, each in
	@# its own directory, since no other step enters them. The SDK is five modules.
	cd sdk/remote && go build ./... && go vet ./... && go test -race -count=1 ./...
	cd sdk/remotehost && go build ./... && go vet ./... && go test -race -count=1 ./...
	@# The owner answers of 2026-12-04 on group 1 and the second of that date, answer 4
	@# (ADR-041 decision 35): sdk/remotehost builds on every platform on which grpc-go,
	@# which it links, builds, the Unix socket form only on unix. grpc-go v1.82.1 does not
	@# build for plan9, a limit of grpc-go, so neither does sdk/remotehost. The package is
	@# named, since a pattern alone matches no package that the constraints exclude, and
	@# the build then passes.
	cd sdk/remotehost && GOOS=windows go build . ./... && GOOS=darwin go build . ./...
	@# ADR-060 decision 42: the handshake freeze, in the module sdk/remote (ADR-063 decision 6).
	cd sdk/remote && go test -count=1 ./handshake
	@# ADR-060 decisions 21 and 36; ADR-044 decisions 23, 28 and 29: the served copies of
	@# the go.mod of the root module and of each SDK module, six served modules, and the
	@# files of their zips.
	go test -count=1 -run '^(TestServedGoMod|TestServedModuleFiles)$$' ./internal/builder
	cd sdk/kernel && go test -count=1 -coverprofile=cover.out ./...
	$(KC) modfile sdk/kernel
	$(KC) modfile sdk $(MOD)/sdk/kernel $(MOD)/sdk/testkit github.com/jackc/pgx/v5 github.com/jackc/pgpassfile github.com/jackc/pgservicefile github.com/jackc/puddle/v2 golang.org/x/sync golang.org/x/text
	$(KC) modfile sdk/testkit $(MOD)/sdk $(MOD)/sdk/kernel go.uber.org/goleak github.com/jackc/pgx/v5 github.com/jackc/pgpassfile github.com/jackc/pgservicefile github.com/jackc/puddle/v2 golang.org/x/sync golang.org/x/text
	@# ADR-063 decisions 7 and 43: the closed require list of each remote module, which
	@# gains a line only with the code that needs it.
	$(KC) modfile sdk/remote $(MOD)/sdk $(MOD)/sdk/kernel $(MOD)/sdk/remotehost google.golang.org/protobuf google.golang.org/grpc golang.org/x/net golang.org/x/sys golang.org/x/text google.golang.org/genproto/googleapis/rpc
	$(KC) modfile sdk/remotehost $(MOD)/sdk $(MOD)/sdk/kernel $(MOD)/sdk/remote google.golang.org/protobuf google.golang.org/grpc golang.org/x/net golang.org/x/sys golang.org/x/text google.golang.org/genproto/googleapis/rpc
	@# ADR-063 decision 36: the caps that S2b grows or adds were settled at the S2b exit
	@# on 2026-12-15, each the measured count plus ten per cent, rounded up to the next
	@# hundred (at least 100), here, in ci.yml and in the ADR together; every other package
	@# keeps the cap fixed at the S2a exit. No provisional cap remains. A generated file
	@# counts against no cap and is listed apart (decision 53), where its line names it with
	@# generated=<pattern> as a file that a parity check writes again, as the lines of the
	@# module sdk/remote do.
	@# ADR-060 decision 35: the caps fixed at the S2a exit, each the count measured on the
	@# commit that closes S2a plus ten per cent, rounded up to the next hundred.
	$(KC) lines sdk/plugin 2100
	$(KC) lines internal/plugingen 1600
	@# cmd/aiopsctl and its launcher, internal/aiopsctl, which the aiopsctl that dist build
	@# writes runs too, share one budget (ADR-060 decision 35, second note of 2026-11-25).
	$(KC) lines cmd/aiopsctl/smokeboot 300
	$(KC) lines cmd/aiopsctl:internal/aiopsctl 300 smokeboot
	$(KC) lines internal/builder 4900
	@# ADR-061: the operations library, plugins/operations: the row package, internal/
	@# skipped, and its internal package, with the client of reload-socket (ADR-062
	@# decision 16), each. The exit cap follows ADR-063 decision 36. The internal
	@# package had 7,600 lines while provisional (6,200 until 2026-12-07).
	$(KC) lines plugins/operations 200 internal
	$(KC) lines plugins/operations/internal/operations 8500
	@# The other production packages that S2a adds (owner answer (4d) of 2026-11-25), and
	@# the root package, manifests.go, each directory under the root a tree of its own.
	$(KC) lines internal/vet 1500
	$(KC) lines internal/packsuite 400
	$(KC) lines internal/authoring 1900
	$(KC) lines plugins/reload-socket 400 internal
	$(KC) lines plugins/reload-socket/internal/socket 400
	$(KC) lines templates 300
	$(KC) lines sdk/testkit/cycle 200
	$(KC) lines sdk/testkit/ocitest 400
	@# ADR-063 decision 29: the mark of a test that is expected to fail, a package that S2b
	@# adds, at its exit cap under decision 36.
	$(KC) lines sdk/testkit/expectfail 200
	$(KC) lines sdk/testkit/sqlfake 300
	@# ADR-063 decision 36: the packages that S2b adds, each at its exit cap
	@# from its first commit: a directory that is not in the tree yet holds no line. The
	@# kernel side of the protocol and the adapter generator, whose directories the
	@# addition of 2026-11-30 under ADR-041 decision 35 names, have 2,200 and 2,400 lines
	@# at the S2b exit; they were 2,000 and 1,600 while provisional (1,500 each until
	@# 2026-12-05, the kernel side 1,900 until 2026-12-07, and the adapter generator 2,100
	@# from the group 4 note of 2026-12-11). The proxy plugin with its internal package,
	@# plugins/remote and plugins/remote/internal/proxy, which the note of 2026-12-05 and
	@# ADR-044 decision 39 name, has 2,300 lines during S3 (1,400 at the S2b exit), its internal package
	@# counted with it (1,500 while provisional, from its first commit). The note of
	@# 2026-11-30 at decision 36 gives the module sdk/remote its rows: the root package,
	@# its subpackages skipped, each sdk/remote/def/<name>/v<N> by the pattern def/*/v*, and
	@# a Go file anywhere else below it refused; the generated handshake; the messages of
	@# aiops.remote.v0; and the generated Go of each contrib definition, in the loop over
	@# sdk/remote/def/*/v* below. Their generated files are listed apart. The note of
	@# 2026-12-07 at decision 36 gives two rows: internal/container, the toolbox package
	@# that runs the container runtime, and plugins/operations/internal/unit, the renderer
	@# of the unit files; internal/container has 2,100 lines at the S2b exit (2,000 at the first settlement, 1,600 while
	@# provisional, 1,700 from the note of 2026-12-10 and 1,800 from the note of
	@# 2026-12-11), and plugins/operations/internal/unit has 300 (700 while provisional).
	$(KC) lines internal/remotesuite 500
	$(KC) lines internal/sqlsite 200
	$(KC) lines internal/container 2600
	$(KC) lines plugins/operations/internal/unit 300
	$(KC) lines sdk/remotehost 2900
	$(KC) lines sdk/remote 500 handshake v0 kernelside 'def/*/v*'
	$(KC) lines sdk/remote/handshake 100 generated=*.pb.go generated=zz_*.go
	$(KC) lines sdk/remote/v0 100 generated=*.pb.go generated=zz_*.go
	$(KC) lines sdk/remote/kernelside 2600
	@# ADR-063 decisions 36 and 53: the hand-written Python of the SDK, every .py under
	@# python/ except tests/ and the generated files, _build/ included, counted from the
	@# commit that creates the directory (G4-D1).
	$(KC) lines python 4300 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests
	$(KC) lines tools/adaptergen 2800
	$(KC) lines tools/teststores 200
	$(KC) lines sdk/def/sidecars/v0 100 fake conformance
	$(KC) lines sdk/def/sidecars/v0/fake 200
	$(KC) lines sdk/def/sidecars/v0/conformance 300
	@# ADR-064 decision 22: the sql definition, its driver package, fake and suite.
	@# ADR-064 decision 54: provisional caps of S3 group 1 for sql, durable and their
	@# providers.
	$(KC) lines sdk/def/sql/v0 800 fake conformance driver
	$(KC) lines sdk/def/sql/v0/driver 2500
	$(KC) lines sdk/def/sql/v0/fake 800
	$(KC) lines sdk/def/sql/v0/conformance 1700
	$(KC) lines plugins/sql-postgres 2500
	$(KC) lines plugins/sql-platform 1000
	$(KC) lines sdk/def/durable/v0 500 fake conformance
	$(KC) lines sdk/def/durable/v0/fake 500
	$(KC) lines sdk/def/durable/v0/conformance 1000
	$(KC) lines plugins/durable:plugins/durable/internal/core 2600 internal
	$(KC) lines sdk/def/kv/v0 300 fake conformance
	$(KC) lines sdk/def/kv/v0/fake 300
	$(KC) lines sdk/def/kv/v0/conformance 700
	$(KC) lines plugins/kv-postgres 900
	$(KC) lines sdk/def/kek/v0 150 fake conformance
	$(KC) lines sdk/def/kek/v0/fake 200
	$(KC) lines sdk/def/kek/v0/conformance 500
	$(KC) lines plugins/kek-local-file 400
	$(KC) lines sdk/def/secrets/v0 300 fake conformance
	$(KC) lines sdk/def/secrets/v0/fake 300
	$(KC) lines sdk/def/secrets/v0/conformance 600
	$(KC) lines plugins/secrets:plugins/secrets/internal/envelope 1000 internal
	$(KC) lines sdk/def/limiter/v0 300 fake conformance
	$(KC) lines sdk/def/limiter/v0/fake 300
	$(KC) lines sdk/def/limiter/v0/conformance 700
	$(KC) lines plugins/limiter:plugins/limiter/internal/bucket 900 internal
	$(KC) lines sdk/def/metrics/v0 300 fake conformance
	$(KC) lines sdk/def/metrics/v0/fake 300
	$(KC) lines sdk/def/metrics/v0/conformance 500
	$(KC) lines sdk/def/tracer/v0 300 fake conformance
	$(KC) lines sdk/def/tracer/v0/fake 300
	$(KC) lines sdk/def/tracer/v0/conformance 500
	$(KC) lines plugins/telemetry 900
	$(KC) lines sdk/def/blob/v0 300 fake conformance
	$(KC) lines sdk/def/blob/v0/fake 300
	$(KC) lines sdk/def/blob/v0/conformance 700
	$(KC) lines plugins/blob-s3:plugins/blob-s3/internal/s3 1500 internal
	$(KC) lines plugins/jobs-queue:plugins/jobs-queue/internal/core 2500 internal
	$(KC) lines sdk/def/http/v0 400 fake conformance
	$(KC) lines sdk/def/http/v0/fake 400
	$(KC) lines sdk/def/http/v0/conformance 900
	$(KC) lines plugins/http-server:plugins/http-server/internal/core 1500 internal
	$(KC) lines plugins/events-outbox:plugins/events-outbox/internal/core 1600 internal
	$(KC) lines sdk/def/jobs/v0 600 fake conformance
	$(KC) lines sdk/def/jobs/v0/fake 700
	$(KC) lines sdk/def/jobs/v0/conformance 1400
	$(KC) lines sdk/def/events/v0 500 fake conformance
	$(KC) lines sdk/def/events/v0/fake 500
	$(KC) lines sdk/def/events/v0/conformance 1200
	$(KC) lines plugins/config-refs 400 internal
	$(KC) lines plugins/config-refs/internal/refs 400
	$(KC) lines sdk/def/configrefs/v0 300 fake conformance
	$(KC) lines sdk/def/launch/v0 1296 fake conformance
	$(KC) lines sdk/def/loader/v0 500 fake conformance
	$(KC) lines sdk/def/composition/v0 209 fake conformance
	$(KC) lines plugins/reload:plugins/reload/internal/engine 1176 internal
	$(KC) lines sdk/def/reload/v0 682 fake conformance
	$(KC) lines plugins/sidecars-static 700
	$(KC) lines sdk/def/tenants/v0:sdk/def/tenants/v0/internal 300 fake conformance internal
	$(KC) lines sdk/def/tenants/v0/fake 200
	$(KC) lines sdk/def/tenants/v0/conformance 400
	$(KC) lines plugins/tenant-handle 200
	$(KC) lines plugins/remote:plugins/remote/internal/proxy 2300 internal
	$(KC) lines . 100 $$(find . -mindepth 1 -maxdepth 1 -type d | sed 's|^\./||')
	go run ./tools/pluginapi .
	$(KC) vocab sdk/kernel tools/kernelcheck/vocabulary.txt
	$(KC) lines sdk/kernel 8200
	$(KC) testctor .
	@# ADR-044 decisions 32 and 37: each Over is limited to its package and
	@# internal/remotesuite. Only kernelside.Over also admits test/remotewire.
	$(KC) seam .
	$(KC) coverage sdk/kernel/cover.out $(MOD)/sdk/kernel
	@# ADR-054 decision 13: the import boundary U2 reads the upstream register, and from
	@# the first .proto file after the handshake file the imports of every .proto file,
	@# resolved against the roots of tools/proto-roots.txt (decisions 39 and 44); from
	@# the commit that creates python/ the imports of every Python file there, against
	@# tools/python-stdlib.txt and imports.python (decision 38). ADR-060
	@# decision 28: no package under test/ or examples/ in cmd/aiops or cmd/aiopsctl. ADR-061
	@# decision 21: no part of the toolbox (plugingen, the analyzer, the templates, the
	@# suites) in cmd/aiops. ADR-044, Consequences: no package of golang.org/x/mod in
	@# cmd/aiops but semver and sumdb/note, which sigstore-go links; the module zip is the
	@# toolbox's.
	$(KC) imports . tools/upstream-components.yaml
	$(KC) pluginvet plugins loader boot
	go run ./tools/deflint .
	@# ADR-060 decisions 11, 20, 28 and 36: manifest parity of every plugin.yaml and its generated tests,
	@# and of the signed distribution manifest of each binary built in the repository; the
	@# release serves no definition outside sdk/def.
	go run ./tools/plugingen .
	@# ADR-063 decisions 13 and 45, and ADR-063 decision 37 with its note of 2026-11-30: the adapter
	@# parity check. The generator fetches the compiler release v36.2 by version and by the
	@# SHA-256 of its archive and of its binary into a temporary directory that it removes,
	@# so it needs the network and linux/amd64, and fails on a generated file under
	@# sdk/remote that differs from what it writes, is missing or is a stray.
	go run ./tools/adaptergen .
	@# ADR-054 decisions 12, 14, 15, 22, 37 and 44, ADR-060 decision 51: the register
	@# check U7, the name lint U1 and suite neutrality U3, over python/ from the commit
	@# that creates it.
	go run ./tools/register .
	go test -count=1 -coverprofile=cover-boot.out ./boot
	go test -count=1 -coverprofile=cover-loader.out ./loader
	@# ADR-063 decision 36: boot's exit cap settled at the S2b exit, above the 10,900 fixed
	@# at the S2a exit (ADR-060 decision 35).
	$(KC) lines boot 12900
	$(KC) vocab boot tools/kernelcheck/vocabulary-boot.txt
	$(KC) coverage cover-boot.out $(MOD)/boot
	$(KC) lines loader 1300
	$(KC) vocab loader tools/kernelcheck/vocabulary-loader.txt
	$(KC) coverage cover-loader.out $(MOD)/loader
	@# ADR-060 decision 35 and ADR-063 decision 36: each toy definition package, at the cap
	@# fixed at the S2a exit, and its fake and its suite, at their exit caps of S2b;
	@# and the generated Go of each contrib definition in the module sdk/remote, every
	@# sdk/remote/def/<name>/v<N> in the tree, at its exit cap (decision 44).
	for d in echoers stampers; do \
		$(KC) lines sdk/def/$$d/v0 100 fake conformance && \
		$(KC) lines sdk/def/$$d/v0/fake 300 && \
		$(KC) lines sdk/def/$$d/v0/conformance 800 || exit 1; \
	done
	for p in sdk/remote/def/*/v*; do \
		$(KC) lines $$p 100 generated=*.pb.go generated=zz_*.go || exit 1; \
	done
	@# ADR-060 decision 35: the suite of each other definition, a package of its own, at
	@# the cap fixed at the S2a exit; the suite of launch has its exit cap of 600, by the
	@# note of 2026-12-07 at ADR-063 decision 36 (500, fixed, until then).
	$(KC) lines sdk/def/clock/v0/conformance 200
	$(KC) lines sdk/def/composition/v0/conformance 400
	$(KC) lines sdk/def/configrefs/v0/conformance 500
	$(KC) lines sdk/def/reload/v0/conformance 400
	$(KC) lines sdk/def/launch/v0/conformance 900
	@# ADR-060 decision 35 and ADR-061, Consequences: the commands definition, its fake and its
	@# suite; the cli row and each command row. command-plugin has its exit cap of S2b
	@# (ADR-063 decision 36).
	$(KC) lines sdk/def/commands/v0 700 fake conformance
	$(KC) lines sdk/def/commands/v0/fake 200
	$(KC) lines sdk/def/commands/v0/conformance 800
	$(KC) lines plugins/cli 200
	$(KC) lines plugins/command-profile 300
	$(KC) lines plugins/command-plugin 800
	$(KC) lines plugins/command-trust 100
	$(KC) lines plugins/command-dist 200
	$(KC) lines plugins/command-key 100
	@# ADR-061 and ADR-063 decision 36: the operations definition, its fake and its suite,
	@# at their exit caps of S2b; the suite has 2,200 and the fake 2,000 by the rule of
	@# decision 36 (their notes of 2026-12-07 and 2026-12-11 raised them while provisional).
	$(KC) lines sdk/def/operations/v0 1100 fake conformance
	$(KC) lines sdk/def/operations/v0/fake 2100
	$(KC) lines sdk/def/operations/v0/conformance 2400
	@# ADR-060 decision 32, standing rule 2: plugin check and a T3 boot of every plugin.
	$(MAKE) --no-print-directory plugin-check
	@# ADR-063 decision 37: the S2b cells of the failure matrix, in the test job. The race
	@# tests above are short and skip the harness, so this step runs it, held to the cells
	@# of S2b, all five unmarked; s1-suites runs every cell of S1 and S2b.
	MATRIX_STEP=S2b go test -race -count=1 -run '^TestFailureMatrix$$' ./test/failure-matrix
	@# ADR-063 decision 29: the report and the count of the tests that are marked expected
	@# to fail (sdk/testkit/expectfail). Each fails on this commit and none fails the
	@# check; one that passes fails it until its mark is removed.
	$(KC) expectfail .
