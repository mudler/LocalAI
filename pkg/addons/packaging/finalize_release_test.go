// SPDX-License-Identifier: MIT
package packaging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Model GitHub's read endpoints and create-only asset endpoint, not the
// finalizer's decisions. No token, checkout credentials or network required.
const finalizerGH = `#!/bin/bash
set -eu
[[ $1 == api ]]
case " $* " in
*'/releases/tags/'*)
 case "$PUBLIC" in absent) echo '(HTTP 404)' >&2; exit 1;; error) echo '(HTTP 403)' >&2; exit 1;; esac
 jq -n --argjson draft "$DRAFT" '{id:71,tag_name:"v1.2.3",published_at:"now",draft:$draft}';;
*'/git/ref/tags/'*) jq -n --arg sha "$TAG_SHA" '{type:"commit",sha:$sha}';;
*'/actions/workflows/addons-package.yml/runs'*)
 jq -n --arg sha "$SHA" '{workflow_runs:[{id:1,event:"pull_request",head_branch:"v1.2.3",head_sha:$sha},{id:2,event:"push",head_branch:"other",head_sha:$sha},{id:3,event:"push",head_branch:"v1.2.3",head_sha:"other"},{id:4,event:"push",head_branch:"v1.2.3",head_sha:$sha}]}';;
*'/actions/runs/4/jobs?'*) jq -n --arg status "$CATALOG" '{jobs:[{name:"render the release catalog",conclusion:$status}]}';;
*'/releases/latest'*) jq -n --argjson id "$LATEST" --argjson pre "$PRE" '{id:$id,prerelease:$pre}';;
*'/releases/71/assets?per_page='*) if [[ -f asset ]]; then echo '[{"name":"addons-index.yaml","id":42}]'; else echo '[]'; fi;;
*'/releases/assets/42'*) cat asset;;
*'/releases/71/assets?name=addons-index.yaml'*) [[ " $* " == *' -X POST '* && " $* " == *' --input index/addons-index.yaml '* && ! -f asset ]]; cp index/addons-index.yaml asset; echo post >> writes;;
*) echo "unexpected gh args: $*" >&2; exit 2;;
esac
`

var _ = Describe("release finalization", func() {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	var dir, helper string
	var env map[string]string
	write := func(name, data string) {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(data), 0755)).To(Succeed())
	}
	read := func(name string) string {
		GinkgoHelper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		Expect(err).NotTo(HaveOccurred())
		return string(data)
	}
	run := func(command string) (string, error) {
		GinkgoHelper()
		cmd := exec.Command("bash", helper, command)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "GH_REPO=example/test", "TAG=v1.2.3", "SHA=" + sha, "GITHUB_REF=refs/tags/v1.2.3", "GITHUB_RUN_ID=4", "GITHUB_OUTPUT=" + filepath.Join(dir, "out"), "RELEASE_ID=71"}
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		b, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	success := func(command string) string {
		GinkgoHelper()
		out, err := run(command)
		Expect(err).NotTo(HaveOccurred(), out)
		return out
	}
	BeforeEach(func() {
		// The finalizer runs only on Linux runners, where bash is 4.4 or newer
		// and has inherit_errexit. macOS ships bash 3.2, which does not.
		if err := exec.Command("bash", "-c", "shopt -s inherit_errexit").Run(); err != nil {
			Skip("this bash has no inherit_errexit; the finalizer runs on Linux runners only")
		}
		dir = GinkgoT().TempDir()
		var err error
		helper, err = filepath.Abs("../../../scripts/addons/finalize-release.sh")
		Expect(err).NotTo(HaveOccurred())
		env = map[string]string{"PUBLIC": "public", "TAG_SHA": sha, "DRAFT": "false", "PRE": "false", "LATEST": "71", "CATALOG": "success", "GITHUB_EVENT_NAME": "release"}
		write("gh", finalizerGH)
		write("out", "")
		Expect(os.MkdirAll(filepath.Join(dir, "scripts/addons"), 0755)).To(Succeed())
		write("scripts/addons/channel.sh", `test "$*" = "--event release --ref $GITHUB_REF --sha $SHA" || exit 1
 echo aliases=latest`)
	})
	It("defers an early publication and finalizes from the tag catalog on retry", func() {
		env["CATALOG"] = "failure"
		success("resolve")
		Expect(read("out")).To(BeEmpty())
		env["GITHUB_EVENT_NAME"] = "push"
		success("resolve")
		Expect(read("out")).To(Equal("run=4\nrelease_id=71\n"))
	})
	It("defers a tag without a public release and selects its exact catalog on publication", func() {
		env["GITHUB_EVENT_NAME"] = "push"
		env["PUBLIC"] = "absent"
		success("resolve")
		env["PUBLIC"] = "public"
		env["DRAFT"] = "true"
		success("resolve")
		Expect(read("out")).To(BeEmpty())
		env["DRAFT"] = "false"
		env["GITHUB_EVENT_NAME"] = "release"
		success("resolve")
		Expect(read("out")).To(Equal("run=4\nrelease_id=71\n"))
	})
	It("fails closed on release API errors and moved tags", func() {
		env["PUBLIC"] = "error"
		_, err := run("resolve")
		Expect(err).To(HaveOccurred())
		env["PUBLIC"] = "public"
		env["TAG_SHA"] = strings.Repeat("f", 40)
		_, err = run("resolve")
		Expect(err).To(HaveOccurred())
		Expect(read("out")).To(BeEmpty())
	})
	It("selects aliases only for the current latest stable release", func() {
		Expect(success("aliases")).To(Equal("latest"))
		env["LATEST"] = "72"
		Expect(success("aliases")).To(BeEmpty())
		env["LATEST"] = "71"
		env["PRE"] = "true"
		Expect(success("aliases")).To(BeEmpty())
	})
	It("creates a catalog once, accepts identical retries and refuses conflicting bytes", func() {
		Expect(os.Mkdir(filepath.Join(dir, "index"), 0755)).To(Succeed())
		write("index/addons-index.yaml", "original\n")
		success("attach")
		success("attach")
		write("index/addons-index.yaml", "different\n")
		_, err := run("attach")
		Expect(err).To(HaveOccurred())
		Expect(read("asset")).To(Equal("original\n"))
		Expect(read("writes")).To(Equal("post\n"))
	})
})
