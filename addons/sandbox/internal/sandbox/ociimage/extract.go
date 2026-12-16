// Copyright 2018 Google LLC All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// This file is adapted from Extract in pkg/v1/mutate/mutate.go of
// github.com/google/go-containerregistry v0.21.6. Changes: every layer is read
// to its end, so that its digest is checked; the archive is closed only when
// all layers were read; an error never reads as the end of the stream.

package ociimage

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

const whiteoutPrefix = ".wh."

// Extract returns the flattened layers of img as one tar stream. The caller
// closes it. A stream that ends cleanly holds the whole image, and every
// layer in it matched its digest where the image checks one.
//
// Do not use mutate.Extract: it stops at the end of each layer's archive, so a
// registry layer is never read to the point where its digest is compared.
func Extract(img v1.Image) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() { closeStream(pw, flatten(img, pw)) }()
	return pr
}

// closeStream ends a tar stream. A reader takes an io.EOF, also a wrapped one,
// as a complete archive, so that cause is not passed on.
func closeStream(pw *io.PipeWriter, err error) {
	if errors.Is(err, io.EOF) {
		err = fmt.Errorf("%v: %w", err, io.ErrUnexpectedEOF)
	}
	pw.CloseWithError(err)
}

func flatten(img v1.Image, w io.Writer) error {
	tarWriter := tar.NewWriter(w)
	fileMap := map[string]bool{}
	layers, err := img.Layers()
	if err != nil {
		return fmt.Errorf("retrieving image layers: %w", err)
	}
	// Newest layer first: a whiteout or a newer entry is then known before
	// the entries that it hides.
	for i := len(layers) - 1; i >= 0; i-- {
		if err := flattenLayer(tarWriter, fileMap, layers[i]); err != nil {
			// Not closed: the trailer would make a partial tree look whole.
			return err
		}
	}
	return tarWriter.Close()
}

func flattenLayer(tarWriter *tar.Writer, fileMap map[string]bool, layer v1.Layer) error {
	layerReader, err := layer.Uncompressed()
	if err != nil {
		return fmt.Errorf("reading layer contents: %w", err)
	}
	defer func() { _ = layerReader.Close() }()
	tarReader := tar.NewReader(layerReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF { //nolint:errorlint // a wrapped io.EOF is a failed read, not the end
			break
		}
		if err != nil {
			return fmt.Errorf("reading tar: %w", err)
		}
		// Some tools prepend "./" to every name.
		header.Name = filepath.Clean(header.Name)
		// Drop relative links whose target leaves the image. Absolute targets
		// are kept.
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			if !filepath.IsAbs(header.Linkname) {
				resolved := filepath.Clean(filepath.Join(filepath.Dir(header.Name), header.Linkname)) // #nosec G305 -- only compared, not used as a path
				if strings.HasPrefix(resolved, "..") {
					continue
				}
			}
		}
		// PAX has no 100 byte limit on names.
		header.Format = tar.FormatPAX
		basename := filepath.Base(header.Name)
		dirname := filepath.Dir(header.Name)
		tombstone := strings.HasPrefix(basename, whiteoutPrefix)
		if tombstone {
			basename = basename[len(whiteoutPrefix):]
		}
		var name string
		if header.Typeflag == tar.TypeDir {
			name = header.Name
		} else {
			name = filepath.Join(dirname, basename)
		}
		if _, ok := fileMap[name]; ok && !tombstone {
			continue
		}
		if inWhiteoutDir(fileMap, name) {
			continue
		}
		// A non-directory also hides entries below its name.
		fileMap[name] = tombstone || (header.Typeflag != tar.TypeDir)
		if !tombstone {
			if err := tarWriter.WriteHeader(header); err != nil {
				return err
			}
			if header.Size > 0 {
				if _, err := io.CopyN(tarWriter, tarReader, header.Size); err != nil {
					return err
				}
			}
		}
	}
	// The digest of a layer is compared when its last byte is read, which
	// lies after the end of the archive.
	if _, err := io.Copy(io.Discard, layerReader); err != nil {
		return fmt.Errorf("reading layer contents: %w", err)
	}
	return nil
}

func inWhiteoutDir(fileMap map[string]bool, file string) bool {
	for file != "" {
		dirname := filepath.Dir(file)
		if file == dirname {
			break
		}
		if val, ok := fileMap[dirname]; ok && val {
			return true
		}
		file = dirname
	}
	return false
}
