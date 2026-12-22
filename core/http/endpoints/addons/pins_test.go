// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/builtin"
	"github.com/mudler/LocalAI/core/services/addons/pins"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// No page is built in today, so these tests make up two built-in pages to check
// how the routes filter and keep pins.
func madeUpPages() {
	DeferCleanup(builtin.SetCatalogForTest([]builtin.Entry{
		{ID: "guide", Kind: builtin.KindPage, TitleKey: "items.chat", Icon: "chat", MainPath: "/app/chat"},
		{ID: "help", Kind: builtin.KindPage, TitleKey: "items.models", Icon: "boxes", MainPath: "/app/models"},
	}))
}

func pinsApp(withPins bool) *echo.Echo {
	madeUpPages()
	store, err := pins.NewFileStore("")
	Expect(err).ToNot(HaveOccurred())
	if withPins {
		err := store.Replace(context.Background(), auth.AddonLocalOwnerID, []string{"guide", "help"})
		Expect(err).ToNot(HaveOccurred())
	}
	svc := &pins.Service{Store: store}
	e := echo.New()
	e.GET("/api/addons/pins", GetPins(nil, nil, svc))
	e.PUT("/api/addons/pins", PutPins(nil, nil, svc))
	return e
}

func call(e *echo.Echo, method, body string) (int, []string) {
	return callPath(e, method, "/api/addons/pins", body)
}

func callPath(e *echo.Echo, method, path, body string) (int, []string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var out []string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

var _ = Describe("the pins routes", func() {
	It("gives no pins to an account created after the upgrade", func() {
		e := pinsApp(false)
		code, got := call(e, http.MethodGet, "")
		Expect(code).To(Equal(200), "no pins were explicitly saved for this account")
		Expect(got).To(BeEmpty())
	})

	It("round-trips pins for the local owner", func() {
		e := pinsApp(true)
		code, got := call(e, http.MethodGet, "")
		Expect(code).To(Equal(200))
		Expect(got).To(Equal([]string{"guide", "help"}), "explicit saved pins")
		code, got = call(e, http.MethodPut, `["help","guide"]`)
		Expect(code).To(Equal(200))
		Expect(got).To(HaveLen(2))
		Expect(got[0]).To(Equal("help"), "put")
		_, got = call(e, http.MethodGet, "")
		Expect(got).To(HaveLen(2))
		Expect(got[0]).To(Equal("help"), "round trip")
	})

	It("drops IDs the caller cannot see", func() {
		e := pinsApp(false)
		_, got := call(e, http.MethodPut, `["guide","not-installed"]`)
		Expect(got).To(Equal([]string{"guide"}), "an unknown id must be dropped without a hint")
	})

	DescribeTable("rejects a body that is not a list of strings",
		func(body string) {
			e := pinsApp(false)
			code, _ := call(e, http.MethodPut, body)
			Expect(code).To(Equal(400), "body %q", body)
		},
		Entry("an object", `{"a":1}`),
		Entry("numbers", `[1,2]`),
		Entry("not JSON", `not json`),
		Entry("empty", ``),
		Entry("null", `null`),
	)

	It("rejects a list over the hard limit", func() {
		e := pinsApp(false)
		items := make([]string, pins.HardLimit+1)
		for i := range items {
			items[i] = `"guide"`
		}
		code, _ := call(e, http.MethodPut, "["+strings.Join(items, ",")+"]")
		Expect(code).To(Equal(400))
	})

	It("does not show Studio and Talk as pins without the add-ons", func() {
		// Studio and Talk are packaged add-ons: the routes list them only for a
		// caller whose owner lists them as installed, never as built-in pages.
		e := pinsApp(false)
		_, got := call(e, http.MethodPut, `["studio","talk","guide"]`)
		Expect(got).To(Equal([]string{"guide"}), "studio and talk are not built in, so they are dropped")
	})
})

var _ = Describe("the admin pin and dismissal routes", func() {
	var e *echo.Echo

	BeforeEach(func() {
		madeUpPages()
		store, err := pins.NewFileStore("")
		Expect(err).ToNot(HaveOccurred())
		svc := &pins.Service{Store: store}
		e = echo.New()
		e.GET("/api/addons/pins", GetPins(nil, nil, svc))
		e.PUT("/api/addons/pins", PutPins(nil, nil, svc))
		e.GET("/api/addons/pins/global", GetGlobalPins(nil, nil, svc))
		e.PUT("/api/addons/pins/global", PutGlobalPins(nil, nil, svc))
		e.GET("/api/addons/pins/dismissed", GetDismissedPins(nil, nil, svc))
		e.PUT("/api/addons/pins/dismissed", PutDismissedPins(nil, nil, svc))
	})

	DescribeTable("keeps each list apart from the person's own pins",
		func(path string) {
			code, got := callPath(e, http.MethodPut, path, `["help","nope"]`)
			Expect(code).To(Equal(200))
			Expect(got).To(Equal([]string{"help"}))
			_, got = callPath(e, http.MethodGet, path, "")
			Expect(got).To(Equal([]string{"help"}))
			_, got = call(e, http.MethodGet, "")
			Expect(got).To(BeEmpty())
			_, got = call(e, http.MethodPut, `["guide"]`)
			Expect(got).To(Equal([]string{"guide"}))
			_, got = callPath(e, http.MethodGet, path, "")
			Expect(got).To(Equal([]string{"help"}), "an own save must not touch this list")
			code, _ = callPath(e, http.MethodPut, path, `{"a":1}`)
			Expect(code).To(Equal(400))
		},
		Entry("admin pins", "/api/addons/pins/global"),
		Entry("dismissals", "/api/addons/pins/dismissed"),
	)

	It("refuses more than eight admin pins", func() {
		items := strings.Repeat(`"guide",`, pins.GlobalLimit) + `"help"`
		code, _ := callPath(e, http.MethodPut, "/api/addons/pins/global", "["+items+"]")
		Expect(code).To(Equal(400))
	})
})
