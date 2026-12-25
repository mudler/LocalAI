// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Chats file content revalidation", func() {
	var s *studioServer
	BeforeEach(func() { s = newStudioServer() })

	get := func(user, path, ifNoneMatch string) *httptest.ResponseRecorder {
		req := s.request(user, http.MethodGet, "/api/chats/files/content?inline=1&path="+q(path), nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}

	It("answers 304 while the file is unchanged and 200 once it is replaced", func() {
		Expect(s.putFile("alice", "/bg.png", "old picture").Code).To(Equal(http.StatusOK))
		first := get("alice", "/bg.png", "")
		Expect(first.Code).To(Equal(http.StatusOK))
		tag := first.Header().Get("ETag")
		Expect(tag).To(MatchRegexp(`^"[^"]+"$`))
		Expect(first.Header().Get("Cache-Control")).To(Equal("private, no-cache"))

		again := get("alice", "/bg.png", tag)
		Expect(again.Code).To(Equal(http.StatusNotModified))
		Expect(again.Body.Len()).To(BeZero())
		Expect(again.Header().Get("ETag")).To(Equal(tag))
		Expect(again.Header().Get("Cache-Control")).To(Equal("private, no-cache"))

		Expect(s.raw("alice", http.MethodPut, "/api/chats/files/content?path="+q("/bg.png")+"&overwrite=1", "application/octet-stream", strings.NewReader("new picture")).Code).To(Equal(http.StatusOK))
		replaced := get("alice", "/bg.png", tag)
		Expect(replaced.Code).To(Equal(http.StatusOK))
		Expect(replaced.Body.String()).To(Equal("new picture"))
		Expect(replaced.Header().Get("ETag")).NotTo(Or(BeEmpty(), Equal(tag)))
	})

	It("does not let another user revalidate a copy of the file", func() {
		Expect(s.putFile("alice", "/bg.png", "picture of alice").Code).To(Equal(http.StatusOK))
		tag := get("alice", "/bg.png", "").Header().Get("ETag")

		other := get("bob", "/bg.png", tag)
		Expect(other.Code).To(Equal(http.StatusNotFound))
		Expect(other.Body.String()).NotTo(ContainSubstring("picture of alice"))
		Expect(other.Header().Get("ETag")).To(BeEmpty())

		// The same address in the home of bob is the file of bob.
		Expect(s.putFile("bob", "/bg.png", "picture of bob").Code).To(Equal(http.StatusOK))
		own := get("bob", "/bg.png", tag)
		Expect(own.Code).To(Equal(http.StatusOK))
		Expect(own.Body.String()).To(Equal("picture of bob"))

		Expect(get("", "/bg.png", tag).Code).To(Equal(http.StatusUnauthorized))
	})

	It("checks the permission and the file again before it answers 304", func() {
		Expect(s.putFile("alice", "/bg.png", "picture").Code).To(Equal(http.StatusOK))
		tag := get("alice", "/bg.png", "").Header().Get("ETag")

		Expect(auth.UpdateUserPermissions(s.db, "alice", auth.PermissionMap{auth.FeatureChats: false})).To(Succeed())
		Expect(get("alice", "/bg.png", tag).Code).To(Equal(http.StatusForbidden))
		Expect(auth.UpdateUserPermissions(s.db, "alice", auth.PermissionMap{auth.FeatureChats: true})).To(Succeed())

		Expect(s.do("alice", http.MethodDelete, "/api/chats/files?path="+q("/bg.png"), nil).Code).To(BeNumerically("<", 300))
		Expect(get("alice", "/bg.png", tag).Code).To(Equal(http.StatusNotFound))
	})
})
