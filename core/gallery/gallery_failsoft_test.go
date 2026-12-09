package gallery

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
)

const failSoftSecret = "s3cr3t-token"

// failSoftServer serves two good indexes and answers 404 on anything else.
func failSoftServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.yaml":
			_, _ = w.Write([]byte("- name: from-a\n  overrides:\n    backend: llama-cpp\n"))
		case "/c.yaml":
			_, _ = w.Write([]byte("- name: from-c\n  overrides:\n    backend: llama-cpp\n"))
		case "/backends-a.yaml":
			_, _ = w.Write([]byte("- name: backend-a\n  capabilities:\n    default: backend-a-cpu\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func failSoftState(t *testing.T) *system.SystemState {
	t.Helper()
	dir := t.TempDir()
	st, err := system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(dir), system.WithBackendSystemPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestModelListingSkipsOneFailingSource(t *testing.T) {
	srv := failSoftServer(t)
	st := failSoftState(t)
	galleries := []config.Gallery{
		{Name: "alpha", URL: srv.URL + "/a.yaml"},
		{Name: "broken", URL: srv.URL + "/broken.yaml?token=" + failSoftSecret},
		{Name: "gamma", URL: srv.URL + "/c.yaml"},
	}
	models, failures, err := AvailableGalleryModels(galleries, st)
	if err != nil {
		t.Fatalf("one failing source must not fail the listing: %v", err)
	}
	got := galleryModelNames(models)
	if len(got) != 2 {
		t.Fatalf("want the two good sources, got %v", got)
	}
	if len(failures) != 1 || failures[0].Name != "broken" {
		t.Fatalf("want one failure named broken, got %+v", failures)
	}
	for _, s := range []string{failures[0].Reason, failures[0].Name} {
		if strings.Contains(s, failSoftSecret) || strings.Contains(s, "http") || strings.Contains(s, "?") {
			t.Errorf("failure leaks the url: %q", s)
		}
	}
	if failures[0].Reason == "" {
		t.Error("the failure has no reason")
	}
}

func TestModelListingFailsWhenEverySourceFails(t *testing.T) {
	srv := failSoftServer(t)
	st := failSoftState(t)
	galleries := []config.Gallery{
		{Name: "one", URL: srv.URL + "/x.yaml?token=" + failSoftSecret},
		{Name: "two", URL: srv.URL + "/y.yaml"},
	}
	models, failures, err := AvailableGalleryModels(galleries, st)
	if err == nil {
		t.Fatal("every source failed and the listing returned no error")
	}
	if len(models) != 0 || len(failures) != 2 {
		t.Errorf("models=%d failures=%+v", len(models), failures)
	}
	if strings.Contains(err.Error(), failSoftSecret) || strings.Contains(err.Error(), "http") {
		t.Errorf("the error leaks the url: %v", err)
	}
}

func TestModelListingWithoutSourcesIsEmptyNotAnError(t *testing.T) {
	if _, _, err := AvailableGalleryModels(nil, failSoftState(t)); err != nil {
		t.Fatal(err)
	}
}

func TestModelListingStillDropsOneUnusableEntry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("- name: good\n  overrides:\n    backend: llama-cpp\n- name: bad\n  url: \"../../escape.yaml\"\n"))
	}))
	t.Cleanup(srv.Close)
	models, failures, err := AvailableGalleryModels([]config.Gallery{{Name: "mixed", URL: srv.URL + "/index.yaml"}}, failSoftState(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Errorf("an unusable entry is not a failed source: %+v", failures)
	}
	if got := galleryModelNames(models); len(got) != 1 || got[0] != "good" {
		t.Errorf("want only the good entry, got %v", got)
	}
}

func TestBackendListingSkipsOneFailingSource(t *testing.T) {
	srv := failSoftServer(t)
	st := failSoftState(t)
	galleries := []config.Gallery{
		{Name: "broken", URL: srv.URL + "/nope.yaml?token=" + failSoftSecret},
		{Name: "alpha", URL: srv.URL + "/backends-a.yaml"},
	}
	backends, failures, err := AvailableBackendsUnfiltered(galleries, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(backends) != 1 || backends[0].Name != "backend-a" {
		t.Errorf("want backend-a, got %v", backends)
	}
	if len(failures) != 1 || failures[0].Name != "broken" || strings.Contains(failures[0].Reason, failSoftSecret) {
		t.Errorf("failures: %+v", failures)
	}
	if _, _, err := AvailableBackendsUnfiltered(galleries[:1], st); err == nil {
		t.Error("a single failing source must still be an error")
	}
}

func TestCachedListingCarriesFailuresAndErrors(t *testing.T) {
	srv := failSoftServer(t)
	st := failSoftState(t)
	ResetGalleryModelCache()
	t.Cleanup(ResetGalleryModelCache)
	galleries := []config.Gallery{
		{Name: "alpha", URL: srv.URL + "/a.yaml"},
		{Name: "broken", URL: srv.URL + "/broken.yaml"},
	}
	for i := 0; i < 2; i++ { // cold load, then the cached path
		models, failures, err := AvailableGalleryModelsCached(galleries, st)
		if err != nil || len(models) != 1 || len(failures) != 1 || failures[0].Name != "broken" {
			t.Fatalf("call %d: models=%v failures=%+v err=%v", i, galleryModelNames(models), failures, err)
		}
	}

	ResetGalleryModelCache()
	if _, _, err := AvailableGalleryModelsCached(galleries[1:], st); err == nil {
		t.Error("the cached variant must return the error when every source failed")
	}
}

// A background refresh that loses one source must keep that source's previous
// models: dropping them would hide them for the whole refresh interval and
// invalidate the estimate caches for a blip.
func TestPartialRefreshKeepsThePreviousModelsOfAFailedSource(t *testing.T) {
	var aDown atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/a.yaml" && !aDown.Load():
			_, _ = w.Write([]byte("- name: from-a\n  overrides:\n    backend: llama-cpp\n"))
		case r.URL.Path == "/c.yaml":
			_, _ = w.Write([]byte("- name: from-c\n  overrides:\n    backend: llama-cpp\n"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	st := failSoftState(t)
	orig := GalleryRefreshInterval
	GalleryRefreshInterval = 0
	ResetGalleryModelCache()
	t.Cleanup(func() { GalleryRefreshInterval = orig; ResetGalleryModelCache() })
	galleries := []config.Gallery{{Name: "alpha", URL: srv.URL + "/a.yaml"}, {Name: "gamma", URL: srv.URL + "/c.yaml"}}

	if models, _, err := AvailableGalleryModelsCached(galleries, st); err != nil || len(models) != 2 {
		t.Fatalf("cold load: %v %v", galleryModelNames(models), err)
	}
	aDown.Store(true)
	ForgetGalleryIndexes()
	// The same source, now at an address with no copy on disk to fall back to.
	galleries[0].URL = srv.URL + "/a-moved.yaml"
	genBefore := GalleryGeneration()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		models, failures, _ := AvailableGalleryModelsCached(galleries, st)
		if len(failures) == 1 {
			if len(models) != 2 {
				t.Fatalf("a failed source lost its previous models: %v", galleryModelNames(models))
			}
			if failures[0].Name != "alpha" {
				t.Fatalf("failures: %+v", failures)
			}
			if GalleryGeneration() != genBefore {
				t.Error("a partial refresh must not invalidate the caches")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the refresh never reported the failed source")
}

// The update check and the upgrade paths must not read a partial listing as
// "this entry is gone", so they use a listing that fails on any failed source.
func TestCompleteListingsFailOnAnyFailedSource(t *testing.T) {
	srv := failSoftServer(t)
	st := failSoftState(t)
	good := config.Gallery{Name: "alpha", URL: srv.URL + "/a.yaml"}
	bad := config.Gallery{Name: "broken", URL: srv.URL + "/broken.yaml?token=" + failSoftSecret}

	if _, err := AvailableGalleryModelsComplete([]config.Gallery{good, bad}, st); err == nil || !strings.Contains(err.Error(), "broken") || strings.Contains(err.Error(), failSoftSecret) {
		t.Errorf("models: want an error naming the source, got %v", err)
	}
	if _, err := AvailableGalleryModelsComplete([]config.Gallery{good}, st); err != nil {
		t.Errorf("models, all readable: %v", err)
	}
	bgood := config.Gallery{Name: "alpha", URL: srv.URL + "/backends-a.yaml"}
	if _, err := AvailableBackendsUnfilteredComplete([]config.Gallery{bgood, bad}, st); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("backends: want an error naming the source, got %v", err)
	}
	if _, err := AvailableBackendsUnfilteredComplete([]config.Gallery{bgood}, st); err != nil {
		t.Errorf("backends, all readable: %v", err)
	}
}

func TestFailureReasonIgnoresDigitsThatAreNotAStatus(t *testing.T) {
	if got := safeFailureReason(errors.New("read x: unexpected value 14043")); got != "could not be fetched" {
		t.Errorf("got %q", got)
	}
	if got := safeFailureReason(errors.New("invalid status code 404")); got != "not found" {
		t.Errorf("got %q", got)
	}
}
