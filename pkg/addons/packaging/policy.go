// SPDX-License-Identifier: MIT
package packaging

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// trustedJobs are the only jobs that may hold registry credentials, the
// OIDC token permission or an environment. sandbox-image calls the reusable
// workflow that builds and signs the guest image of the Sandbox add-on; it
// needs the same permissions in order to sign. promote-release moves the
// aliases of a release to the index that the tag push run published.
var trustedJobs = map[string]bool{"publish": true, "promote": true, "promote-release": true, "sandbox-image": true}

// buildJobs are the jobs that build, check or publish packages. The release
// event of a release runs none of them: the tag push run of the same commit
// built and published everything once, and a second build would differ in
// bytes.
var buildJobs = []string{"validate", "sandbox-image", "package", "publish"}

// writeScopes lists the one write permission that a named untrusted job may
// hold. release-index attaches the release catalog to the GitHub release, so
// it writes the contents of the repository's releases and nothing else.
var writeScopes = map[string]string{"release-index": "contents"}

// deniedInWorkflow are strings that tie a workflow to the backend image
// pipeline. The add-on package workflow has its own registry input, its own
// signer identity and its own jobs. It logs in to quay.io with the same registry
// credentials as the backend builds, so the quay credential names are allowed.
var deniedInWorkflow = []string{
	"quay.io", "go-skynet", "backend_merge", "backend_build", "backend.yml", "backend_pr",
	"ci-cache", "docker.io", "dockerhub", "dockerusername", "dockerpassword",
}

// checkWorkflow applies the workflow policy to a parsed workflow and returns
// every violation, each with a stable P_ code.
func checkWorkflow(data []byte) []string {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return []string{"P_PARSE: " + err.Error()}
	}
	var out []string
	add := func(code, format string, a ...any) { out = append(out, code+": "+fmt.Sprintf(format, a...)) }
	text := func(v any) string { b, _ := yaml.Marshal(v); return string(b) }
	whole := text(doc)
	lower := strings.ToLower(whole)

	on, _ := doc["on"].(map[string]any)
	if on == nil {
		on, _ = doc[fmt.Sprint(true)].(map[string]any)
	}
	if on == nil {
		add("P_TRIGGERS", "workflow has no on: mapping")
	}
	if _, ok := on["pull_request_target"]; ok || strings.Contains(lower, "pull_request_target") {
		add("P_PR_TARGET", "pull_request_target must not appear: it runs untrusted code with repository credentials")
	}
	if _, ok := on["workflow_run"]; ok {
		add("P_TRIGGERS", "release finalization must run in this workflow, not on workflow_run")
	}
	for _, t := range []string{"push", "pull_request", "release"} {
		if _, ok := on[t]; !ok {
			add("P_TRIGGERS", "trigger %s is required", t)
		}
	}
	for _, d := range deniedInWorkflow {
		if strings.Contains(lower, d) {
			add("P_BACKEND", "workflow references the backend pipeline: %q", d)
		}
	}
	// A literal latest tag would let any run move the stable channel.
	for _, loc := range regexp.MustCompile(`latest`).FindAllStringIndex(whole, -1) {
		before, after := byte(' '), byte(' ')
		if loc[0] > 0 {
			before = whole[loc[0]-1]
		}
		if loc[1] < len(whole) {
			after = whole[loc[1]]
		}
		word := func(c byte) bool {
			return c == '-' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		}
		if !word(before) && !word(after) {
			add("P_LATEST", "a literal latest tag appears; only scripts/addons/channel.sh may decide it")
			break
		}
	}
	perms, _ := doc["permissions"].(map[string]any)
	if len(perms) != 1 || perms["contents"] != "read" {
		add("P_PERMISSIONS", "workflow-level permissions must be exactly contents: read")
	}
	jobs, _ := doc["jobs"].(map[string]any)
	job := func(n string) map[string]any { m, _ := jobs[n].(map[string]any); return m }
	for _, n := range []string{"plan", "validate", "package", "publish", "promote", "tag-run", "promote-release"} {
		if job(n) == nil {
			add("P_JOBS", "job %s is required", n)
		}
	}
	for n, v := range jobs {
		j, _ := v.(map[string]any)
		t := text(j)
		if trustedJobs[n] {
			continue
		}
		if regexp.MustCompile(`secrets\.[A-Za-z0-9_]*`).FindString(strings.ReplaceAll(t, "secrets.GITHUB_TOKEN", "")) != "" {
			add("P_UNTRUSTED_SECRETS", "job %s reads secrets: only publish and promote may", n)
		}
		if _, ok := j["environment"]; ok {
			add("P_UNTRUSTED_SECRETS", "job %s names an environment: only publish and promote may", n)
		}
		if p, ok := j["permissions"].(map[string]any); ok {
			for k, val := range p {
				if val != "read" && val != "none" && writeScopes[n] != k {
					add("P_UNTRUSTED_SECRETS", "job %s has %s: %v; untrusted jobs are read-only and never hold id-token", n, k, val)
				}
			}
		}
		if strings.Contains(t, "id-token") && !strings.Contains(t, "id-token: none") {
			add("P_UNTRUSTED_SECRETS", "job %s mentions id-token", n)
		}
		if strings.Contains(t, "docker/login-action") || strings.Contains(t, "cosign sign") || strings.Contains(t, "addonpkg publish") || strings.Contains(t, "addonpkg promote") {
			add("P_UNTRUSTED_SECRETS", "job %s logs in, signs or publishes: only publish and promote may", n)
		}
	}
	needs := func(n string) map[string]bool {
		out := map[string]bool{}
		switch v := job(n)["needs"].(type) {
		case string:
			out[v] = true
		case []any:
			for _, x := range v {
				out[fmt.Sprint(x)] = true
			}
		}
		return out
	}
	pub, pro := job("publish"), job("promote")
	// reaches reports whether job from depends on job to, directly or
	// through other jobs. The release chain is validate -> package ->
	// publish -> promote, and each link must be structural.
	var reaches func(from, to string, seen map[string]bool) bool
	reaches = func(from, to string, seen map[string]bool) bool {
		if seen[from] {
			return false
		}
		seen[from] = true
		for n := range needs(from) {
			if n == to || reaches(n, to, seen) {
				return true
			}
		}
		return false
	}
	for _, n := range []string{"plan", "validate", "package"} {
		if !needs("publish")[n] {
			add("P_NEEDS", "publish must need %s: every check and platform leg must pass before anything is published", n)
		}
	}
	for _, n := range []string{"plan", "validate"} {
		if !needs("package")[n] {
			add("P_NEEDS", "package must need %s", n)
		}
	}
	if !needs("promote")["publish"] {
		add("P_NEEDS", "promote must need publish: aliases move only after signing")
	}
	if !reaches("promote", "validate", map[string]bool{}) {
		add("P_NEEDS", "promote must depend on validate through publish: latest moves only after complete validation")
	}
	// A job that can finish "successfully" or be bypassed after validate
	// failed would defeat the gate.
	if v := job("validate"); v != nil {
		if c, ok := v["continue-on-error"]; ok && fmt.Sprint(c) != "false" {
			add("P_VALIDATE_GATE", "validate must not set continue-on-error: a red validation would not stop the release")
		}
		if c, ok := v["if"]; ok {
			cond := fmt.Sprint(c)
			for _, bad := range []string{"always()", "cancelled()", "failure()"} {
				if strings.Contains(cond, bad) {
					add("P_VALIDATE_GATE", "validate must not use %s in its condition", bad)
				}
			}
		}
		vsteps, _ := v["steps"].([]any)
		for _, st := range vsteps {
			m, _ := st.(map[string]any)
			if c, ok := m["continue-on-error"]; ok && fmt.Sprint(c) != "false" {
				add("P_VALIDATE_GATE", "validate must not set continue-on-error on a step")
			}
		}
	}
	for _, n := range []string{"package", "publish", "promote"} {
		cond := fmt.Sprint(job(n)["if"])
		for _, bad := range []string{"always()", "cancelled()", "failure()"} {
			if strings.Contains(cond, bad) {
				add("P_VALIDATE_GATE", "%s must not use %s: it would run after a failed validate", n, bad)
			}
		}
		if c, ok := job(n)["continue-on-error"]; ok && fmt.Sprint(c) != "false" {
			add("P_VALIDATE_GATE", "%s must not set continue-on-error", n)
		}
	}
	for _, n := range []string{"publish", "promote"} {
		j := job(n)
		cond := fmt.Sprint(j["if"])
		if !strings.Contains(cond, "needs.plan.outputs.publish == 'true'") {
			add("P_TRUSTED_GATE", "%s must run only when the plan says publish == 'true'", n)
		}
		for _, bad := range []string{"always()", "cancelled()", "failure()"} {
			if strings.Contains(cond, bad) {
				add("P_TRUSTED_GATE", "%s must not use %s: a failed leg would still publish", n, bad)
			}
		}
	}
	if p, _ := pub["permissions"].(map[string]any); p["id-token"] != "write" {
		add("P_SIGNER", "publish needs id-token: write for keyless signing")
	}
	if p, _ := pro["permissions"].(map[string]any); p["id-token"] == "write" {
		add("P_SIGNER", "promote must not hold id-token: write")
	}
	if pro != nil && strings.Contains(fmt.Sprint(pro["if"]), "needs.plan.outputs.aliases") == false {
		add("P_TRUSTED_GATE", "promote must run only when the plan names aliases (a tag push names none)")
	}
	// Matrix comes from the validated platform matrix, never a literal.
	if m, _ := job("package")["strategy"].(map[string]any); m == nil || !strings.Contains(text(m), "needs.plan.outputs.matrix") {
		add("P_MATRIX", "package matrix must come from needs.plan.outputs.matrix")
	}
	// Every job that works on one add-on runs once for each add-on, and no
	// step names one add-on by path.
	if strings.Contains(whole, "addons/tables/") {
		add("P_ADDON_PATH", "the workflow names addons/tables/ directly; use the add-on of the matrix leg")
	}
	for _, n := range []string{"validate", "publish", "promote"} {
		m, _ := job(n)["strategy"].(map[string]any)
		mm, _ := m["matrix"].(map[string]any)
		if _, ok := mm["addon"]; !ok {
			add("P_MATRIX", "%s must run once for each add-on: strategy.matrix.addon is missing", n)
		}
	}
	// Publication is per add-on: the groups and the digest must not be shared
	// between add-ons. The repository is shared; the tag carries the id.
	for _, n := range []string{"publish", "promote", "promote-release"} {
		j := job(n)
		c, _ := j["concurrency"].(map[string]any)
		if !strings.Contains(fmt.Sprint(c["group"]), "matrix.addon") {
			add("P_CONCURRENCY", "%s must serialize per add-on: the concurrency group needs matrix.addon", n)
		}
		if t := text(j); strings.Contains(t, "ADDON_OCI_BASE") || strings.Contains(t, "ADDON_OCI_REPOSITORY%/*") || strings.Contains(t, "ADDON_OCI_REPOSITORY=$repo") {
			add("P_REPOSITORY", "%s must use the configured repository as it is: every add-on is a tag of one repository", n)
		}
	}
	for _, n := range []string{"publish", "promote", "promote-release"} {
		if !strings.Contains(text(job(n)), "ADDON_OCI_REPOSITORY: ${{ vars.ADDON_OCI_REPOSITORY }}") {
			add("P_REPOSITORY", "%s must read ADDON_OCI_REPOSITORY from the repository variable", n)
		}
		// A leg that is pushing or moving an alias must finish, and one
		// failing add-on must not stop another.
		st, _ := job(n)["strategy"].(map[string]any)
		if st["fail-fast"] != false {
			add("P_FAIL_FAST", "%s must set strategy.fail-fast: false", n)
		}
	}
	// The layouts of publish come from the legs of its own add-on only.
	{
		found := false
		pubSteps, _ := pub["steps"].([]any)
		for _, s := range pubSteps {
			st, _ := s.(map[string]any)
			if u, _ := st["uses"].(string); !strings.HasPrefix(u, "actions/download-artifact@") {
				continue
			}
			w, _ := st["with"].(map[string]any)
			found = true
			if pat := fmt.Sprint(w["pattern"]); pat != "layout-${{ matrix.addon }}-*" {
				add("P_ARTIFACTS", "publish must download only the layouts of its own add-on (layout-${{ matrix.addon }}-*), not %q", pat)
			}
		}
		if !found {
			add("P_ARTIFACTS", "publish does not download the platform layouts")
		}
	}
	// Promote moves an alias only to a well-formed digest.
	if t := text(pro); !strings.Contains(t, "sha256:????????????????????????????????????????????????????????????????)") || !strings.Contains(t, "missing or malformed") {
		add("P_DIGEST", "promote must refuse a digest that is missing or not sha256:<64 characters>")
	}
	if _, ok := job("publish")["outputs"]; ok {
		add("P_ORDER", "publish runs once for each add-on and must not hand a job output to promote; it uploads the digest as an artifact")
	}
	// Step order inside publish: merge, push, sign, verify.
	steps, _ := pub["steps"].([]any)
	index := map[string]int{}
	for i, s := range steps {
		st, _ := s.(map[string]any)
		if id, ok := st["id"].(string); ok {
			index[id] = i
		}
		if strings.Contains(text(st), "addonpkg promote") {
			add("P_ORDER", "publish must not move aliases; promote does after signing")
		}
	}
	last := -1
	for _, id := range []string{"merge", "push", "sign", "verify"} {
		i, ok := index[id]
		if !ok {
			add("P_ORDER", "publish has no step with id %s", id)
			continue
		}
		if i < last {
			add("P_ORDER", "step %s runs before an earlier stage of merge, push, sign, verify", id)
		}
		last = i
	}
	if i, ok := index["sign"]; ok {
		s := text(steps[i])
		for _, need := range []string{"cosign sign", "--new-bundle-format", "--registry-referrers-mode=oci-1-1", "@${DIGEST}"} {
			if !strings.Contains(s, need) {
				add("P_SIGNER", "sign step lacks %q", need)
			}
		}
	}
	if i, ok := index["verify"]; ok {
		s := text(steps[i])
		for _, need := range []string{"cosign verify", "--certificate-identity ", "--certificate-oidc-issuer ", SignerWorkflow, "--new-bundle-format"} {
			if !strings.Contains(s, need) {
				add("P_SIGNER", "verify step lacks %q", need)
			}
		}
		if strings.Contains(s, "identity-regexp") || strings.Contains(s, ".*") {
			add("P_SIGNER", "verify step must pin an exact identity, not a pattern")
		}
	}
	// Promote: the alias command, serialized per channel.
	if !strings.Contains(text(pro), "addonpkg promote") {
		add("P_ORDER", "promote job does not run addonpkg promote")
	}
	conc, _ := pro["concurrency"].(map[string]any)
	if !strings.Contains(fmt.Sprint(conc["group"]), "needs.plan.outputs.channel") || conc["cancel-in-progress"] != false {
		add("P_CONCURRENCY", "promote must serialize per channel with cancel-in-progress: false")
	}
	out = append(out, checkReleaseEvent(job, needs, text)...)
	conc, _ = pub["concurrency"].(map[string]any)
	if !strings.Contains(fmt.Sprint(conc["group"]), "needs.plan.outputs.immutable") || conc["cancel-in-progress"] != false {
		add("P_CONCURRENCY", "publish must serialize per immutable tag with cancel-in-progress: false")
	}
	// Plan fails closed on missing configuration.
	plan := text(job("plan"))
	for _, need := range []string{"scripts/addons/channel.sh", "addonpkg matrix", `-z "$ADDON_OCI_REPOSITORY"`, "has no enabled platform; refusing to publish"} {
		if !strings.Contains(plan, need) {
			add("P_FAIL_CLOSED", "plan job lacks %q", need)
		}
	}
	// Only the "no enabled platform" answer of the matrix command may drop an
	// add-on, and only on an event that publishes nothing. Any other error, such
	// as a missing or malformed platform file, fails the plan.
	if !regexp.MustCompile(`(?s)elif grep -q 'no enabled platform' "\$err"; then\s+if \[ "\$publish" = "true" \]; then\s+echo "add-on \$id has no enabled platform; refusing to publish" >&2\s+exit 1\s+fi\s+continue\s+else\s+.*?exit 1\s+fi`).MatchString(plan) {
		add("P_FAIL_CLOSED", "plan must exit 1 for an add-on without an enabled platform on a publishing event, skip it on others, and fail on any other matrix error")
	}
	// Checkout never takes code of a pull request head into a job that could
	// hold credentials, and never persists the token.
	for n, v := range jobs {
		j, _ := v.(map[string]any)
		steps, _ := j["steps"].([]any)
		for _, s := range steps {
			st, _ := s.(map[string]any)
			uses, _ := st["uses"].(string)
			if !strings.HasPrefix(uses, "actions/checkout@") {
				continue
			}
			w, _ := st["with"].(map[string]any)
			if strings.Contains(fmt.Sprint(w["ref"]), "pull_request.head") || strings.Contains(fmt.Sprint(w["ref"]), "head_ref") {
				add("P_CHECKOUT", "job %s checks out a pull request head", n)
			}
			if w["persist-credentials"] != false {
				add("P_CHECKOUT", "job %s must set persist-credentials: false", n)
			}
		}
	}
	return out
}

func cmdPolicy(args []string) error {
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	file := fs.String("workflow", ".github/workflows/addons-package.yml", "workflow file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	problems := checkWorkflow(b)
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	_, _ = fmt.Fprintf(stdout, "workflow-policy=passed\n")
	return nil
}

// checkReleaseEvent keeps builds on the tag push and gates both finalization
// paths on a public release with a successful catalog for that tag and SHA.
func checkReleaseEvent(job func(string) map[string]any, needs func(string) map[string]bool, text func(any) string) []string {
	var out []string
	add := func(code, format string, a ...any) { out = append(out, code+": "+fmt.Sprintf(format, a...)) }
	for _, n := range buildJobs {
		if !strings.Contains(fmt.Sprint(job(n)["if"]), "github.event_name != 'release'") {
			add("P_RELEASE_BUILD", "%s must not run on the release event: the tag push run builds and publishes a release once", n)
		}
	}
	// Both event orders enter the same resolver. A deferred resolver succeeds
	// with no run output; success alone must not authorize any writes.
	conditions := map[string]string{
		"tag-run":         `!cancelled() && !failure() && needs.plan.outputs.publish == 'true' && startsWith(github.ref, 'refs/tags/v') && ((github.event_name == 'push' && needs.catalog.result == 'success') || (github.event_name == 'release' && github.event.action == 'published' && !github.event.release.draft && github.event.release.tag_name == github.ref_name))`,
		"promote-release": `!cancelled() && !failure() && needs.plan.outputs.publish == 'true' && needs.tag-run.result == 'success' && needs.tag-run.outputs.run != ''`,
		"release-index":   `!cancelled() && !failure() && needs.tag-run.result == 'success' && needs.tag-run.outputs.run != '' && needs.promote-release.result == 'success'`,
	}
	for n, cond := range conditions {
		if strings.Join(strings.Fields(fmt.Sprint(job(n)["if"])), " ") != cond {
			add("P_RELEASE_GATE", "%s must enforce its finalization readiness condition", n)
		}
	}
	for n, deps := range map[string][]string{
		"tag-run": {"plan", "catalog"}, "catalog": {"publish", "sandbox-image"},
		"promote-release": {"plan", "tag-run"}, "release-index": {"plan", "tag-run", "promote-release"},
	} {
		for _, dep := range deps {
			if !needs(n)[dep] {
				add("P_RELEASE_GATE", "%s must need %s", n, dep)
			}
		}
	}
	for n, command := range map[string]string{"tag-run": "resolve", "release-index": "attach"} {
		if !strings.Contains(text(job(n)), "bash scripts/addons/finalize-release.sh "+command) {
			add("P_RELEASE_GATE", "%s must use the shared %s check", n, command)
		}
	}
	// Run discovery relies on this job being green only for a version tag,
	// not for a push to a branch with the same short name.
	if job("catalog")["if"] != "needs.plan.outputs.publish == 'true' && github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v')" {
		add("P_RELEASE_GATE", "catalog must render only on version tag pushes")
	}
	catalogLock, _ := job("release-index")["concurrency"].(map[string]any)
	if catalogLock["group"] != "addons-release-index-${{ github.ref }}" || catalogLock["cancel-in-progress"] != false || catalogLock["queue"] != "max" {
		add("P_CONCURRENCY", "catalog attachment must queue per tag across event types")
	}
	if strings.Contains(text(job("release-index")), "--clobber") {
		add("P_RELEASE_GATE", "catalog uploads must not replace an existing asset")
	}
	pr := job("promote-release")
	if c, ok := pr["continue-on-error"]; ok && fmt.Sprint(c) != "false" {
		add("P_TRUSTED_GATE", "promote-release must not set continue-on-error")
	}
	if p, _ := pr["permissions"].(map[string]any); p["id-token"] == "write" {
		add("P_SIGNER", "promote-release must not hold id-token: write")
	}
	if m, _ := pr["strategy"].(map[string]any); m == nil || !strings.Contains(text(m), "needs.plan.outputs.addons") {
		add("P_MATRIX", "promote-release must run once for each add-on of the plan")
	}
	if st, _ := pr["strategy"].(map[string]any); st["fail-fast"] != false {
		add("P_FAIL_FAST", "promote-release must set strategy.fail-fast: false")
	}
	conc, _ := pr["concurrency"].(map[string]any)
	if conc["group"] != "addons-promote-${{ matrix.addon }}-latest" || conc["cancel-in-progress"] != false || conc["queue"] != "max" {
		add("P_CONCURRENCY", "all stable alias decisions must queue under the same per-add-on lock")
	}
	t := text(pr)
	if !strings.Contains(t, "sha256:????????????????????????????????????????????????????????????????)") || !strings.Contains(t, "missing or malformed") {
		add("P_DIGEST", "promote-release must refuse a digest that is missing or not sha256:<64 characters>")
	}
	// The digest comes from the registry, checked and verified, never from an
	// artifact: the release event published nothing of its own.
	verified, promoted := -1, -1
	steps, _ := pr["steps"].([]any)
	for i, s := range steps {
		st, _ := s.(map[string]any)
		if u, _ := st["uses"].(string); strings.HasPrefix(u, "actions/download-artifact@") {
			add("P_ARTIFACTS", "promote-release must take the digest from the registry, not from an artifact")
		}
		r := fmt.Sprint(st["run"])
		if strings.Contains(r, "addonpkg verify-published") && verified < 0 {
			verified = i
			if st["id"] != "published" {
				add("P_DIGEST", "the verify-published step of promote-release must have the id published")
			}
			for _, need := range []string{"--version ", "--revision ", "--owner-repo ", "--config "} {
				if !strings.Contains(r, need) {
					add("P_SIGNER", "promote-release verify-published lacks %q", need)
				}
			}
		}
		if strings.Contains(r, "addonpkg promote") && promoted < 0 {
			promoted = i
			if !strings.Contains(r, "ALIASES=$(bash scripts/addons/finalize-release.sh aliases)") || !strings.Contains(r, `--alias "$alias"`) {
				add("P_RELEASE_GATE", "promote-release must recheck alias eligibility under its lock")
			}
			env, _ := st["env"].(map[string]any)
			if fmt.Sprint(env["DIGEST"]) != "${{ steps.published.outputs.digest }}" {
				add("P_DIGEST", "promote-release must promote the digest that verify-published printed (steps.published.outputs.digest), not %q", fmt.Sprint(env["DIGEST"]))
			}
		}
	}
	switch {
	case verified < 0:
		add("P_SIGNER", "promote-release must check the published index and its signature with addonpkg verify-published")
	case promoted < 0:
		add("P_ORDER", "promote-release job does not run addonpkg promote")
	case promoted < verified:
		add("P_ORDER", "promote-release moves an alias before it verified the published index")
	}
	return out
}
