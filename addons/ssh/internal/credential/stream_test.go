package credential_test

import (
	"bytes"
	"github.com/mudler/LocalAI/addons/ssh/internal/credential"
	"strings"
	"testing"
)

func TestStreamMatchesScrubAcrossBoundaries(t *testing.T) {
	c, e := credential.Parse("alice:fixture-pass")
	if e != nil {
		t.Fatal(e)
	}
	raw := strings.Repeat("€", 1364) + "alice:fixture-pass\xff\xff\xff日本fixture-pass"
	want := c.Scrub(strings.ToValidUTF8(raw, "�"))
	for _, step := range []int{1, 2, 7, 4095, 4096} {
		var dst bytes.Buffer
		w := c.Stream(&dst)
		for i := 0; i < len(raw); i += step {
			_, e := w.Write([]byte(raw[i:min(i+step, len(raw))]))
			if e != nil {
				t.Fatal(e)
			}
		}
		if e := w.Close(); e != nil || dst.String() != want {
			t.Fatalf("chunk size %d did not preserve the text contract", step)
		}
	}
}
