package main

// Started internally by LocalAI - one gRPC server per loaded model.

import (
	"flag"
	"fmt"
	"os"
	"runtime"

	"github.com/ebitengine/purego"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
)

var addr = flag.String("addr", "localhost:50051", "the address to connect to")

// apiVersion is the tinyasr_version() these bindings were written for. Upstream
// changes signatures between versions, so another one is refused rather than
// called with the wrong arguments.
const apiVersion = 10

func loadLibrary(path string) error {
	lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("tinyasr: dlopen %q: %w", path, err)
	}
	for _, f := range []struct {
		ptr  any
		name string
	}{
		{&cVersion, "tinyasr_version"},
		{&cLoad, "tinyasr_load"},
		{&cFree, "tinyasr_free"},
		{&cSetThreads, "tinyasr_set_threads"},
		{&cLangCount, "tinyasr_lang_count"},
		{&cLang, "tinyasr_lang"},
		{&cSessionNew, "tinyasr_session_new"},
		{&cSessionPush, "tinyasr_session_push"},
		{&cSessionFinish, "tinyasr_session_finish"},
		{&cSessionFree, "tinyasr_session_free"},
		{&cFileNew, "tinyasr_file_new"},
		{&cFilePush, "tinyasr_file_push"},
		{&cFileFinish, "tinyasr_file_finish"},
		{&cFileNext, "tinyasr_file_next"},
		{&cFileLang, "tinyasr_file_lang"},
		{&cFileFree, "tinyasr_file_free"},
	} {
		purego.RegisterLibFunc(f.ptr, lib, f.name)
	}
	if v := cVersion(); v != apiVersion {
		return fmt.Errorf("tinyasr: library API version %d, this backend needs %d", v, apiVersion)
	}
	return nil
}

func main() {
	libName := os.Getenv("TINYASR_LIBRARY")
	if libName == "" {
		if runtime.GOOS == "darwin" {
			libName = "libtinyasr.dylib"
		} else {
			libName = "libtinyasr.so"
		}
	}
	if err := loadLibrary(libName); err != nil {
		panic(err)
	}

	flag.Parse()

	if err := grpc.StartServer(*addr, &TinyASR{}); err != nil {
		panic(err)
	}
}
