package routes_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/instancejoin"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeJoiner answers as the join manager does, with the checks of a link.
type fakeJoiner struct {
	joined   bool
	gotName  string
	gotOffer instancejoin.Offer
	self     string
}

func (f *fakeJoiner) Status() instancejoin.Status {
	if f.joined {
		return instancejoin.Status{State: instancejoin.StateConnected, URL: "http://host-a.example:8080"}
	}
	return instancejoin.Status{State: instancejoin.StateNone}
}

func (f *fakeJoiner) Check(_ context.Context, raw string) (instancejoin.Link, error) {
	l, err := instancejoin.ParseLink(raw)
	if err != nil {
		return l, err
	}
	if l.Expired(time.Now()) {
		return l, instancejoin.ErrExpired
	}
	if l.Instance == f.self {
		return l, fmt.Errorf("%w: the link leads to this instance itself", instancejoin.ErrLoop)
	}
	return l, nil
}

func (f *fakeJoiner) Join(ctx context.Context, raw, nodeName string, offer instancejoin.Offer) (instancejoin.Status, error) {
	if _, err := f.Check(ctx, raw); err != nil {
		return instancejoin.Status{}, err
	}
	if f.joined {
		return instancejoin.Status{}, instancejoin.ErrAlreadyJoined
	}
	f.joined, f.gotName, f.gotOffer = true, nodeName, offer
	return f.Status(), nil
}

func (f *fakeJoiner) SetOffer(offer instancejoin.Offer) (instancejoin.Status, error) {
	if !f.joined {
		return instancejoin.Status{}, instancejoin.ErrNotJoined
	}
	f.gotOffer = offer
	return f.Status(), nil
}

func (f *fakeJoiner) Leave() (instancejoin.Status, error) {
	if !f.joined {
		return instancejoin.Status{}, instancejoin.ErrNotJoined
	}
	f.joined = false
	return instancejoin.Status{State: instancejoin.StateLeft}, nil
}

var _ = Describe("The routes of Join another instance", func() {
	var (
		e      *echo.Echo
		joiner *fakeJoiner
		self   string
	)
	refuse := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error { return c.JSON(http.StatusForbidden, map[string]string{"error": "refused"}) }
	}
	allow := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	do := func(method, path, body string) *httptest.ResponseRecorder {
		GinkgoHelper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	linkTo := func(instance string, expires time.Time) string {
		return instancejoin.Link{
			URL: "http://host-a.example:8080", Token: "ljt_0123456789abcdef.secret",
			Expires: expires, Instance: instance,
		}.String()
	}
	joinBody := func(link string) string {
		return `{"link":"` + link + `","node_name":"b","offer":{"enabled":true,"max_loads":2,"memory_percent":50}}`
	}

	BeforeEach(func() {
		self = uuid.NewString()
		joiner = &fakeJoiner{self: self}
		e = echo.New()
	})

	It("answers 503 on an instance that cannot join", func() {
		routes.RegisterInstanceJoinRoutes(e, allow, routes.InstanceJoinRoutes{})
		for _, r := range [][2]string{{"GET", "/api/instance-join"}, {"POST", "/api/instance-join"}, {"POST", "/api/instance-join/preview"}, {"PUT", "/api/instance-join/offer"}, {"DELETE", "/api/instance-join"}} {
			Expect(do(r[0], r[1], `{}`).Code).To(Equal(http.StatusServiceUnavailable), r[1])
		}
	})

	It("is for administrators only", func() {
		routes.RegisterInstanceJoinRoutes(e, refuse, routes.InstanceJoinRoutes{Joiner: joiner})
		Expect(do("GET", "/api/instance-join", "").Code).To(Equal(http.StatusForbidden))
		Expect(do("POST", "/api/instance-join", joinBody(linkTo(uuid.NewString(), time.Now().Add(time.Minute)))).Code).To(Equal(http.StatusForbidden))
		Expect(joiner.joined).To(BeFalse())
	})

	It("lets only this machine change the join when authentication is off, and still shows the state", func() {
		routes.RegisterInstanceJoinRoutes(e, allow, routes.InstanceJoinRoutes{Joiner: joiner, LocalOnly: refuse})
		Expect(do("GET", "/api/instance-join", "").Code).To(Equal(http.StatusOK))
		link := linkTo(uuid.NewString(), time.Now().Add(time.Minute))
		Expect(do("POST", "/api/instance-join/preview", `{"link":"`+link+`"}`).Code).To(Equal(http.StatusForbidden))
		Expect(do("POST", "/api/instance-join", joinBody(link)).Code).To(Equal(http.StatusForbidden))
		Expect(do("PUT", "/api/instance-join/offer", `{"enabled":false}`).Code).To(Equal(http.StatusForbidden))
		Expect(do("DELETE", "/api/instance-join", "").Code).To(Equal(http.StatusForbidden))
		Expect(joiner.joined).To(BeFalse())
	})

	It("previews a link, joins with the chosen offer, and never answers with the token", func() {
		routes.RegisterInstanceJoinRoutes(e, allow, routes.InstanceJoinRoutes{Joiner: joiner, NodeName: func() string { return "machine-b" }})
		link := linkTo(uuid.NewString(), time.Now().Add(time.Minute))

		rec := do("POST", "/api/instance-join/preview", `{"link":"`+link+`"}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring(`"url":"http://host-a.example:8080"`))
		Expect(rec.Body.String()).To(ContainSubstring(`"node_name":"machine-b"`))
		Expect(rec.Body.String()).To(ContainSubstring(`"loopback":false`))
		Expect(rec.Body.String()).ToNot(ContainSubstring("ljt_"))

		rec = do("POST", "/api/instance-join", `{"link":"`+link+`"}`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest), "a join with no offer chosen")
		Expect(rec.Body.String()).To(ContainSubstring("choose what this instance offers"))
		rec = do("POST", "/api/instance-join", `{"link":"`+link+`","offer":{"enabled":true,"memory_percent":120}}`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))

		rec = do("POST", "/api/instance-join", joinBody(link))
		Expect(rec.Code).To(Equal(http.StatusAccepted), rec.Body.String())
		Expect(rec.Body.String()).ToNot(ContainSubstring("ljt_"))
		Expect(joiner.gotName).To(Equal("b"))
		Expect(joiner.gotOffer).To(Equal(instancejoin.Offer{Enabled: true, MaxLoads: 2, MemoryPercent: 50}))

		Expect(do("POST", "/api/instance-join", joinBody(link)).Code).To(Equal(http.StatusConflict))
		Expect(do("GET", "/api/instance-join", "").Body.String()).ToNot(ContainSubstring("ljt_"))

		Expect(do("PUT", "/api/instance-join/offer", `{"enabled":false}`).Code).To(Equal(http.StatusOK))
		Expect(joiner.gotOffer.Enabled).To(BeFalse())
		Expect(do("DELETE", "/api/instance-join", "").Code).To(Equal(http.StatusOK))
		Expect(do("DELETE", "/api/instance-join", "").Code).To(Equal(http.StatusNotFound))
		Expect(do("PUT", "/api/instance-join/offer", `{"enabled":true}`).Code).To(Equal(http.StatusNotFound))
	})

	It("refuses a link that is not one, that expired or that makes a loop", func() {
		routes.RegisterInstanceJoinRoutes(e, allow, routes.InstanceJoinRoutes{Joiner: joiner})
		Expect(do("POST", "/api/instance-join/preview", `{"link":"http://host-a.example"}`).Code).To(Equal(http.StatusBadRequest))
		rec := do("POST", "/api/instance-join", joinBody(linkTo(uuid.NewString(), time.Now().Add(-time.Minute))))
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(ContainSubstring("expired"))
		rec = do("POST", "/api/instance-join", joinBody(linkTo(self, time.Now().Add(time.Minute))))
		Expect(rec.Code).To(Equal(http.StatusConflict))
		Expect(rec.Body.String()).To(ContainSubstring("this instance itself"))
		Expect(rec.Body.String()).ToNot(ContainSubstring("ljt_"))
		Expect(joiner.joined).To(BeFalse())
	})
})
