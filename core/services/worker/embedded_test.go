package worker

import (
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The configuration of a worker inside a server", func() {
	settings := func() EmbeddedSettings {
		return EmbeddedSettings{
			FrontendURL:  "http://host.example:8080",
			JoinToken:    "ljt_x.y",
			NodeName:     "b",
			Root:         filepath.Join("data", "joined"),
			BackendsPath: filepath.Join("srv", "backends"),
		}
	}

	It("keeps the defaults of the flags of local-ai worker for what it does not set", func() {
		cfg, err := NewEmbeddedConfig(settings())
		Expect(err).ToNot(HaveOccurred())
		// Fields the server sets on purpose, apart from their flag default.
		chosen := map[string]bool{
			"ServeAddr": true, "HTTPAddr": true, "BackendsPath": true, "BackendsSystemPath": true,
			"BackendGalleries": true, "Galleries": true, "ModelsPath": true,
			"ShutdownAbortWait": true, "ShutdownRequestWait": true, "ShutdownTimeout": true,
			"ShutdownCacheFlushWait": true,
		}
		v := reflect.ValueOf(*cfg)
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			def, ok := f.Tag.Lookup("default")
			if !ok || chosen[f.Name] || strings.Contains(def, "${") {
				continue
			}
			got := fmt.Sprint(v.Field(i).Interface())
			if d, ok := v.Field(i).Interface().(time.Duration); ok {
				want, err := time.ParseDuration(def)
				Expect(err).ToNot(HaveOccurred())
				Expect(d).To(Equal(want), "field %s", f.Name)
				continue
			}
			if def == "" {
				def = fmt.Sprint(reflect.Zero(f.Type).Interface())
			}
			Expect(got).To(Equal(def), "field %s", f.Name)
		}
	})

	It("holds a tunnel only and listens on loopback, on free ports", func() {
		cfg, err := NewEmbeddedConfig(settings())
		Expect(err).ToNot(HaveOccurred())
		routes, err := cfg.routes()
		Expect(err).ToNot(HaveOccurred())
		Expect(routes).To(Equal([]Route{RouteTunnel}))
		Expect(cfg.hasRoutableAddress()).To(BeFalse())
		Expect(cfg.bindHost(false)).To(Equal(loopbackHost))
		for _, addr := range []string{cfg.ServeAddr, cfg.HTTPAddr} {
			host, _, err := net.SplitHostPort(addr)
			Expect(err).ToNot(HaveOccurred())
			Expect(host).To(Equal(loopbackHost))
		}
		Expect(cfg.validateFrontend()).To(Succeed())
		Expect(cfg.validateReclaim()).To(Succeed())
	})

	It("keeps its files under its own directory and uses the backends of the server", func() {
		cfg, err := NewEmbeddedConfig(settings())
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.dataDir()).To(Equal(filepath.Join("data", "joined", "data")))
		Expect(cfg.ModelsPath).To(Equal(filepath.Join("data", "joined", "models")))
		Expect(cfg.BackendsPath).To(Equal(filepath.Join("srv", "backends")))
	})

	It("passes the limits of the offer", func() {
		s := settings()
		s.MaxActiveBackends, s.VRAMBudget = 2, "60%"
		cfg, err := NewEmbeddedConfig(s)
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.MaxActiveBackends).To(Equal("2"))
		Expect(cfg.VRAMBudget).To(Equal("60%"))
		body := cfg.registrationBody()
		Expect(body).To(HaveKeyWithValue("vram_budget", "60%"))
		Expect(body).To(HaveKeyWithValue("max_active_backends", 2))
	})

	It("needs the URL of the instance and a directory", func() {
		s := settings()
		s.FrontendURL = ""
		_, err := NewEmbeddedConfig(s)
		Expect(err).To(HaveOccurred())
		s = settings()
		s.Root = ""
		_, err = NewEmbeddedConfig(s)
		Expect(err).To(HaveOccurred())
	})
})
