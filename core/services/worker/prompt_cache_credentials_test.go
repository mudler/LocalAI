package worker

import (
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The configuration of a worker", func() {
	// With them a worker could read the cached prompts of every user. It needs
	// only the presigned URLs that a frontend gives it.
	It("has no place for the credentials of the prompt cache bucket", func() {
		t := reflect.TypeFor[Config]()
		for i := range t.NumField() {
			Expect(t.Field(i).Tag.Get("env")).NotTo(ContainSubstring("PROMPT_CACHE_STORAGE"), t.Field(i).Name)
		}
	})
})
