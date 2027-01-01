# tinyasr backend Makefile.
#
# TinyASR (https://github.com/dkaraush/tinyasr) is GPL-3.0-or-later. None of its
# code is in the LocalAI repository: the pinned commit is fetched and compiled
# here, and only ends up in this backend's own image, next to its licence and
# source (see package.sh and README.md).

TINYASR_VERSION?=82df8aaa266baacd80f54f80459028dd24e55b31
TINYASR_REPO?=https://github.com/dkaraush/tinyasr

GOCMD?=go
GO_TAGS?=

# Used only when the build host has no cargo (the backend builder image).
RUST_VERSION?=1.96.0
CARGO?=$(shell command -v cargo 2>/dev/null)
ifeq ($(CARGO),)
	export RUSTUP_HOME=$(CURDIR)/sources/rustup
	export CARGO_HOME=$(CURDIR)/sources/cargo
	CARGO=$(CARGO_HOME)/bin/cargo
	RUST_TOOLCHAIN=$(CARGO)
endif

ifeq ($(shell uname -s),Darwin)
	LIB=libtinyasr.dylib
else
	LIB=libtinyasr.so
endif

.PHONY: engine package build test clean purge all

all: tinyasr

# The models are stored in the upstream git repository (about 1.3 GB), so fetch
# one commit without blobs and check out everything except them.
sources/tinyasr:
	rm -rf sources/tinyasr.tmp
	git init -q sources/tinyasr.tmp
	cd sources/tinyasr.tmp && \
	git remote add origin $(TINYASR_REPO) && \
	git sparse-checkout set --no-cone '/*' '!/models/' '!/web/' '!/benchmark*' && \
	git fetch -q --depth 1 --filter=blob:none origin $(TINYASR_VERSION) && \
	git checkout -q FETCH_HEAD
	mv sources/tinyasr.tmp sources/tinyasr

$(CARGO_HOME)/bin/cargo:
	curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --no-modify-path --profile minimal --default-toolchain $(RUST_VERSION)

# Upstream declares a static library; purego needs a shared one. No
# target-cpu=native: the kernels pick AVX / AVX2 / AVX-512 / dotprod / i8mm at
# run time.
$(LIB): sources/tinyasr $(RUST_TOOLCHAIN)
	cd sources/tinyasr && $(CARGO) rustc --release --lib --features c-api --crate-type cdylib
	cp -f sources/tinyasr/target/release/$(LIB) ./

engine: $(LIB)

tinyasr: $(LIB) main.go tinyasr.go live.go
	CGO_ENABLED=0 $(GOCMD) build -tags "$(GO_TAGS)" -o tinyasr .

package: tinyasr
	TINYASR_VERSION=$(TINYASR_VERSION) TINYASR_REPO=$(TINYASR_REPO) bash package.sh

build: package

# The specs that need a model run when TINYASR_TEST_MODEL, TINYASR_TEST_VAD,
# TINYASR_TEST_WAV and TINYASR_TEST_LANG are set; the others always run.
test: $(LIB)
	CGO_ENABLED=0 TINYASR_LIBRARY=$(CURDIR)/$(LIB) $(GOCMD) test ./... -count=1

clean: purge
	rm -rf libtinyasr.so libtinyasr.dylib package tinyasr

purge:
	rm -rf sources
