package galleryop

import (
	"testing"

	"github.com/mudler/LocalAI/core/config"
)

// A warning added while an operation runs must survive the progress updates
// that replace its status, and reach the history record.
func TestWarningsSurviveStatusUpdates(t *testing.T) {
	g := NewGalleryService(&config.ApplicationConfig{}, nil)
	g.UpdateStatus("job", &OpStatus{Message: "processing"})
	g.AddWarning("job", "GGUF scan: x.gguf is SUSPICIOUS")
	g.UpdateStatus("job", &OpStatus{Message: "still going", Progress: 50})
	g.UpdateStatus("job", &OpStatus{Processed: true, Message: MessageCompleted, Progress: 100})

	st := g.GetStatus("job")
	if st == nil || len(st.Warnings) != 1 || st.Warnings[0] != "GGUF scan: x.gguf is SUSPICIOUS" {
		t.Fatalf("warnings lost: %+v", st)
	}
	// A finished operation takes no more.
	g.AddWarning("job", "late")
	if got := g.GetStatus("job"); len(got.Warnings) != 1 {
		t.Fatalf("finished op accepted a warning: %v", got.Warnings)
	}
	g.AddWarning("nope", "ignored")
}
