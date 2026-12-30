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
# is S1, S2b, S3, S5 or S8a, including all five S2b cells without marks (ADR-063 decisions 20
# and 29); those of S3, S5 and S8a need the stores.
# -race in GOFLAGS reaches the suites' nested go build, so the binary is race-built too.
# A cell passes whatever the binary prints and the harness kills it, so GORACE writes
# every race report to a file and any report fails the target. The case of each row below
# the route of an operation runs aiopsctl fifteen times, which takes minutes race-built,
# so it runs without.
.PHONY: s1-suites
s1-suites:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	r=$$(mktemp -d); s=0; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -timeout 30m ./test/failure-matrix/... ./test/recomposition/... ./test/loader-smoke/... || s=$$?; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -run '^(TestInstallAndEnableReachARunningProcess|TestEnableOutcomesOnARunningProcess)$$' ./cmd/aiopsctl || s=$$?; \
	go test -count=1 -run '^TestAnOperationOutlivesTheRowsOfItsRoute$$' ./cmd/aiopsctl || s=$$?; \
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
# wrote, which builds two binaries from nothing; a site that adds a provider of jobs with
# a migrator of its own, built and run on the test database (ADR-064 decision 43); and the
# test release of test/release/dist.yaml built in two phases with a throwaway release key
# (ADR-060 decision 38); and from S6a the builds of aiops-contrib from a contrib input, with
# its manifest beside that of aiops, in the builder and in a copy of the repository (ADR-044,
# addition of 2026-12-23 on S6a). Both modules come from the module proxy into the module
# cache, so `make check` (-short) skips these cases; here they fail, and do not skip, when
# they do not run. The count of PASS lines is 13: the ten cases of the builder, the one of
# plugingen and the two of the test release (G3-D33).
TOOLCHAIN := golang.org/toolchain@v0.0.1-go1.26.8.linux-amd64
SPDXDATA  := github.com/spdx/license-list-data@v3.29.0+incompatible
.PHONY: builder
builder:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	go mod download $(TOOLCHAIN) $(SPDXDATA) || exit 1; \
	go run ./tools/spdxcorpus . || exit 1; \
	out=$$(go test -count=1 -v -timeout 90m -run '^(TestBoringReading|TestStdNotices|TestLicenceReport|TestGRPCNeedsTheTag|TestToolchainLicenceFiles|TestThirdPartyJobsMigrator|TestReleaseBuildTakesContribModules|TestContribManifestListsEveryReleasePluginUnchanged|TestContribModuleMayNotRaiseAPin|TestSiteBuildStillRefusesTheContribOwner)$$' ./internal/builder 2>&1 && \
		go test -count=1 -v -timeout 10m -run '^TestTheContribDistributionInTheRepository$$' ./tools/plugingen 2>&1 && \
		go test -count=1 -v -timeout 120m -run '^(TestDistBuildSignAndUse|TestTestRelease)$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && ! echo "$$out" | grep -q -- '--- SKIP' && \
		[ $$(echo "$$out" | grep -c -- '--- PASS') -eq 13 ]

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
	out=$$(go test -count=1 -v -timeout 90m -run '^TestReleaseAndBuilderImage$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '--- PASS: TestReleaseAndBuilderImage'

# `make contrib` holds the modules under contrib/ on every commit (08-profiles-roadmap-adrs.md
# section 1.5): the tests of each, its suites among them, in its own module; plugin check on
# each, by the aiopsctl of the repository; and each of its rows disabled and none needed by a row
# of the release. `make check` scans the licences of what they link, for the signed manifest of
# aiops-contrib and in U7, and `make infra-suites` boots aiops-contrib on self-host-full beside
# aiops. A case that skips fails the target.
.PHONY: contrib
contrib:
	s=0; \
	for m in contrib/*/go.mod; do d=$${m%/go.mod}; \
		go -C $$d vet ./... && go -C $$d test -race -count=1 ./... || s=1; done; \
	out=$$(go test -count=1 -v -timeout 20m -run '^(TestEveryContribRowIsDisabledAndNoneIsNeeded|TestOnlyTheTwoBundlesDiffer|TestPluginCheckOnEveryContribPlugin)$$' ./dist/contrib ./test/contrib 2>&1) || s=1; \
	echo "$$out"; [ $$s -eq 0 ] && ! echo "$$out" | grep -q -- '--- SKIP' && \
		[ $$(echo "$$out" | grep -c -- '^--- PASS: Test') -eq 3 ]

# `make s6a-exit` is the exit of S6a (ADR-067, "Exit, made checkable"; test/contrib), three times
# on one build. s6a-exit-host builds the images aiops and aiops-contrib in one step from the served
# modules, leaves them in S6A_IMAGES, which has to be empty before, and runs the steps with the
# server of each as a process of this host, on the stores of AIOPS_TEST_DSN and AIOPS_TEST_S3:
# self-host-full on both, the T3 of aiops on both, the swap of blob-s3 for contrib/blob-dir and back
# in the running process, an index composed, signed, published, searched and installed from, with
# each refusal, and the way of the site operator on a site with no identity issuer. s6a-exit-docker
# runs the same steps with a kernel in a container of the engine that $(RUNTIME_DIR)/env names, or
# of the default one, on stores that the test starts, and s6a-exit-podman on the rootless Podman of
# the site user in the pinned machine of make systemd-units, which builds nothing and takes the
# images from S6A_IMAGES. Each test binary is race-built; the servers are those of the release and
# are not. A skip fails each target, and `make check` (-short) skips the tests. The logs stay in
# S6A_EXIT_LOGS, and so does the directory of the machine.
S6A_IMAGES    ?= $(RUNTIME_DIR)/s6a-images
S6A_EXIT_LOGS ?= $(RUNTIME_DIR)/s6a-exit-logs
S6A_EXIT_JOBS := s6a-exit-host s6a-exit-docker s6a-exit-podman
# $(call S6A_EXIT,<test>,<file of the environment>,<command before go test>)
define S6A_EXIT
	go mod download $(TOOLCHAIN)
	mkdir -p "$(S6A_EXIT_LOGS)" "$(S6A_IMAGES)"
	d=$$(mktemp -d "$(abspath $(S6A_EXIT_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	set -a; [ ! -f $(2) ] || . $(2); set +a; \
	$(3) AIOPS_S6A_IMAGES="$(abspath $(S6A_IMAGES))" GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$d/race" \
		go test -count=1 -v -timeout 90m -run '^$(1)$$' ./test/contrib >"$$d/output" 2>&1 || s=1; \
	cat "$$d/output"; \
	if [ $$s -ne 0 ] || grep -q -- '--- SKIP' "$$d/output" || ! grep -q '^--- PASS: $(1) (' "$$d/output"; then \
		echo '$@: the exit did not pass in full'; s=1; fi; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo '$@: a race-built process reported a data race'; s=1; fi; \
	echo "$@: the logs are in $$d"; exit $$s
endef
.PHONY: s6a-exit $(S6A_EXIT_JOBS)
s6a-exit:
	for j in $(S6A_EXIT_JOBS); do $(MAKE) --no-print-directory $$j || exit 1; done
s6a-exit-host:
	$(call S6A_EXIT,TestS6aExitOnTheHost,$(TEST_STORES_ENV),env)
s6a-exit-docker:
	$(call S6A_EXIT,TestS6aExit,$(RUNTIME_DIR)/env,env -u AIOPS_TEST_DSN -u AIOPS_TEST_S3 AIOPS_REMOTE_RUNTIME=docker)

# The job of the machine of s6a-exit-podman, as MACHINE_JOB is that of systemd-units: the site user
# with lingering and its Podman, to which internal/container speaks through the Docker client at its
# socket, the registry of the test on the loopback address, and the images of the two stores.
define S6A_MACHINE_JOB
s=/mnt/share
exec > $$s/job.log 2>&1
set -x
mkdir -p $(CURDIR)
mount -t 9p -o trans=virtio,version=9p2000.L,ro repo $(CURDIR)
install -m 0755 $$s/docker /usr/local/bin/docker
useradd -m site
printf '[[registry]]\nlocation = "127.0.0.1"\ninsecure = true\n' > /etc/containers/registries.conf.d/50-loopback.conf
loginctl enable-linger site
uid=$$(id -u site); home=$$(getent passwd site | cut -d: -f6)
for i in $$(seq 60); do [ -S /run/user/$$uid/bus ] && break; sleep 1; done
as() { runuser -u site -- env -i HOME=$$home USER=site PATH=/usr/local/bin:/usr/bin TMPDIR=$$home/tmp XDG_RUNTIME_DIR=/run/user/$$uid \
  DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$$uid/bus DOCKER_HOST=unix:///run/user/$$uid/podman/podman.sock GORACE=log_path=$$home/race/report \
  AIOPS_S6A_IMAGES=$$s/images AIOPS_REMOTE_RUNTIME=podman "$$@"; }
install -d -o site -m 0700 $$home/race $$home/tmp
as systemctl --user start podman.socket
rpm -q --qf '%{NAME} %{VERSION}-%{RELEASE} %{LICENSE}\n' podman netavark aardvark-dns crun conmon passt systemd
as podman version
as podman load -i $$s/stores.tar
cd $(CURDIR)/test/contrib
as $$s/contrib.test -test.v -test.count=1 -test.timeout=60m -test.run '^TestS6aExit$$' > $$s/test.log 2>&1
echo $$? > $$s/test.exit
mkdir -p $$s/race && cp $$home/race/report.* $$s/race/
journalctl -b --no-pager > $$s/journal.txt
endef
export S6A_MACHINE_JOB
s6a-exit-podman:
	@[ -d "$(S6A_IMAGES)/aiops-contrib" ] || { echo 's6a-exit-podman: the machine builds nothing: run make s6a-exit-host first, which leaves the images in $(S6A_IMAGES)'; exit 1; }
	$(MAKE) --no-print-directory runtime-files
	$(MAKE) --no-print-directory machine-image
	if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	mkdir -p "$(S6A_EXIT_LOGS)" && m=$$(mktemp -d "$(abspath $(S6A_EXIT_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	mkdir -p $$m/seed $$m/share && cp $(RUNTIME_DIR)/bin/docker $$m/share/ && \
	cp -R "$(S6A_IMAGES)" $$m/share/images && chmod -R a+rX $$m/share/images && \
	go test -race -c -o $$m/share/contrib.test ./test/contrib && \
	$(SAVE_STORES) && \
	printf '%s\n' "$$S6A_MACHINE_JOB" > $$m/share/job.sh && \
	$(MACHINE) || { echo '$@: a step before the machine failed'; exit 1; }; \
	$(call BOOT_MACHINE,70m); \
	cat $$m/share/job.log $$m/share/test.log 2>/dev/null; \
	if [ "$$(cat $$m/share/test.exit 2>/dev/null)" != 0 ] || grep -q -- '--- SKIP' $$m/share/test.log || ! grep -q '^--- PASS: TestS6aExit (' $$m/share/test.log; then echo '$@: the exit did not pass in full'; s=1; fi; \
	if ls $$m/share/race/report.* >/dev/null 2>&1; then cat $$m/share/race/report.*; echo '$@: the race-built test binary reported a data race'; s=1; fi; \
	if [ $$s -ne 0 ]; then tail -n 200 $$m/share/journal.txt $$m/console.log 2>/dev/null; fi; \
	echo "$@: the machine is in $$m"; exit $$s

# `make test-release` writes the test release of test/release/dist.yaml, built in its two phases
# with a throwaway key and with the suites of every plugin on the stores of the environment, into
# the one file TEST_RELEASE, which keeps the modes of its programs. The job test-release of CI runs
# it once for a commit (ADR-064, the note of 2026-12-25). Each target that runs on the test release,
# s2a-exit, s2b-exit, s3-exit-steps, s3-exit-restart, remote-runtime and systemd-units, takes the
# file that AIOPS_TEST_RELEASE names, with the SHA-256 in AIOPS_TEST_RELEASE_SHA256, and fails
# unless it is of this checkout (test/release). With no AIOPS_TEST_RELEASE it builds the release.
TEST_RELEASE ?= $(RUNTIME_DIR)/test-release.tar
.PHONY: test-release
test-release:
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	go mod download $(TOOLCHAIN) && mkdir -p "$(dir $(TEST_RELEASE))" && \
	out=$$(AIOPS_TEST_RELEASE= AIOPS_CASE_RELEASE="$(abspath $(TEST_RELEASE))" go test -count=1 -v -timeout 75m -run '^TestBuildTheTestRelease$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '^--- PASS: TestBuildTheTestRelease' && ls -l "$(TEST_RELEASE)"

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
# containers, with their volumes, and the networks and images it makes or pulls. The
# harness starts the stores of each environment, so stores that are given are left out, here
# and in s2b-exit (ADR-064 decision 55).
EXIT_BUILDERS ?= image local
.PHONY: s2a-exit
s2a-exit:
	go mod download $(TOOLCHAIN)
	r=$$(mktemp -d); s=0; \
	for b in $(EXIT_BUILDERS); do \
		out=$$(env -u AIOPS_TEST_DSN -u AIOPS_TEST_S3 AIOPS_EXIT_BUILDER=$$b GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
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
	set -a; . "$(PYENV)"; set +a; \
	r=$$(mktemp -d) || exit 1; s=0; \
	env -u AIOPS_TEST_DSN -u AIOPS_TEST_S3 AIOPS_RUNTIME_DIR="$(abspath $(RUNTIME_DIR))" AIOPS_PYDIR="$(abspath $(PYDIR))" \
		GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$r/report" \
		go test -count=1 -v -timeout 150m -run '^TestS2bExit$$' ./test/remote >"$$r/out" 2>&1 || s=$$?; \
	cat "$$r/out"; \
	if grep -q -- '--- SKIP' "$$r/out" || ! grep -q '^--- PASS: TestS2bExit (' "$$r/out"; then \
		echo 's2b-exit: the exit did not pass in full'; s=1; fi; \
	if ls "$$r"/report.* >/dev/null 2>&1; then cat "$$r"/report.*; echo 's2b-exit: a race-built process reported a data race'; s=1; fi; \
	rm -rf "$$r"; exit $$s

# `make s3-exit` is the exit of S3 (ADR-064 decisions 42 and 55): X1, make infra-suites, and
# then the two jobs of the exit. s3-exit-steps is the test of X2 to X4, X6 and X7: it builds
# the test release with throwaway keys and drives the pipeline, the third-party author and the
# site, each a set of containers on an internal network of its own, with the pinned programs
# in the private runtime of the site. s3-exit-restart is X5, for the providers that PROVIDER names,
# two of them within the 120 minutes of a CI job, or for all of them, one after the other on one
# build of the test release. In CI X1 is the job infra-suites, which the job s3-exit does not repeat. The harness starts every
# store of an environment, so neither reads stores.env, and a store that is given is left out.
# AIOPS_EXIT_DATABASE=memory keeps the database of X5 in memory, as in CI (test/infra/x5_test.go).
# The test is built first and then run, since go test keeps more than a gigabyte of its build for as long as it runs,
# which the second distribution of the site has no room for on a runner.
# The test binary is race-built, GORACE writes every race report of a race-built process to a
# file, and any report fails the target, as a skip does. Each run keeps a directory of its own
# in S3_EXIT_LOGS: the output, which is written there as it comes, so that a job that ends for
# its time says where it was, the race reports, the reports of X5, and of a run that failed what
# every container wrote and the files of the home of the site. Only the CI job sets up the
# outer engine.
S3_EXIT_LOGS ?= $(RUNTIME_DIR)/s3-exit-logs
S3_EXIT_JOBS := s3-exit-steps s3-exit-restart
# $(call S3_EXIT,<test>,<bound of go test>)
define S3_EXIT
	go mod download $(TOOLCHAIN)
	mkdir -p "$(S3_EXIT_LOGS)"
	if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	d=$$(mktemp -d "$(abspath $(S3_EXIT_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	{ env -u AIOPS_TEST_DSN -u AIOPS_TEST_S3 AIOPS_RUNTIME_DIR="$(abspath $(RUNTIME_DIR))" AIOPS_EXIT_LOGS="$$d" \
		$(if $(PROVIDER),AIOPS_RESTART_PROVIDER='$(PROVIDER)') GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$d/race" \
		sh -c 'go test -c -o "$$0" ./test/infra && cd test/infra && exec "$$0" -test.count=1 -test.v -test.timeout=$(2) -test.run=$(1)\$$' "$(abspath $(RUNTIME_DIR))/$@.test" 2>&1; echo $$? > "$$d/status"; } | tee "$$d/output"; \
	if [ "$$(cat "$$d/status")" != 0 ] || grep -q -- '--- SKIP' "$$d/output" || ! grep -q '^--- PASS: $(1) (' "$$d/output"; then \
		echo '$@: the exit did not pass in full'; s=1; fi; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo '$@: a race-built process reported a data race'; s=1; fi; \
	echo "$@: the logs are in $$d"; exit $$s
endef
.PHONY: s3-exit $(S3_EXIT_JOBS)
s3-exit: infra-suites
	$(MAKE) --no-print-directory $(S3_EXIT_JOBS)
s3-exit-steps: runtime-files
	$(call S3_EXIT,TestS3Exit,170m)
s3-exit-restart: runtime-files
	$(call S3_EXIT,TestS3ExitRestart,$(if $(PROVIDER),105m,300m))

# `make s4a-exit` is the exit of S4a (ADR-065, its section on the exit): N1 to N5, the five tests
# of test/tenancy, on the release and the test distribution as built binaries with the real
# providers. The target starts the stores for itself, as infra-suites does. The test binary and
# the servers are race-built, GORACE writes every race report to a file, and any report fails
# the target, as does a skip and a test of the five that leaves no PASS line. Each run keeps a
# directory of its own in S4A_EXIT_LOGS, as those of S3 do.
S4A_EXIT_LOGS ?= $(RUNTIME_DIR)/s4a-exit-logs
S4A_EXIT := TestFirstBootCreatesDefaultOnce TestTwoTreesOnBoundViewsOnly TestNoHandleSeesZeroRows TestAFailedGenerationIsRestoredAndAudited TestASecondProcessFailsReadiness
.PHONY: s4a-exit
s4a-exit:
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	mkdir -p "$(S4A_EXIT_LOGS)" && d=$$(mktemp -d "$(abspath $(S4A_EXIT_LOGS))/run.XXXXXXXX") || exit 1; s=0; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$d/race" go test -count=1 -v -timeout 20m ./test/tenancy >"$$d/output" 2>&1 || s=1; \
	cat "$$d/output"; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo 's4a-exit: a case skipped'; s=1; fi; \
	for t in $(S4A_EXIT); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "s4a-exit: $$t did not pass"; s=1; }; done; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo 's4a-exit: a race-built process reported a data race'; s=1; fi; \
	echo "s4a-exit: the logs are in $$d"; exit $$s

# `make s5-exit` is the exit of S5 (ADR-066, its section on the exit): the attempts to go around the
# policy spine, test/policy-bypass, on the test distribution as a built binary with the real
# providers, two tenants and a webhook; and the cells of S5 of the failure matrix, a policy provider
# that fails and a gate listener that is away or broken. It is run as s4a-exit is, race-built with the
# servers, and fails for a skip and for a test that leaves no PASS line. An attempt of S4b is printed
# as "not yet".
S5_EXIT_LOGS ?= $(RUNTIME_DIR)/s5-exit-logs
S5_EXIT := TestTheTableIsWhole TestTheSpineWrites TestBypass TestTheKernelRefusesAlone TestNoBoundKeyResolvesForAStranger TestFailureMatrix
.PHONY: s5-exit
s5-exit:
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	mkdir -p "$(S5_EXIT_LOGS)" && d=$$(mktemp -d "$(abspath $(S5_EXIT_LOGS))/run.XXXXXXXX") || exit 1; s=0; \
	GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$d/race" go test -count=1 -v -timeout 20m ./test/policy-bypass >"$$d/output" 2>&1 || s=1; \
	MATRIX_STEP=S5 GOFLAGS='$(GOFLAGS) -race' GORACE="log_path=$$d/race" go test -count=1 -v -timeout 20m -run '^TestFailureMatrix$$' ./test/failure-matrix >>"$$d/output" 2>&1 || s=1; \
	cat "$$d/output"; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo 's5-exit: a case skipped'; s=1; fi; \
	for t in $(S5_EXIT); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "s5-exit: $$t did not pass"; s=1; }; done; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo 's5-exit: a race-built process reported a data race'; s=1; fi; \
	echo "s5-exit: the logs are in $$d"; exit $$s

# `make s7-exit` is the exit of S7 (ADR-068, "Exit, made checkable"), in two parts, and
# `make token-load` its measurement. All run test/telemetry on the release.
#
# s7-exit-host needs no container runtime: the built server on the profile dev, with the state that
# prepare.sh writes and the patch of the dev compose, behind the pinned gateway proxy, which is
# supervised as a container is, with the pinned agent that install.sh put on a host, and with four
# recording servers in place of the stores. It takes some 40 minutes, since the first signing key
# signs after five and the case of a new secret goes past two lives of a token. It is race-built,
# servers included, starts the stores of the kernel for itself, as s4a-exit does, and fails on a race
# report, on a skip and on a test that leaves no PASS line.
#
# s7-exit-compose starts deploy/compose/dev.yaml itself, on the container runtime of the job, and a
# machine of the pinned image under QEMU, which installs the agent from its upstream release and
# has kernel BTF for the eBPF templates. It reads the four stores through the query routes and
# opens the pages of the dashboards in the browser of the runner. Its harness starts every store.
# The machine reaches this host and the network of the runner.
#
# token-load asks for 300 tokens a second for five minutes (ADR-002) and writes the figure to
# token-load.json; it has no threshold, and is built as a release is, with no race detector. Each run
# keeps a directory of its own in S7_EXIT_LOGS.
S7_EXIT_LOGS ?= $(RUNTIME_DIR)/s7-exit-logs
# $(call S7_EXIT,<bound of go test>,<tests>)
define S7_EXIT
	mkdir -p "$(S7_EXIT_LOGS)" && d=$$(mktemp -d "$(abspath $(S7_EXIT_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	{ AIOPS_GATEWAY_BIN="$(abspath $(RUNTIME_DIR))/gateway-proxy" AIOPS_AGENT_PACKAGE="$(abspath $(RUNTIME_DIR))/agent.deb" AIOPS_EXIT_LOGS="$$d" GORACE="log_path=$$d/race" \
		GOFLAGS='$(GOFLAGS)$(if $(filter s7-exit-host,$@), -race)' go test -count=1 -v -timeout $(1) -run "^($$(echo $(2) | tr ' ' '|'))$$" ./test/telemetry 2>&1; echo $$? > "$$d/status"; } | tee "$$d/output"; \
	[ "$$(cat "$$d/status")" = 0 ] || s=1; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo '$@: a case skipped'; s=1; fi; \
	for t in $(2); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "$@: $$t did not pass"; s=1; }; done; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo '$@: a race-built process reported a data race'; s=1; fi; \
	echo "$@: the logs are in $$d"; exit $$s
endef
.PHONY: s7-exit s7-exit-host s7-exit-compose token-load
s7-exit: s7-exit-host s7-exit-compose
s7-exit-host token-load: pinned-gateway pinned-agent
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	$(call S7_EXIT,$(if $(filter token-load,$@),45m,120m),$(if $(filter token-load,$@),TestTokenLoad,TestTheFirstTenantBehindTheGateway TestAHostBehindTheGateway))
s7-exit-compose: runtime-files machine-image
	@if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	export AIOPS_MACHINE_IMAGE="$(abspath $(FEDORA_DIR))/$(FEDORA_IMAGE)"; \
	$(call S7_EXIT,80m,TestS7Exit)

# `make s8a-exit` is the exit of S8a (docs/architecture/08-profiles-roadmap-adrs.md section 2.2), in three
# parts, each on the stores that make test-stores starts for the kernel. A part is race-built, servers
# included, and fails on a race report, on a skip and on a test that leaves no PASS line. Each run keeps a
# directory of its own in S8A_EXIT_LOGS.
#
# s8a-exit-host needs no container runtime: the suite of harnesses on three of them, the question of
# test/agentrun on the built binary with a replayed model and with the corpora of the two query definitions
# in place of the telemetry stores, the two server profiles as they are shipped, on the release binary, with
# an incident that goes from its alert to its end on one of them, the eight attempts of
# test/policy-bypass/agents, the cells of S8a of the failure matrix, and evaluation tier V0 with the command
# that makes its reading.
#
# s8a-exit-compose asks the same question of the services of deploy/compose/ask-exit.yaml, which the case
# starts and ends itself, and has the traces tool read the traces store among them; what that answered is
# in traces-corpus.json (ADR-053 decision 32).
#
# s8a-exit-model is started by hand and by no push: a model that a maintainer serves answers the question.
# AIOPS_ASK_MODEL_URL, AIOPS_ASK_MODEL and AIOPS_ASK_MODEL_FROM name it, and AIOPS_ASK_MODEL_KEY is its key
# where it has one (test/agentrun/model_test.go). AIOPS_ASK_STORES names stores that run already, in place
# of the compose file. The run is in model-run.json.
S8A_EXIT_LOGS ?= $(RUNTIME_DIR)/s8a-exit-logs
S8A_HOST      := TestTheSuiteOnThreeHarnesses TestTheQuestionOnAReplayedModel TestTheQuestionOnTheRemoteHarness TestTheComposeFile \
	TestTheShippedProfilesAreWhole TestAnIncidentIsRepaired TestASyncIsCitedInTheAnswer TestTheGraverIncidentGoesFirst TestASiteOfTheInstallGuide \
	TestTheTableIsWhole TestARunThatNobodyBars TestBypass TestFailureMatrix TestTierV0 TestTheCommandMakesTheReading
S8A_COMPOSE   := TestTheQuestionOnAReplayedModel TestTheQuestionOnTheRemoteHarness TestTheTracesToolOnItsStore
S8A_MODEL     := TestTheQuestionOnALocalModel
S8A_TESTS      = $(if $(filter s8a-exit-host,$@),$(S8A_HOST),$(if $(filter s8a-exit-compose,$@),$(S8A_COMPOSE),$(S8A_MODEL)))
.PHONY: s8a-exit s8a-exit-host s8a-exit-compose s8a-exit-model
s8a-exit: s8a-exit-host s8a-exit-compose
s8a-exit-host s8a-exit-compose s8a-exit-model:
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); [ ! -f $(RUNTIME_DIR)/env ] || . $(RUNTIME_DIR)/env; set +a; \
	mkdir -p "$(S8A_EXIT_LOGS)" && d=$$(mktemp -d "$(abspath $(S8A_EXIT_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	export AIOPS_EXIT_LOGS="$$d" GORACE="log_path=$$d/race" GOFLAGS='$(GOFLAGS) -race'; \
	[ $@ = s8a-exit-host ] || [ -n "$${AIOPS_ASK_STORES:-}" ] || export AIOPS_ASK_COMPOSE=1; \
	go test -count=1 -v -timeout 30m -run "^($$(echo $(S8A_TESTS) | tr ' ' '|'))$$" ./test/agentrun >"$$d/output" 2>&1 || s=1; \
	if [ $@ = s8a-exit-host ]; then \
		go test -count=1 -v -timeout 20m ./test/policy-bypass/agents ./lab/run/replay >>"$$d/output" 2>&1 || s=1; \
		MATRIX_STEP=S8a go test -count=1 -v -timeout 20m -run '^TestFailureMatrix$$' ./test/failure-matrix >>"$$d/output" 2>&1 || s=1; \
	fi; \
	cat "$$d/output"; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo '$@: a case skipped'; s=1; fi; \
	for t in $(S8A_TESTS); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "$@: $$t did not pass"; s=1; }; done; \
	if ls "$$d"/race.* >/dev/null 2>&1; then cat "$$d"/race.*; echo '$@: a race-built process reported a data race'; s=1; fi; \
	echo "$@: the logs are in $$d"; exit $$s

# `make leg-a` is leg A of the release test, the operator (docs/architecture/00-decisions.md section 7.1;
# test/acceptance): the six steps of the demo with its host leg, by a script that names roles, on the
# profiles self-host-full and dev of the release binary, with the provider map providers/default.yaml. It needs
# no container runtime: the site runs behind the pinned gateway proxy, with the pinned agent on a host that
# install.sh makes one of the fleet, and with a stand-in for each store, the cluster and the dashboard server.
# The model is a recording. No on-call provider ships (ADR-055), so step 2 is that of a site with none, and
# the page, its acknowledgement and its escalation are held by the suite of oncallProviders, which runs here
# too: on the fake, and with paging as the dispatcher, on PostgreSQL as well (ADR-055 part 2, decision 4). The
# leg is built as a release is, with no race detector, since it measures the hot path. It fails on a skip and
# on a test that leaves no PASS line, and takes some fifteen minutes, of which five are the wait for the first
# signing key.
#
# leg-a-live is started by hand and by no push: the same script on a site that is up, with a real cluster, a
# real model and people. AIOPS_ACCEPTANCE_MAP names its provider map, for which providers/live.example.yaml is
# a pattern. Each run keeps its output and the record leg-a-<where>.json in a directory of its own in
# LEG_A_LOGS.
LEG_A_LOGS ?= $(RUNTIME_DIR)/leg-a-logs
# $(call LEG_A,<bound of go test>,<tests>)
define LEG_A
	mkdir -p "$(LEG_A_LOGS)" && d=$$(mktemp -d "$(abspath $(LEG_A_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	{ AIOPS_GATEWAY_BIN="$(abspath $(RUNTIME_DIR))/gateway-proxy" AIOPS_AGENT_PACKAGE="$(abspath $(RUNTIME_DIR))/agent.deb" AIOPS_EXIT_LOGS="$$d" \
		go test -count=1 -v -timeout $(1) -run "^($$(echo $(2) | tr ' ' '|'))$$" ./test/acceptance 2>&1; echo $$? > "$$d/status"; } | tee "$$d/output"; \
	[ "$$(cat "$$d/status")" = 0 ] || s=1; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo '$@: a case skipped'; s=1; fi; \
	for t in $(2); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "$@: $$t did not pass"; s=1; }; done; \
	echo "$@: the logs are in $$d"; exit $$s
endef
.PHONY: leg-a leg-a-live
leg-a: pinned-gateway pinned-agent
	cd sdk && go test -count=1 ./def/oncallproviders/...
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	out=$$(go test -count=1 -v -run '^(TestConformance|TestPagingOnDSN)$$' ./plugins/paging ./cmd/aiopsctl/smokeboot 2>&1) || { echo "$$out"; exit 1; }; \
	for t in TestConformance TestPagingOnDSN; do echo "$$out" | grep "^--- PASS: $$t (" || { echo "$@: $$t did not pass" >&2; exit 1; }; done; \
	$(call LEG_A,40m,TestLegA TestNoScriptNamesAnUpstream TestTheDefaultMap TestThePatternOfALiveMap TestEachRuleFires)
leg-a-live:
	@[ -n "$${AIOPS_ACCEPTANCE_MAP:-}" ] || { echo '$@: AIOPS_ACCEPTANCE_MAP names no provider map of a site that is up' >&2; exit 1; }; \
	$(call LEG_A,8h,TestLegALive)

# `make acceptance` is the release test as far as a machine shows it with no live model, cluster, chat service or
# on-call engine (docs/architecture/00-decisions.md section 7.1): legs A to F, and a tool in Python installed as
# a remote plugin. What needs one of those is leg-a-live and leg-e-live, each started by hand by a maintainer, and
# a release is accepted by both parts (docs/design/s8b-report.md has each clause with its evidence).
#
#   leg-b      the connector scenario on aiops-only with the default pack, on recorded stores
#   leg-c      C1, the reference pack from the template to an enabled row, with the aiopsctl of a release alone;
#              C2, a signals contribution from the template through dist build to an incident, and the same code
#              under contrib/
#   leg-d      the index that lists the reference pack, and the refusals of the gate
#   leg-e      the case set, its lint, its runner with stand-ins and the judge of a reading; no case runs
#   leg-f      the render of each profile without each upstream bundle (F1), the default map on the profiles of
#              legs A and B (F2), and the steps that the chat bundle and the on-call provider serve, on the
#              release with the map of each and from their cassettes (F3). The harness that wraps an upstream is
#              in no release of 0.1.0 (ADR-003 decision 11), so it has no part here
#   leg-python the tool in Python passes its suite, and a site that runs installs, uses and removes it
#
# legs C and D run on the test release, which AIOPS_TEST_RELEASE names or which is built here. Each target fails on a
# skip and on a test that leaves no PASS line, and keeps its output in a directory of its own in LEG_A_LOGS.
ACCEPTANCE := leg-a leg-b leg-c leg-d leg-e leg-f leg-python
.PHONY: acceptance $(filter-out leg-a,$(ACCEPTANCE)) leg-e-live
acceptance:
	@for l in $(ACCEPTANCE); do $(MAKE) --no-print-directory $$l || exit 1; done
	@echo 'acceptance: $(ACCEPTANCE) pass. Not in it: make leg-a-live, make leg-e-live, and what docs/design/s8b-report.md lists as not run'
# $(call LEG,<bound of go test>,<packages>,<tests>)
define LEG
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	mkdir -p "$(LEG_A_LOGS)" && d=$$(mktemp -d "$(abspath $(LEG_A_LOGS))/$@.XXXXXXXX") || exit 1; s=0; \
	{ AIOPS_GATEWAY_BIN="$(abspath $(RUNTIME_DIR))/gateway-proxy" AIOPS_AGENT_PACKAGE="$(abspath $(RUNTIME_DIR))/agent.deb" AIOPS_EXIT_LOGS="$$d" \
		go test -count=1 -v -timeout $(1) -run "^($$(echo $(3) | tr ' ' '|'))$$" $(2) 2>&1; echo $$? > "$$d/status"; } | tee "$$d/output"; \
	[ "$$(cat "$$d/status")" = 0 ] || s=1; \
	if grep -q -- '--- SKIP' "$$d/output"; then echo '$@: a case skipped'; s=1; fi; \
	for t in $(3); do grep -q "^--- PASS: $$t (" "$$d/output" || { echo "$@: $$t did not pass"; s=1; }; done; \
	echo "$@: the logs are in $$d"; exit $$s
endef
leg-b:
	$(call LEG,10m,./test/acceptance,TestLegB TestTheDefaultMapOnOwnStores)
leg-c:
	go mod download $(TOOLCHAIN)
	$(MAKE) --no-print-directory contrib
	$(call LEG,60m,./test/acceptance,TestLegC1 TestLegC2)
leg-d:
	go mod download $(TOOLCHAIN)
	$(call LEG,60m,./test/acceptance,TestLegD)
leg-e:
	$(call LEG,15m,./lab/eval ./lab/eval/accept ./lab/run/live,TestTheCaseSetOfLegE TestTheLabOfTheRepositoryPassesTheLint TestLegEAcceptsASmokeBaseline TestLegERefuses TestEachCaseBreaksAndHeals TestALiveReadingOnDSN)
leg-f: pinned-gateway pinned-agent
	$(call LEG,40m,./test/acceptance ./test/independence ./cmd/aiopsctl/smokeboot ./plugins/on-call-provider-external,TestEachProfileWithoutEachUpstreamBundle TestNoProfileListsAnOptionalBundle \
		TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN TestTheDefaultMap TestTheDefaultMapOnOwnStores TestAMapOfAnOptionalProvider TestLegF3 TestChatopsSlackTurnOnDSN TestWhatTheEngineAnswers)
leg-python: python-env
	set -a; . $(PYENV); set +a; \
	$(MAKE) --no-print-directory leg-python-steps
.PHONY: leg-python-steps
leg-python-steps:
	$(call LEG,15m,./test/independence,TestThePythonToolPassesItsSuite TestAPythonToolIsARemotePluginOnDSN TestAHarnessIsSwappedLiveAndBackOnDSN)

# leg-e-live is started by hand and by no push, on the machine of the lab (lab/README.md): the reading of the 24
# cases, three times in each arm, which takes days, and then the judge. AIOPS_ACCEPTANCE_CTL names the aiopsctl of the
# release and AIOPS_ACCEPTANCE_READING a new directory for the reading, or that of one that is made.
leg-e-live:
	@[ -n "$${AIOPS_ACCEPTANCE_READING:-}" ] || { echo '$@: AIOPS_ACCEPTANCE_READING names no directory' >&2; exit 1; }
	[ -f "$$AIOPS_ACCEPTANCE_READING/results.jsonl" ] || "$${AIOPS_ACCEPTANCE_CTL:?names no aiopsctl}" eval lab/run/live "$$AIOPS_ACCEPTANCE_READING"
	AIOPS_ACCEPTANCE_READING="$$(cd "$$AIOPS_ACCEPTANCE_READING" && pwd)" go test -count=1 -v -run '^TestLegE$$' ./lab/eval/accept

# `make cosign` is the cosign job (ADR-060 decision 36; ADR-020 decisions 1, 2 and 4):
# cosign verifies an artifact and a distribution manifest that aiopsctl signs, and
# aiopsctl verifies ones that cosign signs. Cosign also verifies a release chart.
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
	out=$$(AIOPS_COSIGN=$$b/cosign go test -count=1 -v -run '^(TestCosignInterop|TestTheChartKeepsItsArchiveVersionAndSignature)$$' ./cmd/aiopsctl ./tools/release 2>&1) || s=$$?; \
	echo "$$out"; rm -rf $$b; [ $$s -eq 0 ] && echo "$$out" | grep -q -- '--- PASS: TestCosignInterop' && \
	  echo "$$out" | grep -q -- '--- PASS: TestTheChartKeepsItsArchiveVersionAndSignature'

# `make release-prepare` builds, signs and checks the artifacts of a release and publishes nothing
# (scripts/release/prepare.sh; ADR-044, the addition of 2026-12-25 on the release job): the two phases of the
# builder for aiops and aiops-contrib between which cosign signs their manifests, the register check of a release, the
# licence texts, the SBOMs and the MPL-2.0 sources, the charts, the Python SDK, the Go modules in the layout of a
# module proxy, the sums and the provenance, both signed. RELEASE_VERSION is v0.1.0, or v0.1.0-rc.1 for a candidate;
# RELEASE_IMAGES is the repository where the images will stand; RELEASE_WORK is a directory that is not there yet; and
# AIOPS_RELEASE_KEY and AIOPS_KEY_PASSWORD are the release key. AIOPS_RELEASE_UPDATE_KEY may name the file with the key
# of the update check of that version (scripts/release/update_check_key.py). `make release-rehearsal` is the same with a key that it
# makes and throws away, and its files are for nobody. The CI job is release.yml, by hand alone.
RELEASE_IMAGES ?= ghcr.io/mutex-solutions
RELEASE_WORK   ?= $(RUNTIME_DIR)/release-$(RELEASE_VERSION)
# A shell line that leaves cosign of the pin in the directory b, as make cosign builds it.
INSTALL_COSIGN = b=$$(mktemp -d); trap 'rm -rf "$$b"; make --no-print-directory test-stores-clean' EXIT INT TERM; \
	GOFLAGS= GOTOOLCHAIN=$(COSIGN_TOOLCHAIN) GOBIN=$$b go install -trimpath $(COSIGN) || exit 1
.PHONY: release-prepare release-rehearsal
release-prepare release-rehearsal: python-env chart-archives
	@make --no-print-directory test-stores || exit 1; $(INSTALL_COSIGN); \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	if [ $@ = release-rehearsal ]; then \
		export COSIGN_PASSWORD= AIOPS_KEY_PASSWORD= AIOPS_RELEASE_KEY="$$b/rehearsal.key"; \
		"$$b/cosign" generate-key-pair --output-key-prefix "$$b/rehearsal" || exit 1; fi; \
	COSIGN="$$b/cosign" scripts/release/prepare.sh "$(RELEASE_VERSION)" "$(RELEASE_IMAGES)" "$(RELEASE_WORK)"

# `make release-publish` publishes the files of a run of release-prepare, RELEASE_FILES. Only the job publish of
# release.yml runs it. CONFIRMATION in the environment has to be the words of the owner, which publish.sh compares.
.PHONY: release-publish
release-publish:
	@b=$$(mktemp -d); trap 'rm -rf "$$b"' EXIT INT TERM; \
	GOFLAGS= GOTOOLCHAIN=$(COSIGN_TOOLCHAIN) GOBIN=$$b go install -trimpath $(COSIGN) || exit 1; \
	COSIGN="$$b/cosign" scripts/release/publish.sh "$(RELEASE_VERSION)" "$(RELEASE_IMAGES)" "$(RELEASE_FILES)" "$${CONFIRMATION:-}"

# How each recipe downloads a file, with its name and its address after it. A transfer that is cut off or crawls
# goes on over another connection, and not for ever; the SHA-256 that follows it judges what came.
DOWNLOAD := $(CURDIR)/scripts/ci/download.sh

# The HTTP suite of the gateway definition on the pinned gateway proxy (register entry
# gateway-proxy): its release binary, fetched by version and by SHA-256 into $(RUNTIME_DIR),
# and checked again on each run. `make check` skips these cases, which need the binary; here
# a skip fails, and so does a count of passes other than the list of the cases. The row
# gateway-renderer then has the proxy start on its files, and reads it back.
GATEWAY_PROXY_VERSION := 1.40.2
GATEWAY_PROXY_SHA256  := 1d64506e25c1844f146162ddb2ece7010fa4e784faddb40a079021491f1f03cc
GATEWAY_PROXY_URL     := https://github.com/envoyproxy/envoy/releases/download/v$(GATEWAY_PROXY_VERSION)/envoy-$(GATEWAY_PROXY_VERSION)-linux-x86_64
.PHONY: pinned-gateway gateway-suite
pinned-gateway:
	@set -eu; p="$(abspath $(RUNTIME_DIR))/gateway-proxy"; mkdir -p "$(RUNTIME_DIR)"; \
	ok() { echo "$(GATEWAY_PROXY_SHA256)  $$p" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$p" $(GATEWAY_PROXY_URL); fi; \
	ok || { echo "the gateway proxy has another SHA-256" >&2; exit 1; }; chmod 0755 "$$p"
gateway-suite: pinned-gateway
	@set -eu; p="$(abspath $(RUNTIME_DIR))/gateway-proxy"; \
	n=$$(go test -list '^Test' ./plugins/gateway-renderer/internal/render | grep -c '^Test'); s=0; \
	out=$$(AIOPS_GATEWAY_BIN="$$p" go test -race -count=1 -v ./plugins/gateway-renderer/internal/render 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the gateway suite skipped" >&2; exit 1; fi; \
	[ "$$(echo "$$out" | grep -c '^--- PASS')" -eq "$$n" ]; \
	out=$$(AIOPS_GATEWAY_BIN="$$p" go test -race -count=1 -v -run '^TestTheRowReadsThePinnedProxyBack$$' ./plugins/gateway-renderer 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; echo "$$out" | grep -q '^--- PASS: TestTheRowReadsThePinnedProxyBack'

# The senders that the shipped signal-ingest rows read, each as it is, against the busy answer of
# its family (07-c4-plugin-sdk.md section 8.2, "Sender retry"): the alert router that the pinned
# metrics store links, the pinned dashboard server, and the posting code of two GitOps controllers,
# built from its modules in a module of its own that the product links nothing of (register entries
# alert-router-sender, grafana and gitops-senders). The archives are fetched by version and by
# SHA-256 into $(RUNTIME_DIR) and copied nowhere else. `make check` skips the cases, which need the
# programs; here a skip fails.
SENDER_ROUTER_VERSION    := 0.33.1
SENDER_ROUTER_SHA256     := 93d802cba6a8d27239d747ce117df7648d326ab67394e32247540b030e9842ba
SENDER_ROUTER_URL        := https://github.com/prometheus/alertmanager/releases/download/v$(SENDER_ROUTER_VERSION)/alertmanager-$(SENDER_ROUTER_VERSION).linux-amd64.tar.gz
SENDER_DASHBOARD_VERSION := 13.3.1
SENDER_DASHBOARD_SHA256  := 6acf8939dd2f73332cbcafc27a33973fb1115b8867e7ffa3223c6e2ecbed8531
SENDER_DASHBOARD_URL     := https://dl.grafana.com/oss/release/grafana-$(SENDER_DASHBOARD_VERSION).linux-amd64.tar.gz
# The posting code has some hundred modules, of which the module proxy broke one or two off in run after run where all
# came as streams of one connection. What came is kept, so the build begins again with the rest.
.PHONY: sender-suite connector
sender-suite:
	@set -eu; d="$(abspath $(RUNTIME_DIR))/senders"; mkdir -p "$$d"; \
	fetch() { \
		ok() { echo "$$2  $$d/$$1.tar.gz" | sha256sum --check --status; }; \
		if ! ok "$$1" "$$2" 2>/dev/null; then $(DOWNLOAD) "$$d/$$1.tar.gz" "$$3"; fi; \
		ok "$$1" "$$2" || { echo "the archive of the $$1 has another SHA-256" >&2; exit 1; }; \
		mkdir -p "$$d/$$1-$$4"; tar xzf "$$d/$$1.tar.gz" -C "$$d/$$1-$$4" --strip-components=1; }; \
	fetch router $(SENDER_ROUTER_SHA256) $(SENDER_ROUTER_URL) $(SENDER_ROUTER_VERSION); \
	fetch dashboard $(SENDER_DASHBOARD_SHA256) $(SENDER_DASHBOARD_URL) $(SENDER_DASHBOARD_VERSION); \
	for i in 1 2 3 4; do GODEBUG=http2client=0 go -C test/senders/testdata/gitops build -trimpath -o "$$d/gitops" . && break; [ $$i -lt 4 ]; sleep 10; done; \
	n=$$(go test -list '^Test' ./test/senders | grep -c '^Test'); s=0; \
	out=$$(AIOPS_SENDER_ROUTER="$$d/router-$(SENDER_ROUTER_VERSION)/alertmanager" AIOPS_SENDER_DASHBOARD="$$d/dashboard-$(SENDER_DASHBOARD_VERSION)" \
		AIOPS_SENDER_GITOPS="$$d/gitops" go test -race -count=1 -v -timeout 15m ./test/senders 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the senders skipped" >&2; exit 1; fi; \
	[ "$$(echo "$$out" | grep -c '^--- PASS')" -eq "$$n" ]

# The dashboards of the release and the row annotator on the pinned dashboard server
# (ADR-053 decision 47): it loads the provisioning files as the compose file and the chart hand them over,
# answers each query on the kernel from PostgreSQL, and passes the suite of annotations. The archive
# is that of sender-suite. `make check` skips these cases, which need the server; here a skip fails.
.PHONY: dashboard-suite
dashboard-suite:
	@set -eu; d="$(abspath $(RUNTIME_DIR))/senders"; mkdir -p "$$d/dashboard-$(SENDER_DASHBOARD_VERSION)"; f="$$d/dashboard.tar.gz"; \
	ok() { echo "$(SENDER_DASHBOARD_SHA256)  $$f" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$f" $(SENDER_DASHBOARD_URL); fi; \
	ok || { echo "the archive of the dashboard server has another SHA-256" >&2; exit 1; }; \
	tar xzf "$$f" -C "$$d/dashboard-$(SENDER_DASHBOARD_VERSION)" --strip-components=1; \
	n=$$(go test -list '^Test' ./test/dashboards | grep -c '^Test'); s=0; \
	out=$$(AIOPS_DASHBOARD_SERVER="$$d/dashboard-$(SENDER_DASHBOARD_VERSION)" go test -race -count=1 -v -timeout 15m ./test/dashboards 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the dashboards skipped" >&2; exit 1; fi; \
	[ "$$(echo "$$out" | grep -c '^--- PASS')" -eq "$$n" ]

# The connector scenario on the release: the default pack on recorded stores, and the reference pack of
# examples/, which goes through plugin check, pack, sign, push, install and enable (00-decisions.md section
# 6.2), and each data pack of contrib/, checked, packed, signed and verified as a release does it. It
# needs PostgreSQL alone, at AIOPS_TEST_DSN. make infra-suites runs the same cases.
connector:
	@[ -n "$${AIOPS_TEST_DSN:-}" ] || { echo "make connector needs AIOPS_TEST_DSN, a PostgreSQL server" >&2; exit 1; }
	go test -count=1 -v ./test/connector

# The whole input space of the features document on the pinned agent
# (04-c3-agent-fleet-gateway.md section 8; ADR-061 decision 90): aiopsctl agent check composes
# each of its 192 points, no document and each form of the fields, and has the agent validate
# them; an output of a template that it did not read fails the case. The agent is that of the
# package that a host installs (register entry agent), fetched by version and by SHA-256 into
# $(RUNTIME_DIR), checked again on each run and copied nowhere else. `make check` skips the case,
# which needs the binary; here a skip fails. The case logs its time, and fails past the ten
# minutes of 04 A7. The same agent then runs, unmodified, and polls fleet-agentapi on the edge
# listener of http-server and on the fleet over PostgreSQL (the cases TestThePinnedAgent*;
# ADR-068 decision 34).
AGENT_VERSION := 1.21.3
AGENT_SHA256  := dbbd705de8ab37dec0cbd6361a3fc7e754d6b2854b57ce672a83e6366199ba73
AGENT_URL     := https://github.com/grafana/alloy/releases/download/v$(AGENT_VERSION)/alloy-$(AGENT_VERSION)-1.amd64.deb
.PHONY: pinned-agent
pinned-agent:
	@set -eu; p="$(abspath $(RUNTIME_DIR))/agent.deb"; b="$(abspath $(RUNTIME_DIR))/agent"; mkdir -p "$(RUNTIME_DIR)"; \
	ok() { echo "$(AGENT_SHA256)  $$p" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$p" $(AGENT_URL); fi; \
	ok || { echo "the package of the agent has another SHA-256" >&2; exit 1; }; \
	dpkg-deb --fsys-tarfile "$$p" | tar -xO ./usr/bin/alloy > "$$b"; chmod 0755 "$$b"

.PHONY: collector-validate
collector-validate: pinned-agent
	@set -eu; b="$(abspath $(RUNTIME_DIR))/agent"; s=0; \
	t='^(TestWholeInputSpaceValidates$$|TestThePinnedAgent)'; n=$$(go test -list "$$t" ./test/agent | grep -c '^Test'); \
	out=$$(AIOPS_AGENT_BIN="$$b" go test -count=1 -v -timeout 20m -run "$$t" ./test/agent 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the pinned agent skipped" >&2; exit 1; fi; \
	[ "$$(echo "$$out" | grep -c '^--- PASS')" -eq "$$n" ] && [ "$$n" -ge 6 ]

# The calls of that agent against the conformance oracle of 00-decisions.md section 2.1 row 6
# (register entry fleet-oracle; ADR-068 decision 34): the release of a community server of the
# same protocol, fetched by version and by SHA-256 into $(RUNTIME_DIR), checked again on each run
# and copied nowhere else. The agent runs against the row and against the oracle, which has a
# database of its own on the PostgreSQL of the test, and the messages that it sent go to both.
# `make check` skips the case, which needs the two binaries; here a skip fails.
ORACLE_VERSION := 0.21.1
ORACLE_SHA256  := d3ab1d68e74e20e6ff8c57ef84e6c0dbd277dd87ef13e4468439a8788e81e1f9
ORACLE_URL     := https://github.com/procoduck/shepherd/releases/download/v$(ORACLE_VERSION)/shepherd_$(ORACLE_VERSION)_linux_amd64.tar.gz
.PHONY: fleet-oracle
fleet-oracle: pinned-agent
	@set -eu; d="$(abspath $(RUNTIME_DIR))"; p="$$d/fleet-oracle.tar.gz"; \
	ok() { echo "$(ORACLE_SHA256)  $$p" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$p" $(ORACLE_URL); fi; \
	ok || { echo "the archive of the oracle has another SHA-256" >&2; exit 1; }; \
	tar -xzOf "$$p" shepherd > "$$d/fleet-oracle"; chmod 0755 "$$d/fleet-oracle"; s=0; \
	out=$$(AIOPS_AGENT_BIN="$$d/agent" AIOPS_ORACLE_BIN="$$d/fleet-oracle" go test -count=1 -v -timeout 10m -run '^TestTheOracle$$' ./test/agent 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; echo "$$out" | grep -q '^--- PASS: TestTheOracle'

# The alert rules of aiops-stack against ADR-026 (decision 8): tools/rulelint, with the rule
# checker of the pinned Prometheus (register entry rule-checker), fetched by version and by
# SHA-256 into $(RUNTIME_DIR) and checked again on each run, which parses each expression and
# runs the cases. `make check` runs the lint without the checker; here a skip fails. The ids of
# the commit before stay in the list: its first parent, which for a pull request is the branch
# that it merges into. So CI needs a checkout with that commit.
RULE_CHECKER_VERSION := 3.16.0
RULE_CHECKER_SHA256  := 68727009472a2c02e1ff7f062fd5b3e637285bffc8fc2d340c76fb449d6e0f34
RULE_CHECKER_URL     := https://github.com/prometheus/prometheus/releases/download/v$(RULE_CHECKER_VERSION)/prometheus-$(RULE_CHECKER_VERSION).linux-amd64.tar.gz
.PHONY: rule-lint
rule-lint:
	@set -eu; p="$(abspath $(RUNTIME_DIR))/prometheus.tar.gz"; b="$(abspath $(RUNTIME_DIR))/promtool"; w="$(abspath $(RUNTIME_DIR))/ids.was"; \
	mkdir -p "$(RUNTIME_DIR)"; ok() { echo "$(RULE_CHECKER_SHA256)  $$p" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$p" $(RULE_CHECKER_URL); fi; \
	ok || { echo "the archive of the rule checker has another SHA-256" >&2; exit 1; }; \
	tar -xzOf "$$p" prometheus-$(RULE_CHECKER_VERSION).linux-amd64/promtool > "$$b"; chmod 0755 "$$b"; : > "$$w"; \
	if git rev-parse -q --verify HEAD^1 >/dev/null 2>&1; then \
		if git cat-file -e HEAD^1:tools/rulelint/ids.txt 2>/dev/null; then git show HEAD^1:tools/rulelint/ids.txt > "$$w"; fi; \
	elif [ -n "$${CI:-}" ]; then echo "the checkout lacks the commit before" >&2; exit 1; fi; \
	go run ./tools/rulelint -promtool "$$b" -was "$$w" .; s=0; \
	out=$$(AIOPS_PROMTOOL="$$b" go test -count=1 -v ./tools/rulelint 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the rule checker skipped" >&2; exit 1; fi

# The two charts (08-profiles-roadmap-adrs.md sections 4.1 and 5.1 L5, L6 and L15; ADR-005): the
# pinned Helm (register entry helm) and the archives of the charts that they package (entries
# cluster-collection-chart and community-charts), each fetched by version and by SHA-256 into
# $(RUNTIME_DIR), checked again on each run and copied nowhere else. The cases lint and render the
# charts, hold every image to a digest of the register and every nested chart to a line of source,
# and have the pinned agent validate the configuration of each collector over the feature space of
# clusters. `make check` skips these cases, which need the programs; here a skip fails.
HELM_VERSION := 4.3.3
HELM_SHA256  := 6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656
CHART_ARCHIVES := k8s-monitoring-4.6.0 loki-21.2.0 tempo-3.2.1 grafana-14.4.1
CHART_URL_k8s-monitoring-4.6.0 := https://github.com/grafana/helm-charts/releases/download/k8s-monitoring-4.6.0/k8s-monitoring-4.6.0.tgz
CHART_SHA_k8s-monitoring-4.6.0 := 082ecdcea60924b879e7ef7cc0f8ef3bc4128954da72688fe72075c7acdde0d2
CHART_URL_loki-21.2.0          := https://github.com/grafana-community/helm-charts/releases/download/loki-21.2.0/loki-21.2.0.tgz
CHART_SHA_loki-21.2.0          := d61d6fab49f33e5edad7a04f655649d36b25626e46e1ffc5dc1b385a07f4851f
CHART_URL_tempo-3.2.1          := https://github.com/grafana-community/helm-charts/releases/download/tempo-3.2.1/tempo-3.2.1.tgz
CHART_SHA_tempo-3.2.1          := 3389c896bd3c8f2a54f054ac00eb1881c34eff2b8e53053e3ad42c9f394925c3
CHART_URL_grafana-14.4.1       := https://github.com/grafana-community/helm-charts/releases/download/grafana-14.4.1/grafana-14.4.1.tgz
CHART_SHA_grafana-14.4.1       := 08fcc1f997fa8545c7e6132242c57fba902d103c9d5ebbe42063beafa00ed3df
CHARTS_DIR ?= $(RUNTIME_DIR)/charts
.PHONY: chart-archives
chart-archives:
	@set -eu; mkdir -p "$(CHARTS_DIR)"; \
	fetch() { \
		if printf '%s  %s\n' "$$2" "$$1" | sha256sum --check --status 2>/dev/null; then return; fi; \
		$(DOWNLOAD) "$$1" "$$3"; printf '%s  %s\n' "$$2" "$$1" | sha256sum --check; \
	}; \
	fetch "$(CHARTS_DIR)/helm.tar.gz" $(HELM_SHA256) https://get.helm.sh/helm-v$(HELM_VERSION)-linux-amd64.tar.gz; \
	tar -xzf "$(CHARTS_DIR)/helm.tar.gz" -C "$(CHARTS_DIR)" --strip-components=1 linux-amd64/helm; \
	$(foreach a,$(CHART_ARCHIVES),fetch "$(CHARTS_DIR)/$(a).tgz" $(CHART_SHA_$(a)) $(CHART_URL_$(a));)

# CHART_CASES selects the cases of make charts, and make chart-cases prints it: every test of
# test/deploy and of each other file below test/ that renders a chart. So no list has to follow a name.
CHART_FILES = $(sort $(wildcard test/deploy/*_test.go) $(shell grep -l '/test/internal/charts"' test/*/*_test.go))
CHART_CASES = ^($(shell sed -n 's/^func \(Test[A-Za-z0-9_]*\)(t \*testing\.T) {.*/\1/p' $(CHART_FILES) | paste -sd'|'))$$
.PHONY: chart-cases
chart-cases:
	@echo '$(CHART_CASES)'

.PHONY: charts
charts: chart-archives pinned-agent
	@set -eu; b="$(abspath $(RUNTIME_DIR))/agent"; s=0; \
	t='$(CHART_CASES)'; d='$(sort $(dir $(addprefix ./,$(CHART_FILES))))'; \
	n=$$(go test -list "$$t" $$d | grep -c '^Test'); \
	out=$$(AIOPS_HELM_BIN="$(abspath $(CHARTS_DIR))/helm" AIOPS_CHART_ARCHIVES="$(abspath $(CHARTS_DIR))" AIOPS_AGENT_BIN="$$b" \
		go test -count=1 -v -timeout 30m -run "$$t" $$d 2>&1) || s=$$?; \
	echo "$$out"; [ $$s -eq 0 ]; \
	if echo "$$out" | grep -q -- '--- SKIP'; then echo "a case of the charts skipped" >&2; exit 1; fi; \
	[ "$$(echo "$$out" | grep -c '^--- PASS')" -eq "$$n" ] && [ "$$n" -ge 20 ]

# `make charts-package` writes the two archives of a release into CHARTS_OUT, with what each
# packages and with the images of the release, each a reference by digest (ADR-005 decision 5).
CHARTS_OUT ?= $(CHARTS_DIR)/out
.PHONY: charts-package
charts-package: chart-archives
	@deploy/helm/package.sh "$(CHARTS_DIR)" "$(CHARTS_OUT)" "$(AIOPS_IMAGE)" "$(AIOPSCTL_IMAGE)"

# `make charts-install` installs both charts on a cluster of the pinned kind and node image (register
# entry kind), with the images of a release that the case of `make builder-image` builds from this
# tree, and removes the cluster (ADR-005, "What the chart run confirms"). It needs the pinned
# container runtime; `make check` does not run it.
KIND_VERSION := v0.33.0
KIND_SHA256  := aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d
.PHONY: charts-install charts-install-inputs charts-install-release
charts-install: charts-install-inputs charts-install-release
	@r="$(abspath $(RUNTIME_DIR))/release"; \
	deploy/helm/install-check.sh "$(abspath $(RUNTIME_DIR))" "$$r/image" "$$r/aiopsctl/bootstrap.sql"

# The downloads write beside the release, so they can run while it builds.
charts-install-inputs: chart-archives
	@set -eu; p="$(abspath $(RUNTIME_DIR))/kind"; mkdir -p "$(RUNTIME_DIR)"; \
	ok() { echo "$(KIND_SHA256)  $$p" | sha256sum --check --status; }; \
	if ! ok 2>/dev/null; then $(DOWNLOAD) "$$p" https://github.com/kubernetes-sigs/kind/releases/download/$(KIND_VERSION)/kind-linux-amd64; fi; \
	ok || { echo "kind has another SHA-256" >&2; exit 1; }; chmod 0755 "$$p"

charts-install-release:
	@mkdir -p "$(RUNTIME_DIR)"
	@rm -rf "$(abspath $(RUNTIME_DIR))/release"
	@AIOPS_RELEASE_OUT="$(abspath $(RUNTIME_DIR))/release" $(MAKE) --no-print-directory builder-image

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
REMOTE_PKGS     := ./cmd/aiopsctl ./internal/container ./test/remote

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
		$(DOWNLOAD) "$$stage/download" "$$3"; \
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
	echo '$(or $(AIOPS_DAEMON_JSON),{})' > $(RUNTIME_DIR)/daemon.json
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
	go mod download $(TOOLCHAIN) || exit 1; \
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

# What the two targets of the machine share, each a fragment of a recipe whose shell has the
# directory of the machine in m and its status in s, behind the target machine-image: SAVE_STORES
# writes the images of the two stores into the share, MACHINE writes the seed and the disk, and
# $(call BOOT_MACHINE,<bound>) boots the machine, which runs job.sh of the share and powers off.
define SAVE_STORES
ids=$$(for i in $(STORE_IMAGES); do docker image inspect -f '{{.Id}}' $$i 2>/dev/null && continue; \
	for p in 0.5 1 2 4 0; do e=$$(docker pull -q $$i 2>&1) && break; echo "$$e" >&2; \
		[ $$p != 0 ] && echo "$$e" | grep -qiE '$(TRANSIENT)' || exit 1; sleep $$p; done; \
	docker image inspect -f '{{.Id}}' $$i || exit 1; done) && \
docker save -o $$m/share/stores.tar $$ids && chmod a+r $$m/share/stores.tar
endef
define MACHINE
printf 'instance-id: aiops-systemd-units\nlocal-hostname: aiops-machine\n' > $$m/seed/meta-data && \
printf '%s\n' '#cloud-config' 'runcmd:' "  - [sh, -c, 'mkdir -p /mnt/share && mount -t 9p -o trans=virtio,version=9p2000.L share /mnt/share; sh /mnt/share/job.sh; sync; poweroff']" > $$m/seed/user-data && \
qemu-img create -q -f qcow2 -F qcow2 -b $(abspath $(FEDORA_DIR))/$(FEDORA_IMAGE) $$m/disk.qcow2 20G
endef
define BOOT_MACHINE
if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then a='-machine q35,accel=kvm -cpu host'; else a='-machine q35,accel=tcg -cpu max'; fi; \
echo "$@: $$a; $$(qemu-system-x86_64 --version | head -n 1)"; \
timeout $(1) qemu-system-x86_64 $$a -smp 4 -m 6144 -display none -monitor none -serial file:$$m/console.log \
	-drive if=virtio,file=$$m/disk.qcow2 \
	-drive if=virtio,format=raw,readonly=on,file.driver=vvfat,file.dir=$$m/seed,file.label=CIDATA \
	-virtfs local,path=$$m/share,mount_tag=share,security_model=none \
	-virtfs local,path=$(CURDIR),mount_tag=repo,security_model=none,readonly=on \
	-smbios type=1,serial=ds=nocloud -netdev user,id=n0,restrict=on -device virtio-net-pci,netdev=n0,romfile= || s=1
endef

# The job of the machine, which cloud-init runs as root from the seed: the pinned Docker
# with its plugins, polkit, the site user with lingering, the rules of G3-D30 (polkit
# for the start, stop and restart of remote-plugin-*.service; sudo for exactly the
# install of a unit file, daemon-reload, enable --now and enable-linger, whose arguments
# sudo matches as one regular expression each, so that no word spans words), a line of the
# registries configuration that lets the site user's Podman pull from the registry of
# a case on the loopback address, and the pinned engine as a service of the machine,
# with the packet filter that the image has (nftables). Then, as the site user, the
# cases TestSystemdUnits* and their list, with the systemd version in the log (ADR-054
# decision 53), and the journal, whole and what it says of the units, all into the share.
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
as podman load -i $$s/stores.tar
docker load -i $$s/stores.tar
install -d -o site -m 0700 $$home/race
as $$s/aiopsctl.test -test.list '^TestSystemdUnits' > $$s/list.txt
as $$s/aiopsctl.test -test.v -test.count=1 -test.timeout=60m -test.run '^TestSystemdUnits' > $$s/test.log 2>&1
echo $$? > $$s/test.exit
cd $(CURDIR)/test/remote
as env AIOPS_REMOTE_RUNTIME=podman $$s/remote.test -test.v -test.count=1 -test.timeout=30m -test.run '^TestRemoteEgress$$' > $$s/egress.log 2>&1
echo $$? > $$s/egress.exit
mkdir -p $$s/race && cp $$home/race/report.* $$s/race/
journalctl -b --no-pager > $$s/journal.txt
grep -E 'remote-plugin-|avc: +denied .*:container_t:' $$s/journal.txt > $$s/units.txt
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
# release, which the target takes from the file that AIOPS_TEST_RELEASE names, and builds on
# the host with the pinned toolchain module of the module cache where it names none, and whose aiopsctl, which embeds the binary that drives a remote process, runs
# plugin verify of the example on Podman in the machine (G3-D25); the images of the two
# stores, which the Podman of the site user and Docker load, since the kernels of the cases
# boot aiops-base on them and the machine reaches no registry (ADR-064 decision 36); and
# carries out the report and the journal;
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
# number of cases that -test.list lists. After them the machine runs TestRemoteEgress of
# test/remote on the rootless Podman of the site user, the case that remote-runtime runs on
# Docker (ADR-047, the addition proposed on 2026-12-23). It needs no sudo on the host: the rule that gives /dev/kvm to
# the user and the install of QEMU are steps of the job (decided under the owner's
# delegation of 2026-12-05, S2b report §4). The steps on the host, the pack of the
# example, whose image buildx builds, and the test release, run on the client and the
# engine that $(RUNTIME_DIR)/env names where make container-runtime wrote it, as the job
# of CI does before this target, and on the default engine otherwise, as remote-runtime
# does; the toolchain module that the test release builds with is downloaded first, and so is
# every module of the build list, which the copy for the machine is made of: a target that is
# given its release builds nothing that would have fetched them all.
STORE_IMAGES = $(shell sed -n 's/^\t\(Postgres\|ObjectStore\)Image *= "\(.*\)"$$/\2/p' internal/container/store.go)
# What a pull is tried again for, five times in all: Transient of internal/container/pull.go.
TRANSIENT = too ?many ?requests|pull rate limit|connection re(fused|set by peer)|i/o timeout|TLS handshake timeout|unexpected EOF|no such host|name resolution|network is unreachable|no route to host|Client\.Timeout exceeded
# Each download lands under a temporary name, and only one whose SHA-256 is the pinned one is
# renamed into place, so that a download cut off leaves no file that a later run takes as fetched.
.PHONY: machine-image systemd-units
machine-image:
	mkdir -p $(FEDORA_DIR)
	[ -f $(FEDORA_DIR)/$(FEDORA_IMAGE) ] || { $(DOWNLOAD) $(FEDORA_DIR)/$(FEDORA_IMAGE).part $(FEDORA_URL)/Cloud/x86_64/images/$(FEDORA_IMAGE) && \
		echo '$(FEDORA_SHA256)  $(FEDORA_DIR)/$(FEDORA_IMAGE).part' | sha256sum -c - && mv $(FEDORA_DIR)/$(FEDORA_IMAGE).part $(FEDORA_DIR)/$(FEDORA_IMAGE); }
	echo '$(FEDORA_SHA256)  $(FEDORA_DIR)/$(FEDORA_IMAGE)' | sha256sum -c -
systemd-units:
	$(MAKE) --no-print-directory runtime-files machine-image
	go mod download $(TOOLCHAIN)
	go mod download
	for p in $(POLKIT_RPMS); do f=$(RUNTIME_DIR)/$${p%%:*}; \
		[ -f $$f ] || { $(DOWNLOAD) $$f.part $(FEDORA_URL)/Everything/x86_64/os/Packages/p/$${p%%:*} && echo "$${p##*:}  $$f.part" | sha256sum -c - && mv $$f.part $$f; } || exit 1; \
		echo "$${p##*:}  $$f" | sha256sum -c - || exit 1; done
	if [ -f $(RUNTIME_DIR)/env ]; then set -a; . $(RUNTIME_DIR)/env; set +a; fi; \
	if [ -f $(TEST_STORES_ENV) ]; then set -a; . $(TEST_STORES_ENV); set +a; fi; \
	m=$(MACHINE_DIR); s=0; rm -rf $$m; mkdir -p $$m/seed $$m/share/docker $$m/share/rpms && \
	cp $(RUNTIME_DIR)/bin/* $$m/share/docker/ && cp $(PLUGINS_DIR)/docker-buildx $(PLUGINS_DIR)/docker-compose $$m/share/ && \
	for p in $(POLKIT_RPMS); do cp $(RUNTIME_DIR)/$${p%%:*} $$m/share/rpms/ || exit 1; done && \
	go test -race -c -o $$m/share/aiopsctl.test ./cmd/aiopsctl && go test -race -c -o $$m/share/remote.test ./test/remote && CGO_ENABLED=0 go build -o $$m/share/aiopsctl ./cmd/aiopsctl && \
	cp -RL $$(go env GOROOT) $$m/share/go && chmod -R u+w $$m/share/go && \
	mkdir -p $$m/share/case && AIOPS_CASE_PACK=$$m/share/case go test -count=1 -run '^TestPackTheRemoteExample$$' ./cmd/aiopsctl && \
	mkdir -p $$m/share/release && AIOPS_CASE_RELEASE=$$m/share/release go test -count=1 -timeout 40m -run '^TestBuildTheTestRelease$$' ./cmd/aiopsctl && chmod -R a+rX $$m/share/release && \
	$(SAVE_STORES) && \
	src=$$(go env GOMODCACHE) && GOMODCACHE=$$m/share/mod GOPROXY=file://$$src/cache/download GOSUMDB=off GOFLAGS=-modcacherw go mod download && chmod -R a+rX $$m/share/mod && \
	printf '%s\n' "$$MACHINE_JOB" > $$m/share/job.sh && \
	$(MACHINE) || { echo '$@: a step before the machine failed'; rm -rf $$m; exit 1; }; \
	$(call BOOT_MACHINE,80m); \
	cat $$m/share/job.log $$m/share/test.log $$m/share/egress.log 2>/dev/null; \
	if [ "$$(cat $$m/share/egress.exit 2>/dev/null)" != 0 ] || ! grep -q -- '^--- PASS: TestRemoteEgress' $$m/share/egress.log; then echo 'systemd-units: the network allow-list did not pass on Podman'; s=1; fi; \
	want=$$(grep -c '^TestSystemdUnits' $$m/share/list.txt 2>/dev/null); got=$$(grep -c -- '^--- PASS: TestSystemdUnits' $$m/share/test.log 2>/dev/null); \
	if [ "$$(cat $$m/share/test.exit 2>/dev/null)" != 0 ]; then echo 'systemd-units: the cases did not pass in the machine'; s=1; fi; \
	if grep -q -- '--- SKIP' $$m/share/test.log 2>/dev/null; then echo 'systemd-units: a case skipped'; s=1; fi; \
	if [ "$${want:-0}" -eq 0 ] || [ "$${got:-0}" -ne "$$want" ]; then echo "systemd-units: $$got cases passed of the $$want that -test.list lists"; s=1; fi; \
	if ls $$m/share/race/report.* >/dev/null 2>&1; then cat $$m/share/race/report.*; echo 'systemd-units: the race-built test binary reported a data race'; s=1; fi; \
	if [ $$s -ne 0 ]; then cat $$m/share/units.txt 2>/dev/null; tail -n 200 $$m/share/journal.txt $$m/console.log 2>/dev/null; fi; \
	rm -rf $$m; exit $$s

# `make plugin-check` is standing rule 2 (ADR-060 decisions 32 and 36; ADR-020 decision
# 13; ADR-061 decision 23), which `make check` runs last and the job `plugin-check` of CI
# runs: a Go test builds aiopsctl, makes a throwaway $AIOPS_HOME trust the manifest it
# embeds through a key made in the test, and runs plugin check on every plugin under
# plugins/ and examples/; a T3 boot runs a row of each, in the test binary or in the cli
# profile of that aiopsctl; a third case has plugin check lint the migrations of a plugin
# that leaves its schema (ADR-064 decision 27). Where AIOPS_TEST_DSN names no server the
# plugins that need PostgreSQL run on the embedded engine of sqlfake (decision 55); the
# object store of AIOPS_TEST_S3 has to be there. -short skips the cases, so this target
# fails, and does not skip, when they do not run. make check needs no container runtime: on a host with
# none, step 7 of plugin check of remote code is not run, which the case prints and
# passes, unless AIOPS_PLUGIN_CHECK_RUNTIME is "required", the switch of ADR-061
# decision 62 that the job plugin-check of CI sets, with the pinned runtime, so that a step
# that did not run fails it. From T4 the plugins it checks include the remote Python
# stamper, examples/stamper-remote, and from S5 the notifier examples/notifier-remote-python,
# which step 4 starts on the pinned interpreter and whose step 7 packs its image from the base
# image by digest and the wheels that this target fills before the case runs (ADR-063 decisions 19 and 31; ADR-044 decision 37,
# Q18: the Python examples need the interpreter on the machine that runs the target). The
# target therefore needs python-env and runs under its environment (G4-D3, G4-D24, G4-D25).
.PHONY: plugin-check
plugin-check: python-env
	set -a; . $(PYENV); set +a; \
	for d in stamper-remote notifier-remote-python; do \
		rm -rf examples/$$d/wheels; mkdir -p examples/$$d/wheels; \
		cp $(WHEELHOUSE)/grpcio-*.whl $(WHEELHOUSE)/protobuf-*.whl \
			$(WHEELHOUSE)/opentelemetry_proto-*.whl $(WHEELHOUSE)/typing_extensions-*.whl \
			$(PYLOCAL)/wheelhouse/aiops_sdk-*.whl examples/$$d/wheels/ || exit 1; done; \
	out=$$(go test -count=1 -v -timeout 60m -run '^(TestPluginCheckOnEveryPlugin|TestPluginCheckFlagsForeignSchemaAndPolicy|TestBootOfEachPluginsRow)$$' ./cmd/aiopsctl 2>&1); s=$$?; \
	echo "$$out"; [ $$s -eq 0 ] && ! echo "$$out" | grep -q -- '--- SKIP' && \
		[ $$(echo "$$out" | grep -c -- '^--- PASS: Test') -eq 3 ]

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
	$(DOWNLOAD) $(PYDIR)/$(PY_ARCHIVE) '$(PY_URL)'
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
		$(DOWNLOAD) $(PYDIR)/sdist/$(GRPCIO_SDIST) '$(GRPCIO_SDIST_URL)' || exit 1; fi; \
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
	$(KC) lines python 4200 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests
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
# AIOPS_TEST_POSTGRES selects 16 (the default) or 18 for the database it starts.
# With no runtime it reports no DSN, and the steps that need PostgreSQL run on the embedded
# engine of sqlfake; for the object store, which has none, it fails and names the variable.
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

# `make infra-suites` runs the store-backed suites of S3 (ADR-064 decision 55), the cases
# of scripts/ci/infra-suites.sh, and `make infra-suites-1` to `-4` a part of them each: the
# job infra-suites runs the parts, one in each job of its matrix, since the whole takes
# over ten minutes. Each target starts the stores for itself, sources stores.env, and
# removes what it started on exit, so none needs another. AIOPS_TEST_DATABASE=memory keeps the
# database that test-stores starts in memory, as in CI (tools/teststores). It fails, and does not skip,
# when the DSN or the S3 endpoint is unset or a required case does not pass. One checkout
# has one set of stores: parts that run in it at the same time take a RUNTIME_DIR each, or
# both stores as given. The T3 boot includes the remote Python example, even on a fresh CI
# runner.
INFRA_SUITES := infra-suites-1 infra-suites-2 infra-suites-3 infra-suites-4
.PHONY: infra-suites $(INFRA_SUITES)
infra-suites $(INFRA_SUITES): python-env
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; . $(PYENV) || exit 1; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	scripts/ci/infra-suites.sh $@

# `make postgres-18` runs the selected compatibility cases without -race; the 16 jobs run with it.
.PHONY: postgres-18
postgres-18:
	@export AIOPS_TEST_POSTGRES=18; \
	make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; . "$(TEST_STORES_ENV)" || exit 1; set +a; \
	scripts/ci/infra-suites.sh $@

# `make s3-restart-full` is the full run of the restart case (ADR-064 decision 40): 30 cycles
# of a minute for each infrastructure provider of S3 in turn, about 6.5 hours, or for one,
# PROVIDER=<id>. The evidence is this target by hand on the dedicated host, with GOMAXPROCS=8;
# restart-full.yml rehearses it on hosted runners. It writes one report for each provider and
# invocation.json into S3_RESTART_RESULTS, and overwrites none: a run that is there may be
# evidence. A provider that fails stops no other. TestCIMatrixIsTheProviderList holds the
# list to the rows of the profile.
S3_PROVIDERS := sql-postgres sql-platform durable kv-postgres jobs-queue events-outbox secrets kek-local-file limiter blob-s3 http-server telemetry tenant-handle
S3_RESTART_RESULTS ?= test/spike/s3/results/restart
.PHONY: s3-restart-full
s3-restart-full:
	@make --no-print-directory test-stores || exit 1; \
	trap 'make --no-print-directory test-stores-clean' EXIT INT TERM; \
	set -a; [ ! -f $(TEST_STORES_ENV) ] || . $(TEST_STORES_ENV); set +a; \
	mkdir -p "$(S3_RESTART_RESULTS)" || exit 1; s=0; \
	for p in $(or $(PROVIDER),$(S3_PROVIDERS)); do \
		AIOPS_RESTART_HOST=binary AIOPS_RESTART_PROVIDER=$$p AIOPS_RESTART_CYCLES=30 \
			AIOPS_RESTART_REPORT="$(abspath $(S3_RESTART_RESULTS))/$$p.jsonl" \
			go test -count=1 -timeout 60m -v -run '^TestRestart$$' ./test/infra || s=1; \
	done; exit $$s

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
	@# a bound of its own, and beside no other package of the root module.
	go test -race -short -count=1 -timeout 30m $$(go list ./... | grep -v '/plugins/operations/internal/operations$$')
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
	@# which it links, builds, the Unix socket form only on unix. The package is named, since a
	@# pattern alone matches no package that the constraints exclude, and the build then
	@# passes.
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
	$(KC) modfile sdk/remote $(MOD)/sdk $(MOD)/sdk/kernel $(MOD)/sdk/remotehost $(MOD)/sdk/testkit google.golang.org/protobuf google.golang.org/grpc golang.org/x/net golang.org/x/sys golang.org/x/text google.golang.org/genproto/googleapis/rpc go.opentelemetry.io/proto/otlp
	$(KC) modfile sdk/remotehost $(MOD)/sdk $(MOD)/sdk/kernel $(MOD)/sdk/remote google.golang.org/protobuf google.golang.org/grpc golang.org/x/net golang.org/x/sys golang.org/x/text google.golang.org/genproto/googleapis/rpc go.opentelemetry.io/proto/otlp
	@# ADR-063 decision 36: the caps that S2b grows or adds were settled at the S2b exit
	@# on 2026-12-15, each the measured count plus ten per cent, rounded up to the next
	@# hundred (at least 100), here, in ci.yml and in the ADR together; every other package
	@# keeps the cap fixed at the S2a exit. No provisional cap remains. A generated file
	@# counts against no cap and is listed apart (decision 53), where its line names it with
	@# generated=<pattern> as a file that a parity check writes again, as the lines of the
	@# module sdk/remote do.
	@# ADR-060 decision 35: the caps fixed at the S2a exit, each the count measured on the
	@# commit that closes S2a plus ten per cent, rounded up to the next hundred.
	$(KC) lines sdk/plugin 1800
	$(KC) lines internal/plugingen 1400
	@# cmd/aiopsctl and its launcher, internal/aiopsctl, which the aiopsctl that dist build
	@# writes runs too, share one budget (ADR-060 decision 35, second note of 2026-11-25).
	$(KC) lines cmd/aiopsctl/smokeboot 400 intrees
	$(KC) lines cmd/aiopsctl/smokeboot/intrees 100
	$(KC) lines cmd/aiopsctl/connector 1900
	$(KC) lines cmd/aiopsctl:internal/aiopsctl 300 smokeboot connector
	$(KC) lines internal/builder 5500
	@# ADR-061: the operations library, plugins/operations: the row package, internal/
	@# skipped, and its internal package, with the client of the plugin manager
	@# (ADR-067 decision 10), each. The exit cap follows ADR-063 decision 36. The internal
	@# package had 7,600 lines while provisional (6,200 until 2026-12-07).
	$(KC) lines plugins/operations 200 internal
	$(KC) lines plugins/operations/internal/operations 9500
	$(KC) lines plugins/operations/internal/index 900
	$(KC) lines plugins/operations/internal/layers 250
	$(KC) lines plugins/operations/internal/profile 250
	$(KC) lines plugins/operations/internal/repos 500
	$(KC) lines plugins/operations/internal/review 800
	$(KC) lines plugins/operations/internal/seed 200
	$(KC) lines plugins/operations/internal/settings 1800
	$(KC) lines plugins/operations/internal/signing 300
	$(KC) lines plugins/operations/internal/site 400
	$(KC) lines plugins/operations/internal/submit 600
	$(KC) lines plugins/operations/internal/trust 500
	$(KC) lines plugins/operations/internal/served 200
	@# The other production packages that S2a adds (owner answer (4d) of 2026-11-25), and
	@# the root package, manifests.go, each directory under the root a tree of its own.
	$(KC) lines internal/vet 1900
	$(KC) lines internal/packsuite 400
	$(KC) lines internal/authoring 2100
	$(KC) lines templates 300
	$(KC) lines sdk/testkit/cycle 200
	$(KC) lines sdk/testkit/twotenants 200
	$(KC) lines sdk/def/internal/calllog 200
	$(KC) lines sdk/testkit/ocitest 400
	$(KC) lines sdk/testkit/kubetest 650
	@# ADR-063 decision 29: the mark of a test that is expected to fail, a package that S2b
	@# adds, at its exit cap under decision 36.
	$(KC) lines sdk/testkit/expectfail 200
	$(KC) lines sdk/testkit/managertest 200
	$(KC) lines sdk/testkit/sqlfake 300 embedded
	$(KC) lines sdk/testkit/sqlfake/embedded 400
	@# ADR-063 decision 36: the packages that S2b adds, each at its exit cap
	@# from its first commit: a directory that is not in the tree yet holds no line. The
	@# kernel side of the protocol and the adapter generator, whose directories the
	@# addition of 2026-11-30 under ADR-041 decision 35 names, have 2,200 and 2,400 lines
	@# at the S2b exit; they were 2,000 and 1,600 while provisional (1,500 each until
	@# 2026-12-05, the kernel side 1,900 until 2026-12-07, and the adapter generator 2,100
	@# from the group 4 note of 2026-12-11). The proxy plugin with its internal package,
	@# plugins/remote and plugins/remote/internal/proxy, which the note of 2026-12-05 and
	@# ADR-044 decision 39 name, has 2,200 lines at the S3 exit (1,400 at the S2b exit), its internal package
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
	@# 2026-12-11), and plugins/operations/internal/unit has 300 (700 while provisional), its writer of the syntax, unitfile, apart.
	$(KC) lines internal/remotesuite 500
	$(KC) lines internal/sqlsite 200
	$(KC) lines internal/container 2800
	$(KC) lines internal/egress 200
	$(KC) lines plugins/operations/internal/unit 300
	$(KC) lines plugins/operations/internal/unitfile 100
	$(KC) lines sdk/remotehost:sdk/remotehost/telemetry 2700 telemetry
	$(KC) lines sdk/remote 500 handshake v0 kernelside 'def/*/v*' 'api/*/v*'
	$(KC) lines sdk/remote/handshake 100 generated=*.pb.go generated=zz_*.go
	$(KC) lines sdk/remote/v0 100 generated=*.pb.go generated=zz_*.go
	$(KC) lines sdk/remote/kernelside 2200
	$(KC) lines sdk/remote/def/harnesses/v0/runs 550
	@# ADR-063 decisions 36 and 53: the hand-written Python of the SDK, every .py under
	@# python/ except tests/ and the generated files, _build/ included, counted from the
	@# commit that creates the directory (G4-D1).
	$(KC) lines python 4200 lang=python generated=*_pb2.py generated=zz_*.py generated=*_v[0-9]*.py tests
	$(KC) lines tools/adaptergen 3300
	$(KC) lines tools/teststores 200
	$(KC) lines sdk/def/sidecars/v0 100 fake conformance
	$(KC) lines sdk/def/sidecars/v0/fake 200
	$(KC) lines sdk/def/sidecars/v0/conformance 300
	$(KC) lines sdk/def/internal/scopetest 200
	@# ADR-064 decision 22: the sql definition, its driver package, fake and suite.
	@# ADR-064 decision 54: the caps of what S3 adds or grows, here and above, were settled at
	@# its exit on 2026-12-24 by the same rule.
	$(KC) lines sdk/def/sql/v0 800 fake conformance driver
	$(KC) lines sdk/def/sql/v0/driver 3000
	$(KC) lines sdk/def/sql/v0/fake 900
	$(KC) lines sdk/def/sql/v0/conformance 1800
	$(KC) lines plugins/sql-postgres 1200
	$(KC) lines plugins/sql-platform 600
	$(KC) lines sdk/def/durable/v0 600 fake conformance
	$(KC) lines sdk/def/durable/v0/fake 500
	$(KC) lines sdk/def/durable/v0/conformance 600
	$(KC) lines plugins/durable:plugins/durable/internal/core 3100 internal
	$(KC) lines plugins/durable/internal/ledger 600
	$(KC) lines sdk/def/kv/v0 200 fake conformance
	$(KC) lines sdk/def/kv/v0/fake 400
	$(KC) lines sdk/def/kv/v0/conformance 800
	$(KC) lines plugins/kv-postgres 500
	$(KC) lines sdk/def/kek/v0 100 fake conformance
	$(KC) lines sdk/def/kek/v0/fake 200
	$(KC) lines sdk/def/kek/v0/conformance 300
	$(KC) lines plugins/kek-local-file 300
	$(KC) lines sdk/def/secrets/v0 200 fake conformance
	$(KC) lines sdk/def/secrets/v0/fake 300
	$(KC) lines sdk/def/secrets/v0/conformance 600
	$(KC) lines plugins/secrets:plugins/secrets/internal/envelope 700 internal
	$(KC) lines sdk/def/limiter/v0 200 fake conformance
	$(KC) lines sdk/def/limiter/v0/fake 300
	$(KC) lines sdk/def/limiter/v0/conformance 400
	$(KC) lines plugins/limiter:plugins/limiter/internal/bucket 700 internal
	$(KC) lines sdk/def/metrics/v0 400 fake conformance
	$(KC) lines sdk/def/metrics/v0/fake 300
	$(KC) lines sdk/def/metrics/v0/conformance 500
	$(KC) lines sdk/def/tracer/v0 200 fake conformance
	$(KC) lines sdk/def/tracer/v0/fake 200
	$(KC) lines sdk/def/tracer/v0/conformance 400
	$(KC) lines plugins/telemetry 400
	$(KC) lines sdk/def/health/v0 350 fake conformance
	$(KC) lines sdk/def/health/v0/fake 50
	$(KC) lines sdk/def/health/v0/conformance 300
	$(KC) lines sdk/def/plugininventory/v0 150 fake conformance
	$(KC) lines sdk/def/plugininventory/v0/fake 150
	$(KC) lines sdk/def/plugininventory/v0/conformance 300
	$(KC) lines plugins/plugin-inventory 400
	$(KC) lines sdk/def/pluginindex/v0 100 fake conformance
	$(KC) lines sdk/def/pluginindex/v0/fake 150
	$(KC) lines sdk/def/pluginindex/v0/conformance 250
	$(KC) lines plugins/plugin-index 150
	@# The plugin manager of S6a with its definition, and its routes (ADR-067, the note on S6A-09).
	$(KC) lines sdk/def/pluginmanager/v0 500 fake conformance wire
	$(KC) lines sdk/def/pluginmanager/v0/wire 550
	$(KC) lines sdk/def/pluginmanager/v0/fake 1700
	$(KC) lines sdk/def/pluginmanager/v0/conformance 900
	$(KC) lines plugins/plugin-manager:plugins/plugin-manager/internal/core 3400 internal
	$(KC) lines plugins/admin-api/internal/plugins 400
	$(KC) lines sdk/def/logs/v0 150 fake conformance
	$(KC) lines sdk/def/logs/v0/fake 150
	$(KC) lines sdk/def/logs/v0/conformance 300
	$(KC) lines plugins/log-export 300
	$(KC) lines plugins/telemetry-otlp:plugins/telemetry-otlp/internal/otlp 800 internal
	$(KC) lines sdk/def/blob/v0 200 fake conformance
	$(KC) lines sdk/def/blob/v0/fake 200
	$(KC) lines sdk/def/blob/v0/conformance 500
	$(KC) lines plugins/blob-s3:plugins/blob-s3/internal/s3 700 internal
	$(KC) lines plugins/jobs-queue:plugins/jobs-queue/internal/core 2000 internal
	$(KC) lines sdk/def/http/v0 300 fake conformance
	$(KC) lines sdk/def/http/v0/fake 300
	$(KC) lines sdk/def/http/v0/conformance 700
	$(KC) lines sdk/def/gateway/v0 100 fake conformance
	$(KC) lines sdk/def/gateway/v0/fake 200
	$(KC) lines sdk/def/gateway/v0/conformance 1100
	$(KC) lines plugins/gateway-renderer/internal/render 900
	$(KC) lines plugins/gateway-renderer:plugins/gateway-renderer/internal/readback 700 internal
	$(KC) lines plugins/gateway-renderer/internal/files 200
	$(KC) lines plugins/http-server:plugins/http-server/internal/core 1100 internal
	$(KC) lines sdk/def/dialer/v0 200 fake conformance
	$(KC) lines sdk/def/dialer/v0/fake 300
	$(KC) lines sdk/def/dialer/v0/conformance 400
	$(KC) lines plugins/dialer-guarded 300
	@# The two query definitions of S8a, what they share, and their rows.
	$(KC) lines sdk/def/internal/queryapi 450
	$(KC) lines sdk/def/internal/queryreplay 250
	$(KC) lines sdk/def/metricsquery/v0 500 fake conformance
	$(KC) lines sdk/def/metricsquery/v0/fake 100
	$(KC) lines sdk/def/metricsquery/v0/conformance 450
	$(KC) lines plugins/metrics-query-http 100
	$(KC) lines sdk/def/logsquery/v0 500 fake conformance
	$(KC) lines sdk/def/logsquery/v0/fake 100
	$(KC) lines sdk/def/logsquery/v0/conformance 450
	$(KC) lines plugins/logs-query-http 100
	$(KC) lines sdk/entity 200
	$(KC) lines lab/eval:lab/eval/cmd/grade 1200 cmd accept
	$(KC) lines lab/run/collect 250
	$(KC) lines lab/run/replay 1100
	$(KC) lines lab/eval/accept 200
	$(KC) lines lab/run/live 1300
	$(KC) lines lab/app 1000
	$(KC) lines lab/estate/gitserver 100
	$(KC) lines lab/estate/people 120
	$(KC) lines lab/board 450
	$(KC) lines plugins/events-outbox:plugins/events-outbox/internal/core 1200 internal
	$(KC) lines sdk/def/jobs/v0 400 fake conformance
	$(KC) lines sdk/def/jobs/v0/fake 1100
	$(KC) lines sdk/def/jobs/v0/conformance 1400
	$(KC) lines sdk/def/events/v0 200 fake conformance
	$(KC) lines sdk/def/events/v0/fake 500
	$(KC) lines sdk/def/events/v0/conformance 900
	$(KC) lines sdk/def/audit/v0 500 fake conformance
	$(KC) lines sdk/def/audit/v0/fake 300
	$(KC) lines sdk/def/audit/v0/conformance 800
	$(KC) lines plugins/audit-chain:plugins/audit-chain/internal/core 600 internal
	@# The first packages of S7: the registry of the fleet templates and its dispatcher.
	$(KC) lines sdk/def/fleettemplates/v0 500 fake conformance
	$(KC) lines sdk/def/fleettemplates/v0/fake 500
	$(KC) lines sdk/def/fleettemplates/v0/conformance 750
	$(KC) lines plugins/fleet-composer:plugins/fleet-composer/internal/composer 900 internal
	$(KC) lines sdk/def/fleet/v0 450 fake conformance
	$(KC) lines sdk/def/fleet/v0/fake 550
	$(KC) lines sdk/def/fleet/v0/conformance 950
	$(KC) lines plugins/fleet:plugins/fleet/internal/core 1700 internal
	$(KC) lines plugins/fleet-agentapi 250
	$(KC) lines plugins/fleet/internal/mgmt 300
	$(KC) lines plugins/fleet-sweeper 300
	$(KC) lines plugins/fleet-template-ebpf-profiles 70
	$(KC) lines plugins/fleet-template-ebpf-traces 70
	$(KC) lines plugins/fleet-template-host-logs 100
	$(KC) lines plugins/fleet-template-host-metrics 70
	$(KC) lines plugins/fleet-template-otlp-receiver 70
	$(KC) lines plugins/fleet-template-self-monitoring 70
	@# The first packages of S8a: the registry of the providers of models and its two rows.
	$(KC) lines sdk/def/llm/v0 600 fake conformance
	$(KC) lines sdk/def/llm/v0/fake 500
	$(KC) lines sdk/def/llm/v0/conformance 800
	$(KC) lines plugins/llm-gateway:plugins/llm-gateway/internal/core 2300 internal
	$(KC) lines sdk/def/tools/v0 850 fake conformance
	$(KC) lines sdk/def/tools/v0/fake 600
	$(KC) lines sdk/def/tools/v0/conformance 1200
	$(KC) lines plugins/tools:plugins/tools/internal/core 650 internal
	$(KC) lines sdk/readtool 350
	$(KC) lines plugins/tool-metrics-query 250
	$(KC) lines plugins/tool-logs-query 200
	$(KC) lines plugins/tool-traces-query:plugins/tool-traces-query/internal/traces 600 internal
	$(KC) lines plugins/tool-kubernetes-read:plugins/tool-kubernetes-read/internal/core 1450 internal
	$(KC) lines plugins/tool-mcp:plugins/tool-mcp/internal/core 1500 internal
	$(KC) lines sdk/def/harnesses/v0 2100 fake conformance
	$(KC) lines sdk/def/harnesses/v0/fake 800
	$(KC) lines sdk/def/harnesses/v0/conformance 1900
	$(KC) lines plugins/agent-runs:plugins/agent-runs/internal/core 1400 internal
	$(KC) lines plugins/ask-api 400
	$(KC) lines plugins/command-ask:plugins/command-ask/internal/site 450 internal
	$(KC) lines plugins/command-eval 300
	$(KC) lines sdk/def/agentloop/v0 800 fake conformance
	$(KC) lines sdk/def/agentloop/v0/fake 300
	$(KC) lines sdk/def/agentloop/v0/conformance 550
	$(KC) lines plugins/harness-native:plugins/harness-native/internal/loop 600 internal
	$(KC) lines plugins/loop-budget 200
	$(KC) lines plugins/loop-compaction 200
	$(KC) lines plugins/loop-repeat-guard 200
	$(KC) lines plugins/loop-tool-failures 200
	$(KC) lines sdk/def/llmproviders/v0 950 fake conformance
	$(KC) lines sdk/def/llmproviders/v0/fake 400
	$(KC) lines sdk/def/llmproviders/v0/conformance 900
	$(KC) lines plugins/llm-provider-openai-compatible:plugins/llm-provider-openai-compatible/internal/wire 750 internal
	$(KC) lines plugins/llm-provider-replay 100
	$(KC) lines plugins/config-refs 200 internal
	$(KC) lines plugins/config-refs/internal/refs 300
	$(KC) lines sdk/def/configrefs/v0 300 fake conformance
	$(KC) lines sdk/def/launch/v0 1600 fake conformance
	$(KC) lines sdk/def/loader/v0 600 fake conformance
	$(KC) lines sdk/def/composition/v0 200 fake conformance
	$(KC) lines plugins/reload:plugins/reload/internal/engine 1300 internal
	$(KC) lines plugins/reload/internal/committer 400
	$(KC) lines plugins/reload/internal/records 200
	$(KC) lines plugins/reload-watch-files 200
	$(KC) lines sdk/def/reload/v0 700 fake conformance
	$(KC) lines plugins/sidecars-static 700
	$(KC) lines sdk/def/tenants/v0:sdk/def/tenants/v0/internal 900 fake conformance internal
	$(KC) lines sdk/def/tenants/v0/fake 600
	$(KC) lines sdk/def/tenants/v0/conformance 1000
	$(KC) lines plugins/tenant-handle 100
	$(KC) lines sdk/def/tenantlifecycle/v0 250 fake conformance
	$(KC) lines sdk/def/tenantlifecycle/v0/fake 200
	$(KC) lines sdk/def/tenantlifecycle/v0/conformance 300
	$(KC) lines plugins/tenant-lifecycle 500
	$(KC) lines plugins/stack-provisioning:plugins/stack-provisioning/internal/stores 750 internal
	$(KC) lines plugins/tenant-directory:plugins/tenant-directory/internal/directory 1600 internal
	$(KC) lines sdk/def/tenanttrees/v0 100 fake conformance
	$(KC) lines sdk/def/tenanttrees/v0/fake 250
	$(KC) lines sdk/def/tenanttrees/v0/conformance 300
	$(KC) lines plugins/tenant-trees:plugins/tenant-trees/internal/trees 1100 internal
	$(KC) lines plugins/admin-api 400 internal
	$(KC) lines sdk/def/tokens/v0 900 fake conformance
	$(KC) lines sdk/def/tokens/v0/fake 750
	$(KC) lines sdk/def/tokens/v0/conformance 1200
	$(KC) lines plugins/auth:plugins/auth/internal/issuer 1800 internal
	$(KC) lines plugins/auth-endpoints 450
	$(KC) lines plugins/auth-keys 250
	$(KC) lines sdk/gate 600
	$(KC) lines sdk/guard 300
	$(KC) lines sdk/def/identities/v0:sdk/def/identities/v0/internal 600 fake conformance internal
	$(KC) lines sdk/def/identities/v0/fake 300
	$(KC) lines sdk/def/identities/v0/conformance 1000
	$(KC) lines plugins/identity 100
	$(KC) lines plugins/identity-service-token 150
	$(KC) lines plugins/identity-site-operator 150
	$(KC) lines plugins/update-check:plugins/update-check/internal/check 700 internal
	$(KC) lines plugins/identity-oidc:plugins/identity-oidc/internal/keys 600 internal
	$(KC) lines sdk/def/pii/v0 100 fake conformance
	$(KC) lines sdk/def/pii/v0/fake 200
	$(KC) lines sdk/def/pii/v0/conformance 400
	$(KC) lines plugins/notifications:plugins/notifications/internal/core 1000 internal
	$(KC) lines sdk/def/signals/v0 1000 fake conformance
	$(KC) lines sdk/def/signals/v0/fake 700
	$(KC) lines sdk/def/signals/v0/conformance 1150
	$(KC) lines sdk/def/correlator/v0 100 fake conformance
	$(KC) lines sdk/def/correlator/v0/fake 200
	$(KC) lines sdk/def/correlator/v0/conformance 200
	$(KC) lines sdk/def/incidents/v0 800 fake conformance
	$(KC) lines sdk/def/incidents/v0/fake 600
	$(KC) lines sdk/def/incidents/v0/conformance 560
	$(KC) lines sdk/def/annotations/v0 150 fake conformance
	$(KC) lines sdk/def/annotations/v0/fake 120
	$(KC) lines sdk/def/annotations/v0/conformance 200
	$(KC) lines plugins/annotator:plugins/annotator/internal/core 600 internal
	$(KC) lines sdk/def/routing/v0 120 fake conformance
	$(KC) lines sdk/def/routing/v0/fake 120
	$(KC) lines sdk/def/routing/v0/conformance 150
	$(KC) lines plugins/casefile:plugins/casefile/internal/core 2800 internal
	$(KC) lines sdk/def/content/v0 200 fake conformance
	$(KC) lines sdk/def/content/v0/fake 200
	$(KC) lines sdk/def/content/v0/conformance 250
	$(KC) lines plugins/content:plugins/content/internal/core 850 internal
	$(KC) lines plugins/tool-change-lookup 200
	$(KC) lines plugins/tool-runbook-fetch 200
	$(KC) lines plugins/tool-oncall-who 200
	$(KC) lines plugins/context-pack:plugins/context-pack/internal/pack 500 internal
	$(KC) lines plugins/rca-contract:plugins/rca-contract/internal/answer 400 internal
	$(KC) lines plugins/router:plugins/router/internal/core 900 internal
	$(KC) lines sdk/def/oncallproviders/v0 700 fake conformance
	$(KC) lines sdk/def/oncallproviders/v0/fake 900
	$(KC) lines sdk/def/oncallproviders/v0/conformance 1200
	$(KC) lines plugins/paging:plugins/paging/internal/core 1700 internal
	$(KC) lines plugins/on-call-provider-external:plugins/on-call-provider-external/internal/engine 750 internal
	$(KC) lines internal/oncallreplay 950
	$(KC) lines plugins/harness-external:plugins/harness-external/internal/process 850 internal
	$(KC) lines internal/harnessreplay 850
	$(KC) lines plugins/tools-mcp-facade 300
	$(KC) lines plugins/command-harness:plugins/command-harness/internal/settings 450 internal
	$(KC) lines plugins/command-dead-man 150
	$(KC) lines plugins/command-change:plugins/command-change/internal/site 650 internal
	$(KC) lines plugins/command-lease 200
	$(KC) lines plugins/command-login 350
	$(KC) lines plugins/command-incident:plugins/command-incident/internal/site 500 internal
	$(KC) lines plugins/signal-core:plugins/signal-core/internal/core 1650 internal
	$(KC) lines plugins/signal-ingest-alert-webhook 200
	$(KC) lines plugins/signal-ingest-generic-json 200
	$(KC) lines plugins/signal-ingest-gitops-webhook 270
	$(KC) lines plugins/signal-ingest-policyreport 280
	$(KC) lines plugins/correlate 300
	$(KC) lines plugins/storm-mode 300
	$(KC) lines sdk/def/compliance/v0 360 fake conformance
	$(KC) lines sdk/def/compliance/v0/fake 360
	$(KC) lines sdk/def/compliance/v0/conformance 360
	$(KC) lines sdk/def/chatsurfaces/v0 550 fake conformance
	$(KC) lines sdk/def/chatsurfaces/v0/fake 800
	$(KC) lines sdk/def/chatsurfaces/v0/conformance 1500
	$(KC) lines plugins/chat:plugins/chat/internal/core 1200 internal
	$(KC) lines plugins/chat-surface-slack:plugins/chat-surface-slack/internal/slackapi:plugins/chat-surface-slack/internal/surface 2600 internal
	$(KC) lines plugins/chat-commands-slack 200
	$(KC) lines plugins/identity-link-slack:plugins/identity-link-slack/internal/core 700 internal
	$(KC) lines plugins/approval-surface-slack:plugins/approval-surface-slack/internal/core 700 internal
	$(KC) lines plugins/notifier-slack 300
	$(KC) lines plugins/command-slack 150
	$(KC) lines plugins/web:plugins/web/internal/core 8300 internal
	$(KC) lines internal/slackreplay 600
	$(KC) lines plugins/compliance:plugins/compliance/internal/core:plugins/compliance/internal/catalogue 1900 internal
	$(KC) lines plugins/notifier-webhook:plugins/notifier-webhook/internal/shape 650 internal
	$(KC) lines plugins/notifier-email:plugins/notifier-email/internal/relay 650 internal
	$(KC) lines plugins/pii-pseudonym:plugins/pii-pseudonym/internal/scrub 700 internal
	$(KC) lines sdk/def/notifiers/v0 350 fake conformance
	$(KC) lines sdk/def/notifiers/v0/fake 600
	$(KC) lines sdk/def/notifiers/v0/conformance 1300
	$(KC) lines sdk/def/internal/callguard 100
	$(KC) lines sdk/def/approval/v0 600 fake conformance
	$(KC) lines sdk/def/approval/v0/fake 650
	$(KC) lines sdk/def/approval/v0/conformance 1100
	$(KC) lines plugins/approval:plugins/approval/internal/floor 950 internal
	$(KC) lines plugins/change-hub:plugins/change-hub/internal/hub 2400 internal
	$(KC) lines plugins/credential-lease:plugins/credential-lease/internal/vault 550 internal
	$(KC) lines plugins/approval-surface-api 300
	$(KC) lines plugins/remediation:plugins/remediation/internal/dispatch 700 internal
	$(KC) lines plugins/verify-readback 100
	$(KC) lines plugins/lease-kubernetes:plugins/lease-kubernetes/internal/lease 900 internal
	$(KC) lines plugins/remediation-executor-kubernetes:plugins/remediation-executor-kubernetes/internal/core 1300 internal
	$(KC) lines plugins/verify-alert-cleared 150
	$(KC) lines sdk/def/changes/v0 850 fake conformance
	$(KC) lines sdk/def/changes/v0/fake 650
	$(KC) lines sdk/def/changes/v0/conformance 1000
	$(KC) lines sdk/def/verifiers/v0 200 fake conformance
	$(KC) lines sdk/def/verifiers/v0/fake 300
	$(KC) lines sdk/def/verifiers/v0/conformance 550
	$(KC) lines sdk/def/credentials/v0 200 fake conformance
	$(KC) lines sdk/def/credentials/v0/fake 450
	$(KC) lines sdk/def/credentials/v0/conformance 800
	$(KC) lines sdk/def/executors/v0 350 fake conformance
	$(KC) lines sdk/def/executors/v0/fake 550
	$(KC) lines sdk/def/executors/v0/conformance 1350
	$(KC) lines plugins/remote:plugins/remote/internal/proxy 2200 internal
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
	@# suites) in cmd/aiops; cmd/aiops-contrib is held to the rules of cmd/aiops from S6a.
	@# ADR-044, Consequences: no package of golang.org/x/mod in
	@# cmd/aiops but semver and sumdb/note, which sigstore-go links; the module zip is the
	@# toolbox's.
	$(KC) imports . tools/upstream-components.yaml
	$(KC) pluginvet plugins loader boot $(wildcard contrib)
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
	@# ADR-064 decision 54: boot's cap settled at the S3 exit, above the 11,900 of S2b (ADR-063
	@# decision 36). 15,100 since `set` and the trust file of the administration (ADR-065, the caps that a later step grows).
	$(KC) lines boot 15100
	$(KC) vocab boot tools/kernelcheck/vocabulary-boot.txt
	$(KC) coverage cover-boot.out $(MOD)/boot
	$(KC) lines loader 1300
	$(KC) vocab loader tools/kernelcheck/vocabulary-loader.txt
	$(KC) coverage cover-loader.out $(MOD)/loader
	@# ADR-060 decision 35 and ADR-063 decision 36: each toy definition package, at the cap
	@# fixed at the S2a exit, and its fake and its suite, at their exit caps of S2b;
	@# and the generated Go of each contrib definition in the module sdk/remote, every
	@# sdk/remote/def/<name>/v<N> in the tree, at its exit cap (decision 44), and with the
	@# same cap that of each API, sdk/remote/api/<name>/v<N> (ADR-068 decision 35).
	for d in echoers stampers; do \
		$(KC) lines sdk/def/$$d/v0 100 fake conformance && \
		$(KC) lines sdk/def/$$d/v0/fake 300 && \
		$(KC) lines sdk/def/$$d/v0/conformance 800 || exit 1; \
	done
	for p in sdk/remote/def/*/v* sdk/remote/api/*/v*; do \
		$(KC) lines $$p 100 generated=*.pb.go generated=zz_*.go runs || exit 1; \
	done
	@# ADR-060 decision 35: the suite of each other definition, a package of its own, at
	@# the cap fixed at the S2a exit; those that S3 grows were
	@# settled at its exit (ADR-064 decision 54).
	$(KC) lines sdk/def/clock/v0/conformance 200
	$(KC) lines sdk/def/composition/v0/conformance 400
	$(KC) lines sdk/def/configrefs/v0/conformance 400
	$(KC) lines sdk/def/reload/v0/conformance 300
	$(KC) lines sdk/def/launch/v0/conformance 800
	@# ADR-060 decision 35 and ADR-061, Consequences: the commands definition, its fake and its
	@# suite; the cli row and each command row. command-plugin has its cap of the S3 exit
	@# (ADR-064 decision 54).
	$(KC) lines sdk/def/commands/v0 700 fake conformance signin
	$(KC) lines sdk/def/commands/v0/signin 400
	$(KC) lines sdk/def/commands/v0/fake 200
	$(KC) lines sdk/def/commands/v0/conformance 800
	$(KC) lines plugins/cli 200
	$(KC) lines plugins/command-profile 300
	$(KC) lines plugins/command-plugin 700
	$(KC) lines plugins/command-trust 100
	$(KC) lines plugins/command-dist 200
	$(KC) lines plugins/command-key 100
	$(KC) lines plugins/command-agent 200 internal
	$(KC) lines plugins/command-agent/internal/cluster 450
	$(KC) lines plugins/command-cluster:plugins/command-cluster/internal/enrol 500 internal
	$(KC) lines plugins/command-index 300
	$(KC) lines plugins/command-audit 260 internal
	$(KC) lines plugins/command-audit/internal/site 240
	$(KC) lines plugins/command-fleet:plugins/command-fleet/internal/site 600 internal
	$(KC) lines plugins/command-findings:plugins/command-findings/internal/push 1200 internal
	$(KC) lines plugins/command-platform-health 200
	$(KC) lines plugins/command-signals:plugins/command-signals/internal/site 500 internal
	@# ADR-061 and ADR-063 decision 36: the operations definition, its fake and its suite,
	@# above their caps of the S3 exit (ADR-064 decision 54), by the table of ADR-065.
	$(KC) lines sdk/def/operations/v0 2500 fake conformance
	$(KC) lines sdk/def/operations/v0/fake 4000
	$(KC) lines sdk/def/operations/v0/conformance 3600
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
