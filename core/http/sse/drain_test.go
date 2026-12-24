// SPDX-License-Identifier: MIT

package sse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = It("closes an idle feed while draining ordinary requests on shutdown", func() {
	e := echo.New()
	events := make(chan int)
	e.GET("/events", func(c echo.Context) error {
		return Events(c, events, time.Minute, func(v int) (string, any) { return "event", v })
	})
	release := make(chan struct{})
	e.GET("/work", func(c echo.Context) error {
		c.Response().WriteHeader(http.StatusOK)
		c.Response().Flush()
		select {
		case <-c.Request().Context().Done():
			return nil
		case <-release:
			return c.String(http.StatusOK, "finished")
		}
	})
	srv := httptest.NewUnstartedServer(e)
	DrainOnShutdown(srv.Config)
	srv.Start()
	defer srv.Close()
	defer close(events)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	get := func(path string) io.ReadCloser {
		GinkgoHelper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
		Expect(err).NotTo(HaveOccurred())
		resp, err := srv.Client().Do(req)
		Expect(err).NotTo(HaveOccurred())
		return resp.Body
	}
	feed := get("/events")
	DeferCleanup(feed.Close)
	work := get("/work")
	DeferCleanup(work.Close)
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Config.Shutdown(ctx) }()
	_, err := io.ReadAll(feed)
	Expect(err).NotTo(HaveOccurred(), "idle feed held shutdown open")
	close(release)
	body, err := io.ReadAll(work)
	Expect(err).NotTo(HaveOccurred())
	Expect(string(body)).To(Equal("finished"))
	Expect(<-stopped).To(Succeed())
})
